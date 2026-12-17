package docs

import (
	"fmt"
	"strings"
	"time"

	"momfaq/internal/model"
)

const printCSS = `
  :root { --ink:#0f172a; --sub:#334155; --line:#e2e8f0; --brand:#1d4ed8; }
  * { box-sizing: border-box; }
  body {
    margin: 0; padding: 18px 22px 60px;
    font-family: "Noto Sans SC", "Microsoft YaHei", "PingFang SC", -apple-system, "Segoe UI", sans-serif;
    color: var(--ink); background: #fff; font-size: 10.5pt; line-height: 1.65;
  }
  .print-toolbar {
    position: sticky; top: 0; z-index: 9; display: flex; gap: 10px; align-items: center;
    padding: 10px 14px; margin: -18px -22px 18px; background: #f8fafc;
    border-bottom: 1px solid var(--line);
  }
  .print-toolbar button {
    font: 600 13px/1 inherit; padding: 8px 14px; border-radius: 8px; cursor: pointer;
    border: 1px solid #1d4ed8; background: #1d4ed8; color: #fff;
  }
  .print-toolbar .hint { font-size: 12px; color: #64748b; }
  .print-doc-header { border-bottom: 2px solid var(--ink); padding-bottom: 10px; margin-bottom: 16px; }
  .print-doc-title { font-size: 20pt; margin: 0 0 6px; letter-spacing: .3px; }
  .print-doc-sub { font-size: 10pt; color: var(--sub); margin: 0 0 6px; }
  .print-doc-meta { font-size: 8.5pt; color: #64748b; margin: 0; }
  .print-category-block { margin-bottom: 16px; }
  .print-category-heading {
    font-size: 12pt; font-weight: 700; color: var(--brand);
    border-left: 4px solid var(--brand); padding-left: 8px; margin: 16px 0 8px;
    page-break-after: avoid; break-after: avoid;
  }
  .print-qa-card {
    border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px;
    margin-bottom: 10px; page-break-inside: avoid; break-inside: avoid;
  }
  .print-qa-title {
    font-size: 10.5pt; font-weight: 700; color: var(--ink);
    margin-bottom: 7px; padding: 6px 9px; border-radius: 0 6px 6px 0;
    background: #f8fafc; border-left: 4px solid var(--brand);
  }
  .print-qa-title::before {
    content: "问题"; display: inline-block; margin-right: 7px; padding: 0 5px;
    font-size: 7.5pt; letter-spacing: 1px; color: #fff; background: var(--brand); border-radius: 3px;
  }
  .print-tag-chip {
    display: inline-block; margin-left: 6px; padding: 0 5px; border-radius: 4px;
    font-size: 8pt; font-weight: 600; color: #475569; background: #f1f5f9; border: 1px solid var(--line);
  }
  .print-lang-head { font-size: 9.5pt; font-weight: 700; color: var(--brand); margin: 4px 0; }
  .print-q-images-label { font-size: 8.5pt; font-weight: 700; color: #92400e; margin-bottom: 3px; }
  .print-q-images img, .print-answer-body img {
    max-width: 100%; max-height: 210px; object-fit: contain;
    border: 1px solid #cbd5e1; border-radius: 5px; margin: 4px 6px 4px 0;
  }
  .print-answer-body {
    margin-top: 5px; padding-top: 6px; border-top: 1px dashed var(--line);
  }
  .print-answer-body::before {
    content: "回答 / 处理步骤"; display: block; margin-bottom: 4px;
    font-size: 8pt; font-weight: 700; letter-spacing: 1px; color: #047857;
  }
  .print-answer-body ol { counter-reset: pstep; list-style: none; padding-left: 0; }
  .print-answer-body ol > li { counter-increment: pstep; position: relative; padding-left: 20px; }
  .print-answer-body ol > li::before {
    content: counter(pstep); position: absolute; left: 0; top: 1px;
    width: 14px; height: 14px; line-height: 14px; text-align: center;
    border-radius: 50%; background: #eff6ff; color: var(--brand); font-size: 7.5pt; font-weight: 700;
  }
  .print-answer-body ul, .print-answer-body ol { margin: 3px 0 6px; padding-left: 20px; }
  .print-answer-body li { margin-bottom: 2px; }
  .print-answer-body blockquote {
    margin: 6px 0; padding: 5px 9px; border-left: 3px solid #f59e0b;
    background: #fffbeb; color: #78350f; border-radius: 0 5px 5px 0; font-size: 9.5pt;
  }
  .print-answer-body code {
    font-family: ui-monospace, "JetBrains Mono", Consolas, monospace;
    background: #f1f5f9; padding: 1px 4px; border-radius: 3px; font-size: 9pt; color: #be123c;
  }
  .print-answer-body pre { background: #0f172a; color: #f8fafc; padding: 8px 10px; border-radius: 6px; overflow-x: auto; }
  .print-answer-body pre code { background: transparent; color: inherit; }
  .print-answer-body hr { border: 0; border-top: 1px solid var(--line); margin: 10px 0; }
  .html-attach {
    display: inline-flex; align-items: center; gap: 7px; margin: 6px 0;
    padding: 5px 9px; border: 1px solid var(--line); border-left: 2.5px solid #2563eb;
    border-radius: 6px; background: #f8fafc; text-decoration: none; color: inherit;
  }
  .html-attach-ico {
    font: 700 7.5pt/1 ui-monospace, Consolas, monospace; color: #fff;
    background: #2563eb; border-radius: 3px; padding: 4px 4px; letter-spacing: .05em;
  }
  .html-attach-txt { display: flex; flex-direction: column; }
  .html-attach-txt b { font-size: 9.5pt; font-weight: 600; }
  .html-attach-txt em { font-style: normal; font-size: 7.5pt; color: #64748b; }

  @media print {
    @page { size: A4 portrait; margin: 14mm 14mm 16mm 14mm; }
    body { padding: 0; font-size: 10pt; }
    .print-toolbar { display: none !important; }
    .print-doc-header { page-break-after: avoid; }
    .print-qa-card { break-inside: avoid; }
    .print-q-images img, .print-answer-body img { max-height: 190px; }
  }
`

