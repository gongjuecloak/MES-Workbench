package momfaq

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// imageIndex 把「内容哈希 -> 文件名」缓存到 images/_index.json。
// 上传时不再每次遍历全库读一遍所有图片，大图库下才不会越用越慢。
type imageIndex struct {
	Images map[string]string `json:"images"`
}

const imageIndexFile = "_index.json"

func loadImageIndex(dir string) *imageIndex {
	ix := &imageIndex{Images: map[string]string{}}
	raw, err := os.ReadFile(filepath.Join(dir, imageIndexFile))
	if err == nil {
		_ = json.Unmarshal(raw, ix)
	}
	if ix.Images == nil {
		ix.Images = map[string]string{}
	}
	return ix
}

func (ix *imageIndex) save(dir string) {
	raw, err := json.MarshalIndent(ix, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, imageIndexFile), raw, 0o644)
}

// find 返回哈希对应的已有文件名；索引指向的文件丢了就重建索引后再找一次。
func (ix *imageIndex) find(sum, dir string) string {
	name := ix.Images[sum]
	if name != "" && reSafeName.MatchString(name) {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return name
		}
	}
	if ix.rebuild(dir) {
		name = ix.Images[sum]
		if name != "" {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				return name
			}
		}
	}
	return ""
}

func (ix *imageIndex) add(sum, name string) { ix.Images[sum] = name }

func (ix *imageIndex) remove(name string) {
	for k, v := range ix.Images {
		if v == name {
			delete(ix.Images, k)
		}
	}
}

func (ix *imageIndex) rebuild(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	next := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !reSafeName.MatchString(strings.ToLower(e.Name())) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		s := sha1.Sum(raw)
		if _, exists := next[hex.EncodeToString(s[:])]; !exists {
			next[hex.EncodeToString(s[:])] = e.Name()
		}
	}
	ix.Images = next
	ix.save(dir)
	return true
}
