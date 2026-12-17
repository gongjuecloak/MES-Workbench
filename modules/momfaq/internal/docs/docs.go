// Package docs 负责 FAQ 文档的双向转换：结构化数据 → Markdown，Markdown → 结构化数据。
//
// 这里刻意复刻旧版单文件工作台 buildMarkdown/parseMarkdown 的输出格式，
// 保证历史上已经发给客户的 .md 文件仍然能被新版本原样读回。
package docs

import (
	"fmt"
	"html"
	"regexp"
	"strings"

	"momfaq/internal/model"
)

// Group 是「分类 + 该分类下的条目」。
type Group struct {
	Category string
	Items    []model.Item
}

// qImagesHeader 是问题截图区块的固定小标题。
const qImagesHeader = "**【问题相关图片 / 现场现象】**"

// GroupByCategory 按「分类表顺序优先、条目里的额外分类兜底」归集。
func GroupByCategory(st *model.State, items []model.Item) []Group {
	seen := map[string]bool{}
	groups := []Group{}

	for _, cat := range st.Categories {
		if seen[cat] {
			continue
		}
		seen[cat] = true
		matched := []model.Item{}
		for _, it := range items {
			if it.Category == cat {
				matched = append(matched, it)
			}
		}
		if len(matched) > 0 {
			groups = append(groups, Group{Category: cat, Items: matched})
		}
	}
	for _, it := range items {
		cat := it.Category
		if cat == "" {
			cat = "未分类"
		}
		if !seen[cat] {
			seen[cat] = true
			matched := []model.Item{}
			for _, x := range items {
				xc := x.Category
				if xc == "" {
					xc = "未分类"
				}
				if xc == cat {
					matched = append(matched, x)
				}
			}
			groups = append(groups, Group{Category: cat, Items: matched})
		}
	}
	return groups
}

// Slugify 与旧版一致：保留中英文与短横线，用于 TOC 锚点。
var slugRe = regexp.MustCompile(`[^\p{L}\p{N}_\- ]+`)

func Slugify(text string) string {
	s := strings.ToLower(strings.TrimSpace(text))
	s = slugRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	s = regexp.MustCompile(`\s+`).ReplaceAllString(s, "-")
	return s
}

// FormatImageList 生成问题截图的 Markdown 图片块（每张之间空一行）。
func FormatImageList(imgs []model.Image, fallbackAlt string) string {
	if len(imgs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(imgs))
	for i, im := range imgs {
		alt := strings.TrimSpace(im.Alt)
		if alt == "" {
			alt = fmt.Sprintf("%s%d", fallbackAlt, i+1)
		}
		src := strings.TrimSpace(im.Src)
		if src == "" {
			continue
		}
		parts = append(parts, fmt.Sprintf("![%s](%s)", alt, src))
	}
	return strings.Join(parts, "\n\n")
}

func renderBody(tr, master model.Translation, lang string, combined bool, langLabel string) string {
	q := strings.TrimSpace(tr.Q)
	if q == "" && !combined {
		q = strings.TrimSpace(master.Q)
	}
	if q == "" {
		q = "未填写问题"
	}
	a := strings.TrimSpace(tr.A)
	if a == "" {
		a = fmt.Sprintf("*(%s 待补充)*", lang)
	}

	parts := []string{}
	if combined {
		parts = append(parts, fmt.Sprintf("#### %s：%s", langLabel, q), "")
	}
	if block := FormatImageList(tr.QImages, "问题截图"); block != "" {
		parts = append(parts, qImagesHeader, "", block, "")
	}
	parts = append(parts, a)
	return strings.Join(parts, "\n")
}