// PrintOptions 决定打印页的范围。
type PrintOptions struct {
	LangMode string // "zh" / "en" ... 或 "COMBINED"
	Scope    string // "ALL" 或某个分类名
}

// BuildPrintHTML 生成可直接 Ctrl+P 存 PDF 的完整页面。
func BuildPrintHTML(st *model.State, opt PrintOptions) string {
	isCombined := opt.LangMode == "COMBINED"
	targets := []string{}
	if isCombined {
		for _, l := range st.Languages {
			targets = append(targets, l.Code)
		}
	} else {
		targets = append(targets, opt.LangMode)
	}

	lead := opt.LangMode
	if isCombined || lead == "" {
		lead = st.MasterLang
	}
	title := strings.TrimSpace(st.Titles[lead])
	if title == "" {
		title = "制造业 MOM 系统 FAQ"
	}
	subtitle := strings.TrimSpace(st.Subtitles[lead])

	items := st.Items
	cats := st.Categories
	if opt.Scope != "" && opt.Scope != "ALL" {
		items = []model.Item{}
		for _, it := range st.Items {
			if it.Category == opt.Scope {
				items = append(items, it)
			}
		}
		cats = []string{opt.Scope}
	}
	groups := GroupByCategory(&model.State{Categories: cats}, items)

	scopeLabel := "全部"
	if opt.Scope != "" && opt.Scope != "ALL" {
		scopeLabel = opt.Scope
	}
	modeLabel := "多语对照合集"
	if !isCombined {
		modeLabel = "语种 " + opt.LangMode
	}

	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString("<title>" + EscapeHTML(title) + " · 打印 / PDF</title>\n")
	b.WriteString("<style>" + printCSS + "</style>\n</head>\n<body>\n")
	b.WriteString("<div class=\"print-toolbar\"><button onclick=\"window.print()\">打印 / 存为 PDF</button>")
	b.WriteString("<span class=\"hint\">在打印对话框里选择「另存为 PDF」；页边距建议 默认。</span></div>\n")
	b.WriteString("<div class=\"print-doc-header\">\n")
	b.WriteString("<h1 class=\"print-doc-title\">" + EscapeHTML(title) + "</h1>\n")
	if subtitle != "" {
		b.WriteString("<p class=\"print-doc-sub\">" + EscapeHTML(subtitle) + "</p>\n")
	}
	b.WriteString(fmt.Sprintf(
		"<p class=\"print-doc-meta\">导出模式：%s · 分类归集：%d 个分类 · 范围：%s · 共 %d 条问答 · 导出时间：%s</p>\n",
		EscapeHTML(modeLabel), len(groups), EscapeHTML(scopeLabel), len(items),
		time.Now().Format("2006-01-02 15:04:05")))
	b.WriteString("</div>\n")

	qNum := 1
	if len(groups) == 0 {
		b.WriteString("<p style=\"color:#64748b\">当前筛选范围内暂无问答条目。</p>\n")
	}
	for _, g := range groups {
		b.WriteString("<div class=\"print-category-block\">\n")
		b.WriteString(fmt.Sprintf("<div class=\"print-category-heading\">%s (%d)</div>\n", EscapeHTML(g.Category), len(g.Items)))
		for _, item := range g.Items {
			tags := ""
			for _, t := range item.Tags {
				tags += "<span class=\"print-tag-chip\">#" + EscapeHTML(t) + "</span>"
			}
			main := item.TranslationOf(lead)
			mainQ := strings.TrimSpace(main.Q)
			if mainQ == "" {
				mainQ = strings.TrimSpace(item.TranslationOf(st.MasterLang).Q)
			}
			if mainQ == "" {
				mainQ = "未填写问题"
			}
			b.WriteString("<div class=\"print-qa-card\">\n")
			b.WriteString(fmt.Sprintf("<div class=\"print-qa-title\">Q%d: %s%s</div>\n", qNum, EscapeHTML(mainQ), tags))
			qNum++

			for _, lc := range targets {
				tr := item.TranslationOf(lc)
				head := ""
				if isCombined {
					name := st.LangName(lc)
					label := lc
					if name != lc {
						label = fmt.Sprintf("%s (%s)", name, lc)
					}
					q := strings.TrimSpace(tr.Q)
					if q != "" {
						label += " — " + q
					}
					head = "<div class=\"print-lang-head\" style=\"border-top:1px dashed #cbd5e1;padding-top:5px;margin-top:6px\">" +
						EscapeHTML(label) + "</div>\n"
				}
				b.WriteString(head)
				if len(tr.QImages) > 0 {
					b.WriteString("<div class=\"print-q-images\">\n<div class=\"print-q-images-label\">问题相关图片 / 现场现象</div>\n<div>\n")
					for i, im := range tr.QImages {
						alt := strings.TrimSpace(im.Alt)
						if alt == "" {
							alt = fmt.Sprintf("问题截图%d", i+1)
						}
						b.WriteString("<img src=\"" + EscapeHTML(ToWebPath(im.Src)) + "\" alt=\"" + EscapeHTML(alt) +
							"\" title=\"" + EscapeHTML(alt) + "\">\n")
					}
					b.WriteString("</div></div>\n")
				}
				answer := strings.TrimSpace(tr.A)
				if answer == "" {
					answer = fmt.Sprintf("*(%s 待补充)*", lc)
				}
				b.WriteString("<div class=\"print-answer-body\">" + RenderMarkdown(AbsolutizeImages(answer)) + "</div>\n")
			}
			b.WriteString("</div>\n")
		}
		b.WriteString("</div>\n")
	}
	b.WriteString("</body>\n</html>\n")
	return b.String()
}

// ToWebPath 把 ./images/x.webp 之类转成 /images/x.webp，外链原样返回。
func ToWebPath(src string) string {
	s := strings.TrimSpace(src)
	switch {
	case strings.HasPrefix(s, "./images/"):
		return "/images/" + strings.TrimPrefix(s, "./images/")
	case strings.HasPrefix(s, "images/"):
		return "/images/" + strings.TrimPrefix(s, "images/")
	}
	return s
}
