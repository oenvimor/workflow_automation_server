package controller

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	maxMessageImages    = 4
	maxMessageImageSize = 5 << 20
	messageBodyLimit    = maxMessageImages*((maxMessageImageSize+2)/3*4+64) + 1<<20
)

func messageImagePrefix(taskID string) string {
	key := sha256.Sum256([]byte(taskID))
	return fmt.Sprintf("workbench-image-%x-", key[:16])
}

func validMessageImageName(prefix, name string) bool {
	stem, extension := strings.TrimSuffix(name, filepath.Ext(name)), filepath.Ext(name)
	switch extension {
	case ".png", ".jpg", ".gif", ".webp":
	default:
		return false
	}
	suffix, ok := strings.CutPrefix(stem, prefix)
	_, err := strconv.ParseUint(suffix, 10, 32)
	return ok && err == nil
}

func (c *Workflow) MessageImage(w http.ResponseWriter, r *http.Request) {
	taskID := taskIDFromQuery(w, r)
	if taskID == "" {
		return
	}
	name := r.URL.Query().Get("image")
	dir := os.Getenv("WORKFLOW_IMAGE_DIR")
	if !filepath.IsAbs(dir) {
		http.NotFound(w, r)
		return
	}
	if !validMessageImageName(messageImagePrefix(taskID), name) {
		if !validMessageImageName("workbench-image-", name) || !c.hasLegacyMessageImage(r, taskID, dir, name) {
			http.NotFound(w, r)
			return
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	file, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, info.ModTime(), file)
}

func (c *Workflow) hasLegacyMessageImage(r *http.Request, taskID, dir, name string) bool {
	messages, err := c.service.Conversation(r.Context(), taskID)
	if err != nil {
		return false
	}
	for _, message := range messages {
		for _, path := range message.Images {
			if filepath.Clean(path) == filepath.Join(dir, name) {
				return true
			}
		}
	}
	return false
}

func saveMessageImages(dir, taskID string, images []string) ([]string, error) {
	if len(images) > maxMessageImages {
		return nil, errors.New("每条消息最多添加 4 张图片")
	}
	if !filepath.IsAbs(dir) {
		return nil, errors.New("请将 WORKFLOW_IMAGE_DIR 配置为本地绝对路径")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, errors.New("无法创建图片保存目录")
	}
	var paths []string
	for _, image := range images {
		path, err := saveMessageImage(dir, messageImagePrefix(taskID), image)
		if err != nil {
			removeMessageImages(paths)
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func saveMessageImage(dir, prefix, dataURL string) (string, error) {
	header, encoded, ok := strings.Cut(dataURL, ",")
	if !ok || !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") {
		return "", errors.New("图片编码无效")
	}
	if len(encoded) > base64.StdEncoding.EncodedLen(maxMessageImageSize) {
		return "", errors.New("每张图片最大 5 MB")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", errors.New("图片编码无效")
	}
	if len(data) > maxMessageImageSize {
		return "", errors.New("每张图片最大 5 MB")
	}
	extension := map[string]string{
		"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp",
	}[http.DetectContentType(data)]
	if extension == "" {
		return "", errors.New("图片仅支持 PNG、JPEG、GIF 和 WebP")
	}
	file, err := os.CreateTemp(dir, prefix+"*"+extension)
	if err != nil {
		return "", errors.New("无法保存图片")
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(file.Name())
		return "", errors.New("无法保存图片")
	}
	return file.Name(), nil
}

func removeMessageImages(paths []string) {
	for _, path := range paths {
		_ = os.Remove(path)
	}
}
