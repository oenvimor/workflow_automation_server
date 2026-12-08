package controller

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"workflow-automation/internal/codex"
)

type messageDocument struct {
	Name    string `json:"name"`
	DataURL string `json:"dataURL"`
}

const maxDocumentText = 128 << 10

func readMessageDocuments(files []messageDocument) ([]codex.Document, error) {
	documents := make([]codex.Document, 0, len(files))
	remaining := maxDocumentText
	for _, file := range files {
		name := strings.TrimSpace(file.Name)
		if name == "" || len(name) > 255 || strings.ContainsAny(name, "/\\\x00\r\n") {
			return nil, errors.New("文档文件名无效")
		}
		content, err := readOfficeDocument(file.DataURL, strings.ToLower(path.Ext(name)), remaining)
		if err != nil {
			return nil, fmt.Errorf("%s：%w", name, err)
		}
		remaining -= len(content)
		documents = append(documents, codex.Document{Name: name, Content: content})
	}
	return documents, nil
}

type officeArchive map[string]*zip.File

func readOfficeDocument(dataURL, extension string, limit int) (string, error) {
	if extension != ".docx" && extension != ".xlsx" {
		return "", errors.New("请选择 .docx 或 .xlsx 文件")
	}
	header, encoded, ok := strings.Cut(dataURL, ",")
	if !ok || !strings.HasPrefix(header, "data:") || !strings.HasSuffix(header, ";base64") {
		return "", errors.New("文档编码无效")
	}
	if len(encoded) > base64.StdEncoding.EncodedLen(maxMessageImageSize) {
		return "", errors.New("每个附件最大 5 MB")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) > maxMessageImageSize {
		return "", errors.New("文档编码或大小无效")
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("无法打开 Office 文档")
	}
	files := make(officeArchive, len(reader.File))
	var expanded uint64
	for _, file := range reader.File {
		if file.UncompressedSize64 > 32<<20-expanded {
			return "", errors.New("文档解压后超过 32 MB")
		}
		expanded += file.UncompressedSize64
		files[file.Name] = file
	}
	out := &documentText{limit: limit}
	if extension == ".docx" {
		err = files.word(out)
	} else {
		err = files.excel(out)
	}
	if out.overflow {
		return "", errors.New("本条消息的文档正文超过 128 KiB，请拆分后发送")
	}
	if err != nil {
		return "", errors.New("无法解析文档，请检查文件是否完整且未加密")
	}
	content := strings.TrimSpace(out.String())
	if content == "" {
		return "", errors.New("未读到正文或单元格内容")
	}
	return content, nil
}

type documentText struct {
	strings.Builder
	limit    int
	overflow bool
}

func (out *documentText) add(text string) {
	if len(text) > out.limit-out.Len() {
		out.overflow = true
	}
	if !out.overflow {
		out.WriteString(text)
	}
}

func (files officeArchive) read(name string, target any) error {
	file := files[name]
	if file == nil {
		return fmt.Errorf("missing Office part %s", name)
	}
	stream, err := file.Open()
	if err != nil {
		return err
	}
	defer stream.Close()
	decoder := xml.NewDecoder(stream)
	if err := decoder.Decode(target); err != nil {
		return err
	}
	// Finish the ZIP stream so the reader validates the entry checksum.
	_, err = io.Copy(io.Discard, stream)
	return err
}

func (files officeArchive) word(out *documentText) error {
	var doc struct {
		Body struct {
			XML string `xml:",innerxml"`
		} `xml:"body"`
	}
	if err := files.read("word/document.xml", &doc); err != nil {
		return err
	}
	decoder := xml.NewDecoder(strings.NewReader(doc.Body.XML))
	for !out.overflow {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch element := token.(type) {
		case xml.StartElement:
			switch element.Name.Local {
			case "t":
				var value string
				if err := decoder.DecodeElement(&value, &element); err != nil {
					return err
				}
				out.add(value)
			case "tab":
				out.add("\t")
			case "br", "cr":
				out.add("\n")
			}
		case xml.EndElement:
			if element.Name.Local == "p" {
				out.add("\n")
			}
		}
	}
	return nil
}

type excelText struct {
	Text string   `xml:"t"`
	Runs []string `xml:"r>t"`
}

func (text excelText) value() string {
	return text.Text + strings.Join(text.Runs, "")
}

func (files officeArchive) excel(out *documentText) error {
	var book struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
			ID   string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	var rels struct {
		Relations []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
			Type   string `xml:"Type,attr"`
		} `xml:"Relationship"`
	}
	if err := files.read("xl/workbook.xml", &book); err != nil {
		return err
	}
	if err := files.read("xl/_rels/workbook.xml.rels", &rels); err != nil {
		return err
	}
	sheets := make(map[string]string)
	var shared []string
	for _, rel := range rels.Relations {
		target := strings.TrimPrefix(rel.Target, "/")
		if !strings.HasPrefix(rel.Target, "/") {
			target = path.Join("xl", target)
		}
		switch path.Base(rel.Type) {
		case "worksheet":
			sheets[rel.ID] = target
		case "sharedStrings":
			var table struct {
				Items []excelText `xml:"si"`
			}
			if err := files.read(target, &table); err != nil {
				return err
			}
			for _, item := range table.Items {
				shared = append(shared, item.value())
			}
		}
	}
	for _, sheet := range book.Sheets {
		target, ok := sheets[sheet.ID]
		if !ok {
			continue
		}
		var worksheet struct {
			Rows []struct {
				Cells []struct {
					Ref     string    `xml:"r,attr"`
					Type    string    `xml:"t,attr"`
					Value   string    `xml:"v"`
					Formula string    `xml:"f"`
					Inline  excelText `xml:"is"`
				} `xml:"c"`
			} `xml:"sheetData>row"`
		}
		if err := files.read(target, &worksheet); err != nil {
			return err
		}
		wroteSheet := false
		for _, row := range worksheet.Rows {
			wroteCell := false
			for _, cell := range row.Cells {
				value := cell.Value
				switch cell.Type {
				case "s":
					index, err := strconv.Atoi(value)
					if err != nil || index < 0 || index >= len(shared) {
						return errors.New("invalid shared string")
					}
					value = shared[index]
				case "inlineStr":
					value = cell.Inline.value()
				case "b":
					value = strconv.FormatBool(value == "1")
				}
				if value == "" && cell.Formula == "" {
					continue
				}
				if !wroteSheet {
					out.add("工作表 " + strconv.Quote(sheet.Name) + "\n")
					wroteSheet = true
				}
				if wroteCell {
					out.add("\t")
				}
				out.add(cell.Ref + " ")
				if cell.Formula != "" {
					out.add("=" + cell.Formula + " (cached: ")
				}
				if len(value) > out.limit-out.Len() {
					out.overflow = true
					return nil
				}
				out.add(strconv.Quote(value))
				if cell.Formula != "" {
					out.add(")")
				}
				if out.overflow {
					return nil
				}
				wroteCell = true
			}
			if wroteCell {
				out.add("\n")
			}
		}
	}
	return nil
}
