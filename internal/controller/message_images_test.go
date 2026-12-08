package controller

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestSaveMessageImages(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	pngURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data.Bytes())
	dir := filepath.Join(t.TempDir(), "attachments")
	paths, err := saveMessageImages(dir, "task", []string{pngURL, pngURL})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || paths[0] == paths[1] {
		t.Fatalf("expected distinct image paths, got %v", paths)
	}
	for _, path := range paths {
		saved, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(saved, data.Bytes()) || filepath.Dir(path) != dir || filepath.Ext(path) != ".png" {
			t.Fatalf("unexpected attachment at %q: %v", path, err)
		}
	}
	if _, err := saveMessageImages(dir, "task", []string{pngURL, "data:image/png;base64,YQ=="}); err == nil {
		t.Fatal("expected invalid image to fail the request")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(paths) {
		t.Fatalf("failed request left attachments in directory: %v, %v", entries, err)
	}
	t.Setenv("WORKFLOW_IMAGE_DIR", dir)
	for _, task := range []string{"task", "other-task"} {
		query := url.Values{"taskId": {task}, "image": {filepath.Base(paths[0])}}
		request := httptest.NewRequest(http.MethodGet, "/api/tasks/conversation/images?"+query.Encode(), nil)
		response := httptest.NewRecorder()
		(&Workflow{}).MessageImage(response, request)
		if task == "task" {
			if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), data.Bytes()) {
				t.Fatalf("image did not load in its conversation: %d", response.Code)
			}
		} else if response.Code != http.StatusNotFound {
			t.Fatalf("another conversation can access the image: %d", response.Code)
		}
	}
}
