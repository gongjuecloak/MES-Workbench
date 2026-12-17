package momfaq

import (
	"encoding/json"
	"io"
	"momfaq/internal/docs"
	"momfaq/internal/model"
	"momfaq/internal/service"
	"net/http"
	"regexp"
	"strings"
)

func (a *App) handleImportMD(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Raw  string `json:"raw"`
		Lang string `json:"lang"`
		Mode string `json:"mode"` // merge | replace
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(body.Raw) == "" {
		writeErr(w, http.StatusBadRequest, "MD 内容为空")
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	st, ok := a.loadStateOrFail(w)
	if !ok {
		return
	}
	lang := body.Lang
	if lang == "" {
		lang = st.MasterLang
	}
	if !st.HasLang(lang) {
		st.Languages = append(st.Languages, model.Language{Code: lang, Name: lang})
	}

	parsed := docs.Parse(body.Raw)
	if len(parsed.Items) == 0 {
		writeErr(w, 400, "未识别到问答，请使用 ### 问题标题或旧版折叠问答。原知识库已保留。")
		return
	}
	for _, c := range parsed.Categories {
		if c == "" {
			continue
		}
		found := false
		for _, x := range st.Categories {
			if x == c {
				found = true
				break
			}
		}
		if !found {
			st.Categories = append(st.Categories, c)
		}
	}

	if body.Mode == "replace" {
		st.Items = []model.Item{}
	}

	added, updated := applyParsed(st, parsed, lang)
	a.setActor(r)
	name, role := actorOf(r)
	if _, err := a.persistState(st, service.SaveOptions{Actor: name, Role: role, Kind: "import", Summary: "从 Markdown 导入"}); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	fresh, err := a.svc.Load()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	st = fresh
	log.Printf("[import-md] lang=%s mode=%s added=%d updated=%d items=%d", lang, body.Mode, added, updated, len(st.Items))
	writeJSON(w, http.StatusOK, map[string]any{
		"added":   added,
		"updated": updated,
		"state":   st,
		"meta":    a.buildMeta(),
	})
}

// applyParsed 把解析结果并入状态：按问题文本匹配已有条目，匹配不到就新建。
func applyParsed(st *model.State, parsed docs.Parsed, targetLang string) (added, updated int) {
	if parsed.Title != "" && strings.TrimSpace(st.Titles[targetLang]) == "" {
		st.Titles[targetLang] = parsed.Title
	}
	if parsed.Subtitle != "" && strings.TrimSpace(st.Subtitles[targetLang]) == "" {
		st.Subtitles[targetLang] = parsed.Subtitle
	}
	findItem := func(q string, segLang string) *model.Item {
		q = strings.TrimSpace(q)
		if q == "" {
			return nil
		}
		for i := range st.Items {
			it := &st.Items[i]
			if strings.TrimSpace(it.TranslationOf(segLang).Q) == q {
				return it
			}
			if strings.TrimSpace(it.TranslationOf(st.MasterLang).Q) == q {
				return it
			}
		}
		return nil
	}
	for idx, pi := range parsed.Items {
		if len(pi.Segments) > 0 {
			// 多语对照 MD：一条问答的多个 #### 语种段落应落到同一个条目上
			var target *model.Item
			for _, seg := range pi.Segments {
				if it := findItem(seg.Q, langCodeFromLabel(seg.Label, st)); it != nil {
					target = it
					break
				}
			}
			if target == nil {
				for _, seg := range pi.Segments {
					if it := findItem(seg.Q, targetLang); it != nil {
						target = it
						break
					}
				}
			}
			if target == nil {
				ni := model.Item{
					ID:           model.NewItemID(idx),
					Category:     pi.Category,
					Tags:         []string{},
					Translations: map[string]model.Translation{},
				}
				st.Items = append(st.Items, ni)
				target = &st.Items[len(st.Items)-1]
				added++
			} else {
				updated++
			}
			for _, seg := range pi.Segments {
				code := langCodeFromLabel(seg.Label, st)
				if code == "" {
					code = targetLang
				}
				target.Translations[code] = model.Translation{
					Q:       seg.Q,
					A:       seg.A,
					QImages: seg.QImages,
					Status:  "review",
				}
			}
			continue
		}

		item := findItem(pi.Q, targetLang)
		if item == nil {
			ni := model.Item{
				ID:           model.NewItemID(idx),
				Category:     pi.Category,
				Tags:         []string{},
				Translations: map[string]model.Translation{},
			}
			st.Items = append(st.Items, ni)
			item = &st.Items[len(st.Items)-1]
			added++
		} else {
			updated++
		}
		item.Translations[targetLang] = model.Translation{
			Q:       pi.Q,
			A:       pi.A,
			QImages: pi.QImages,
			Status:  "review",
		}
	}
	st.Normalize()
	return added, updated
}

var reLangCode = regexp.MustCompile(`\(([A-Za-z]{2,8})\)\s*$`)

func langCodeFromLabel(label string, st *model.State) string {
	if m := reLangCode.FindStringSubmatch(label); m != nil {
		code := strings.ToLower(m[1])
		if st.HasLang(code) {
			return code
		}
		return code
	}
	for _, l := range st.Languages {
		if strings.TrimSpace(l.Name) != "" && strings.Contains(label, l.Name) {
			return l.Code
		}
	}
	return ""
}

// handleReloadMD 现在等价于「重新扫描内容目录」：文件是源，索引只是重建。
func (a *App) handleReloadMD(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()

	st, err := a.reindex()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"added":   0,
		"updated": 0,
		"state":   st,
		"meta":    a.buildMeta(),
	})
}

func (a *App) handleImportConfig(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	var st model.State
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<20))
	if err := dec.Decode(&st); err != nil {
		writeErr(w, http.StatusBadRequest, "配置 JSON 解析失败: "+err.Error())
		return
	}
	st.Normalize()

	a.mu.Lock()
	defer a.mu.Unlock()
	a.setActor(r)

	name, role := actorOf(r)
	if _, err := a.persistState(&st, service.SaveOptions{Actor: name, Role: role, Kind: "import", Summary: "导入配置 JSON"}); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	log.Printf("[import-config] items=%d langs=%d", len(st.Items), len(st.Languages))
	fresh, _ := a.svc.Load()
	writeJSON(w, http.StatusOK, stateResponse{State: fresh, Meta: a.buildMeta()})
}

// ---------------- 图片 ----------------