// Build 生成指定语种（或 COMBINED 多语对照）的 Markdown。
// selected 只在 COMBINED 模式下生效。
func Build(st *model.State, lang string, selected []string) string {
	combined := lang == "COMBINED"
	targets := []string{lang}
	if combined {
		if len(selected) > 0 {
			targets = selected
		} else {
			for _, l := range st.Languages {
				targets = append(targets, l.Code)
			}
		}
	}

	lead := st.MasterLang
	if len(targets) > 0 && targets[0] != "" {
		lead = targets[0]
	}
	title := strings.TrimSpace(st.Titles[lead])
	if title == "" {
		title = strings.TrimSpace(st.Titles[st.MasterLang])
	}
	if title == "" {
		title = "制造业 MOM 系统 FAQ"
	}
	subtitle := strings.TrimSpace(st.Subtitles[lead])
	if subtitle == "" {
		subtitle = strings.TrimSpace(st.Subtitles[st.MasterLang])
	}

	groups := GroupByCategory(st, st.Items)

	lines := []string{}
	if combined {
		lines = append(lines, "# "+title+"（多语对照）")
	} else {
		lines = append(lines, "# "+title)
	}
	lines = append(lines, "")
	if subtitle != "" {
		lines = append(lines, "> "+subtitle, "")
	}
	if st.Options.IncludeToc && len(groups) > 0 {
		lines = append(lines, "## 目录", "")
		for _, g := range groups {
			lines = append(lines, fmt.Sprintf("- [%s](#%s) (%d)", g.Category, Slugify(g.Category), len(g.Items)))
		}
		lines = append(lines, "", "---", "")
	}

	qIndex := 1
	for _, g := range groups {
		lines = append(lines, "## "+g.Category, "")
		for _, item := range g.Items {
			tagSuffix := ""
			if len(item.Tags) > 0 {
				chips := make([]string, 0, len(item.Tags))
				for _, t := range item.Tags {
					chips = append(chips, "`["+t+"]`")
				}
				tagSuffix = " " + strings.Join(chips, " ")
			}

			if !combined {
				tr := item.TranslationOf(lang)
				master := item.TranslationOf(st.MasterLang)
				q := strings.TrimSpace(tr.Q)
				if q == "" {
					q = strings.TrimSpace(master.Q)
				}
				if q == "" {
					q = "未填写问题"
				}
				body := renderBody(tr, master, lang, false, "")

				if st.Options.UseDetails {
					lines = append(lines, "<details>")
					lines = append(lines, fmt.Sprintf("<summary><strong>Q%d: %s</strong></summary>", qIndex, EscapeHTML(q)))
					lines = append(lines, "")
					if tagSuffix != "" {
						lines = append(lines, strings.TrimSpace(tagSuffix), "")
					}
					lines = append(lines, body, "", "</details>", "")
				} else {
					lines = append(lines, fmt.Sprintf("### Q%d: %s%s", qIndex, q, tagSuffix), "", body, "")
				}
			} else {
				main := item.TranslationOf(lead)
				mainQ := strings.TrimSpace(main.Q)
				if mainQ == "" {
					mainQ = strings.TrimSpace(item.TranslationOf(st.MasterLang).Q)
				}
				if mainQ == "" {
					mainQ = "未填写问题"
				}
				lines = append(lines, fmt.Sprintf("### Q%d: %s%s", qIndex, mainQ, tagSuffix), "")
				for _, lc := range targets {
					label := lc
					name := st.LangName(lc)
					if name != lc {
						label = fmt.Sprintf("%s (%s)", name, lc)
					}
					lines = append(lines, renderBody(item.TranslationOf(lc), main, lc, true, label), "")
				}
			}
			qIndex++
		}
	}

	if len(st.Items) == 0 {
		lines = append(lines, "*暂无问答条目，请在左侧工作区点击“新建问答”。*")
	}
	return strings.TrimSpace(strings.Join(lines, "\n")) + "\n"
}

// EscapeHTML 用于 details 模式里的 summary。
func EscapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

// Segment 是多语对照 MD 里的一个语种段落。
type Segment struct {
	Label   string
	Q       string
	A       string
	QImages []model.Image
}

// ParsedItem 是从 MD 解析出来的一条问答。
type ParsedItem struct {
	Category string
	Q        string
	QImages  []model.Image
	A        string
	Segments []Segment
}

// Parsed 是整篇 MD 的解析结果。
type Parsed struct {
	Title      string
	Subtitle   string
	Categories []string
	Items      []ParsedItem
}

var (
	reTitle     = regexp.MustCompile(`^#\s+(.+)$`)
	reH2        = regexp.MustCompile(`^##\s+(.+)$`)
	reH3        = regexp.MustCompile(`^###\s+(.+)$`)
	reH4        = regexp.MustCompile(`^####\s+(.+)$`)
	reQuote     = regexp.MustCompile(`^>\s+(.+)$`)
	reImg       = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)\)`)
	reImgBlock  = regexp.MustCompile(`(?s)\*\*【问题相关图片 / 现场现象】\*\*\s*\n+((?:!\[[^\]]*\]\([^)]+\)\s*)+)`)
	reQPrefix   = regexp.MustCompile(`(?i)^Q\d+\s*[:：]\s*`)
	reToc       = regexp.MustCompile(`^##\s+目录\s*$`)
	reBlank3    = regexp.MustCompile(`\n{3,}`)
	reTagChip   = regexp.MustCompile("`\\[[^\\]]*\\]`")
	reSegHead   = regexp.MustCompile(`^####\s+(.+?)[：:]\s*(.*)$`)
	reLangLabel = regexp.MustCompile(`\(([A-Za-z]{2,8})\)$`)
)

// cleanBody 抽走问题截图区块，返回正文与图片列表。
func cleanBody(raw string) (string, []model.Image) {
	imgs := []model.Image{}
	body := raw
	if loc := reImgBlock.FindStringSubmatchIndex(body); loc != nil {
		block := body[loc[0]:loc[1]]
		for _, m := range reImg.FindAllStringSubmatch(block, -1) {
			alt := strings.TrimSpace(m[1])
			if alt == "" {
				alt = "问题截图"
			}
			imgs = append(imgs, model.Image{Src: strings.TrimSpace(m[2]), Alt: alt})
		}
		body = body[:loc[0]] + body[loc[1]:]
	}
	body = reBlank3.ReplaceAllString(body, "\n\n")
	return strings.TrimSpace(body), imgs
}

