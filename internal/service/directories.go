package service

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type LocalDirectory struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type LocalDirectoryListing struct {
	Current string           `json:"current"`
	Parent  string           `json:"parent"`
	Entries []LocalDirectory `json:"entries"`
}

func (w *Workflow) BrowseDirectories(path string) (LocalDirectoryListing, error) {
	if path == "" {
		var err error
		path, err = os.UserHomeDir()
		if err != nil {
			return LocalDirectoryListing{}, fmt.Errorf("无法获取用户目录")
		}
	}
	current, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return LocalDirectoryListing{}, fmt.Errorf("目录路径无效")
	}
	current, err = filepath.EvalSymlinks(current)
	if err != nil {
		return LocalDirectoryListing{}, fmt.Errorf("目录不存在或不可访问")
	}
	info, err := os.Stat(current)
	if err != nil || !info.IsDir() {
		return LocalDirectoryListing{}, fmt.Errorf("请选择可访问的目录")
	}
	items, err := os.ReadDir(current)
	if err != nil {
		return LocalDirectoryListing{}, fmt.Errorf("无法读取该目录")
	}
	listing := LocalDirectoryListing{Current: current, Entries: []LocalDirectory{}}
	parent := filepath.Dir(current)
	if parent != current {
		listing.Parent = parent
	}
	for _, item := range items {
		if !item.IsDir() || strings.HasPrefix(item.Name(), ".") {
			continue
		}
		listing.Entries = append(listing.Entries, LocalDirectory{Name: item.Name(), Path: filepath.Join(current, item.Name())})
	}
	sort.Slice(listing.Entries, func(i, j int) bool {
		return listing.Entries[i].Name < listing.Entries[j].Name
	})
	return listing, nil
}
