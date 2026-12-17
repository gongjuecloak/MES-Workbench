// Package model 定义 FAQ 工作台的数据结构。
// JSON 标签刻意与旧版 mom_faq_config.json（schemaVersion 2.2/2.3）保持一致，
// 这样浏览器端的整套状态（多语种、分类、标签、条目）可以整体导入导出。
package model

import (
	"strings"
	"time"
)

// SchemaVersion 当前配置版本。
const SchemaVersion = "2.3"

// Image 是问题截图（qImages）里的一项。
type Image struct {
	Src string `json:"src"`
	Alt string `json:"alt"`
}

// Translation 某一语种下的问答内容。
type Translation struct {
	Q       string  `json:"q"`
	A       string  `json:"a"`
	QImages []Image `json:"qImages"`
	Status  string  `json:"status"`
	Owner   string  `json:"owner,omitempty"`
	Due     string  `json:"due,omitempty"`
	Note    string  `json:"note,omitempty"`
}

// Item 一条 FAQ 问答，内部按语种保存多份译文。
type Item struct {
	ID           string                 `json:"id"`
	Category     string                 `json:"category"`
	Tags         []string               `json:"tags"`
	Collapsed    bool                   `json:"collapsed"`
	UpdatedAt    string                 `json:"updatedAt,omitempty"`  // 最近一次编辑时间（前端写入，用于「最近编辑」与卡片显示）
	ReviewDays   int                    `json:"reviewDays,omitempty"` // 复核周期（天）：0=不启用，超期后工作台会亮黄灯提醒
	Translations map[string]Translation `json:"translations"`
}

// TrashEntry 回收站里的一条被删除问答：原条目 + 删除元信息，7 天后前端自动清理。
type TrashEntry struct {
	Item      Item   `json:"item"`
	DeletedAt string `json:"deletedAt"`
	DeletedBy string `json:"deletedBy,omitempty"`
}

// Language 语种定义。
type Language struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// Options 文档生成开关。
type Options struct {
	UseDetails bool `json:"useDetails"`
	IncludeToc bool `json:"includeToc"`
	AutoSave   bool `json:"autoSave"`
}

// State 是整个工作台的完整快照，也是 SQLite 一次事务写入的粒度。
type State struct {
	SchemaVersion string            `json:"schemaVersion"`
	MasterLang    string            `json:"masterLang"`
	Languages     []Language        `json:"languages"`
	Titles        map[string]string `json:"titles"`
	Subtitles     map[string]string `json:"subtitles"`
	Categories    []string          `json:"categories"`
	TagLibrary    []string          `json:"tagLibrary"`
	Options       Options           `json:"options"`
	Items         []Item            `json:"items"`
	Trash         []TrashEntry      `json:"trash,omitempty"` // 回收站：删除的条目暂存 7 天，可恢复
	SavedAt       string            `json:"savedAt"`
}

// DefaultState 返回一个可以直接开工的空工作台。
func DefaultState() *State {
	return &State{
		SchemaVersion: SchemaVersion,
		MasterLang:    "zh",
		Languages: []Language{
			{Code: "zh", Name: "中文"},
			{Code: "en", Name: "English"},
			{Code: "vi", Name: "Tiếng Việt"},
		},
		Titles:    map[string]string{"zh": "制造业 MOM 常见问题 (FAQ)"},
		Subtitles: map[string]string{"zh": ""},
		Categories: []string{
			"概念与规则类",
			"操作指引类",
			"权限与账号",
			"故障与异常类",
			"数据与报表类",
			"流程与规范类",
			"咨询与查询类",
		},
		TagLibrary: []string{},
		Options: Options{
			UseDetails: false,
			IncludeToc: true,
			AutoSave:   true,
		},
		Items: []Item{},
	}
}

// LangName 返回语种显示名，未注册时回退到代码本身。
func (s *State) LangName(code string) string {
	for _, l := range s.Languages {
		if l.Code == code {
			return l.Name
		}
	}
	return code
}

// HasLang 判断语种是否已注册。
func (s *State) HasLang(code string) bool {
	for _, l := range s.Languages {
		if l.Code == code {
			return true
		}
	}
	return false
}