// Parse 解析单语种 MD（旧格式兼容），多语对照段落会放进 Segments。
var oldSummary = regexp.MustCompile("(?i)^<summary>\\s*(?:<strong>)?(.*?)(?:</strong>)?\\s*</summary>$")

func Parse(raw string) Parsed {
	raw = strings.TrimPrefix(raw, "\ufeff")
	folded := false
	out := Parsed{}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")

	curCat := "1. 登录、权限与终端设备"
	curQ := ""
	body := []string{}

	flush := func() {
		if curQ == "" {
			return
		}
		if !contains(out.Categories, curCat) {
			out.Categories = append(out.Categories, curCat)
		}
		joint := strings.Join(body, "\n")
		item := ParsedItem{Category: curCat, Q: strings.TrimSpace(reQPrefix.ReplaceAllString(curQ, ""))}
		item.Q = strings.TrimSpace(reTagChip.ReplaceAllString(item.Q, ""))

		// 多语对照：按 #### 语种：问题 切段
		segs := splitSegments(joint)
		if len(segs) > 0 {
			item.Segments = segs
		} else {
			clean, imgs := cleanBody(joint)
			item.A = clean
			item.QImages = imgs
		}
		out.Items = append(out.Items, item)
		curQ = ""
		body = body[:0]
	}

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if folded {
			if strings.EqualFold(trimmed, "</details>") {
				flush()
				folded = false
			} else {
				body = append(body, line)
			}
			continue
		}
		if strings.EqualFold(trimmed, "<details>") && i+1 < len(lines) {
			if hit := oldSummary.FindStringSubmatch(strings.TrimSpace(lines[i+1])); hit != nil {
				flush()
				curQ = html.UnescapeString(hit[1])
				folded = true
				i++
				continue
			}
		}

		if out.Title == "" {
			if m := reTitle.FindStringSubmatch(trimmed); m != nil {
				out.Title = strings.TrimSpace(m[1])
				out.Title = strings.TrimSuffix(out.Title, "（多语对照）")
				continue
			}
		}
		if out.Subtitle == "" && len(out.Items) == 0 && curQ == "" {
			if m := reQuote.FindStringSubmatch(trimmed); m != nil {
				out.Subtitle = strings.TrimSpace(m[1])
				continue
			}
		}
		if reToc.MatchString(trimmed) {
			for i+1 < len(lines) && !reH2.MatchString(strings.TrimSpace(lines[i+1])) {
				i++
			}
			continue
		}
		if m := reH2.FindStringSubmatch(trimmed); m != nil {
			flush()
			curCat = strings.TrimSpace(m[1])
			if !contains(out.Categories, curCat) {
				out.Categories = append(out.Categories, curCat)
			}
			continue
		}
		if m := reH3.FindStringSubmatch(trimmed); m != nil {
			flush()
			curQ = strings.TrimSpace(m[1])
			continue
		}
		if curQ != "" {
			body = append(body, line)
		}
	}
	flush()
	return out
}

// splitSegments 把「#### 中文 (zh)：问题」形式的正文切成多语段落。
// 只有同时出现 ≥2 个带语种代码的段头时才认定为多语对照，避免正文里普通的
// #### 小标题被误判。
func splitSegments(body string) []Segment {
	if !strings.Contains(body, "####") {
		return nil
	}
	lines := strings.Split(body, "\n")
	segs := []Segment{}
	var cur *Segment
	var buf []string
	flush := func() {
		if cur == nil {
			return
		}
		clean, imgs := cleanBody(strings.Join(buf, "\n"))
		cur.A = clean
		cur.QImages = imgs
		segs = append(segs, *cur)
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if m := reSegHead.FindStringSubmatch(trimmed); m != nil {
			if !reLangLabel.MatchString(strings.TrimSpace(m[1])) {
				// 普通四级标题，留在当前段落正文里
				if cur != nil {
					buf = append(buf, line)
				}
				continue
			}
			flush()
			cur = &Segment{Label: strings.TrimSpace(m[1]), Q: strings.TrimSpace(m[2])}
			buf = buf[:0]
			continue
		}
		if cur != nil {
			buf = append(buf, line)
		}
	}
	flush()
	if len(segs) < 2 {
		return nil
	}
	return segs
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

var reBadFile = regexp.MustCompile(`[\\/:*?"<>|\r\n]+`)

// Filename 由标题与语种生成安全的文件名。
func Filename(title, lang string) string {
	base := strings.TrimSpace(reBadFile.ReplaceAllString(title, "-"))
	base = strings.Trim(base, "- .")
	if base == "" {
		base = "MOM_FAQ"
	}
	if lang == "COMBINED" || lang == "" {
		return base + "_multi.md"
	}
	return base + "_" + lang + ".md"
}
