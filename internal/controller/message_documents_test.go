package controller

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func TestReadMessageDocuments(t *testing.T) {
	word := officeDataURL(t, map[string]string{
		"word/document.xml": `<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>项目</w:t></w:r><w:r><w:tab/><w:t>星河</w:t></w:r></w:p><w:p><w:r><w:t>交付：周五</w:t></w:r></w:p></w:body></w:document>`,
	})
	excel := officeDataURL(t, map[string]string{
		"xl/workbook.xml":               `<workbook xmlns:r="urn:r"><sheets><sheet name="收入" r:id="sheet"/><sheet name="支出" r:id="other"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels":    `<Relationships><Relationship Id="sheet" Type="urn:r/worksheet" Target="worksheets/nonstandard.xml"/><Relationship Id="other" Type="urn:r/worksheet" Target="/xl/worksheets/sheet2.xml"/><Relationship Id="strings" Type="urn:r/sharedStrings" Target="sharedStrings.xml"/></Relationships>`,
		"xl/sharedStrings.xml":          `<sst><si><r><t>一</t></r><r><t>月</t></r></si></sst>`,
		"xl/worksheets/nonstandard.xml": `<worksheet><sheetData><row><c r="A1" t="s"><v>0</v></c><c r="C1"><v>42</v></c><c r="D1"><f>C1*2</f><v>84</v></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml":      `<worksheet><sheetData><row><c r="A2" t="inlineStr"><is><t>运费</t></is></c></row></sheetData></worksheet>`,
	})
	documents, err := readMessageDocuments([]messageDocument{{"报告.DOCX", word}, {"统计.xlsx", excel}})
	if err != nil {
		t.Fatal(err)
	}
	if documents[0].Content != "项目\t星河\n交付：周五" {
		t.Fatalf("unexpected Word text: %q", documents[0].Content)
	}
	for _, value := range []string{`工作表 "收入"`, `A1 "一月"`, `C1 "42"`, `D1 =C1*2 (cached: "84")`, `工作表 "支出"`, `A2 "运费"`} {
		if !strings.Contains(documents[1].Content, value) {
			t.Errorf("missing %q in workbook text: %q", value, documents[1].Content)
		}
	}
	if _, err := readOfficeDocument(word, ".xlsx", maxDocumentText); err == nil {
		t.Error("accepted a Word file renamed to .xlsx")
	}
	if _, err := readOfficeDocument(word, ".docx", 8); err == nil {
		t.Error("accepted text that exceeds the remaining message limit")
	}
}

func officeDataURL(t *testing.T, parts map[string]string) string {
	t.Helper()
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	for name, content := range parts {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return "data:application/octet-stream;base64," + base64.StdEncoding.EncodeToString(data.Bytes())
}