// CategoryList 保证条目里出现过的分类都在分类表中，避免「孤儿分类」在侧栏消失。
func (s *State) CategoryList() []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(s.Categories))
	for _, c := range s.Categories {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	for _, it := range s.Items {
		c := strings.TrimSpace(it.Category)
		if c == "" {
			c = "未分类"
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// Normalize 修复导入数据里的常见缺口（空语种、重复分类、缺 translation 等）。
func (s *State) Normalize() {
	if s.SchemaVersion == "" {
		s.SchemaVersion = SchemaVersion
	}
	if len(s.Languages) == 0 {
		s.Languages = []Language{{Code: "zh", Name: "中文"}}
	}
	// 去重语种，保持顺序
	seenLang := map[string]bool{}
	langs := make([]Language, 0, len(s.Languages))
	for _, l := range s.Languages {
		l.Code = strings.TrimSpace(l.Code)
		if l.Code == "" || seenLang[l.Code] {
			continue
		}
		if strings.TrimSpace(l.Name) == "" {
			l.Name = l.Code
		}
		seenLang[l.Code] = true
		langs = append(langs, l)
	}
	s.Languages = langs

	if !seenLang[s.MasterLang] {
		s.MasterLang = s.Languages[0].Code
	}
	if s.Titles == nil {
		s.Titles = map[string]string{}
	}
	if s.Subtitles == nil {
		s.Subtitles = map[string]string{}
	}
	if s.Titles[s.MasterLang] == "" {
		s.Titles[s.MasterLang] = "制造业 MOM 常见问题 (FAQ)"
	}

	s.Categories = s.CategoryList()

	seenTag := map[string]bool{}
	tags := make([]string, 0, len(s.TagLibrary))
	for _, t := range s.TagLibrary {
		t = strings.TrimSpace(t)
		if t == "" || seenTag[t] {
			continue
		}
		seenTag[t] = true
		tags = append(tags, t)
	}

	items := make([]Item, 0, len(s.Items))
	seenID := map[string]bool{}
	for i := range s.Items {
		it := s.Items[i]
		it.ID = strings.TrimSpace(it.ID)
		if it.ID == "" || seenID[it.ID] {
			it.ID = NewItemID(i)
		}
		seenID[it.ID] = true
		if strings.TrimSpace(it.Category) == "" {
			it.Category = "未分类"
		}
		if it.Translations == nil {
			it.Translations = map[string]Translation{}
		}
		for _, l := range s.Languages {
			tr, ok := it.Translations[l.Code]
			if !ok {
				tr = Translation{}
			}
			tr.Q = strings.TrimSpace(tr.Q)
			tr.A = strings.TrimRight(tr.A, "\n")
			if tr.Status == "" {
				tr.Status = "draft"
			}
			if tr.QImages == nil {
				tr.QImages = []Image{}
			}
			for j := range tr.QImages {
				tr.QImages[j].Src = strings.TrimSpace(tr.QImages[j].Src)
			}
			it.Translations[l.Code] = tr
		}
		// 标签并入标签库，顺序稳定
		seenItemTag := map[string]bool{}
		itemTags := make([]string, 0, len(it.Tags))
		for _, t := range it.Tags {
			t = strings.TrimSpace(t)
			if t == "" || seenItemTag[t] {
				continue
			}
			seenItemTag[t] = true
			itemTags = append(itemTags, t)
			if !seenTag[t] {
				seenTag[t] = true
				tags = append(tags, t)
			}
		}
		it.Tags = itemTags
		items = append(items, it)
	}
	s.Items = items
	s.TagLibrary = tags
	if s.SavedAt == "" {
		s.SavedAt = time.Now().UTC().Format(time.RFC3339)
	}
}

// NewItemID 生成稳定、可读、可排序的条目 ID。
// 末尾带 4 位随机串：同一秒内批量导入也不会撞 ID。
func NewItemID(seq int) string {
	return "qa_" + time.Now().UTC().Format("20060102150405") + "_" + itoa(seq) + "_" + randToken(4)
}

const tokenAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func randToken(n int) string {
	buf := make([]byte, n)
	r := uint64(time.Now().UnixNano())
	for i := range buf {
		r = r*6364136223846793005 + 1442695040888963407
		buf[i] = tokenAlphabet[int((r>>33)%uint64(len(tokenAlphabet)))]
	}
	return string(buf)
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	digits := []byte{}
	for v > 0 {
		digits = append([]byte{byte('0' + v%10)}, digits...)
		v /= 10
	}
	return string(digits)
}

// TranslationOf 返回某语种译文，缺省时返回空结构，避免调用方到处判空。
func (it Item) TranslationOf(lang string) Translation {
	if tr, ok := it.Translations[lang]; ok {
		return tr
	}
	return Translation{QImages: []Image{}}
}
