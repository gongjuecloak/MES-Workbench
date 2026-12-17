package docs

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"momfaq/internal/model"
)

// BuildShareHTML 生成一份可离线打开、可直接转发的单文件 FAQ 阅读页。
// 图片通过 resolve 回调换成 data URL 或可访问地址，页面本身不依赖任何外部资源。
//
// 它和打印页的分工：
//   - print.go  → A4 排版，用来存 PDF
//   - share.go  → 屏幕阅读 + 搜索 + 分类筛选，用来发给车间 / 客户
func BuildShareHTML(st *model.State, lang, scope string, resolve func(string) string) string {
	if lang == "" || lang == "COMBINED" {
		lang = st.MasterLang
	}
	title := strings.TrimSpace(st.Titles[lang])
	if title == "" {
		title = strings.TrimSpace(st.Titles[st.MasterLang])
	}
	if title == "" {
		title = "制造业 MOM 常见问题 (FAQ)"
	}
	subtitle := strings.TrimSpace(st.Subtitles[lang])
	if subtitle == "" {
		subtitle = strings.TrimSpace(st.Subtitles[st.MasterLang])
	}

	items := st.Items
	cats := st.Categories
	if scope != "" && scope != "ALL" {
		items = []model.Item{}
		for _, it := range st.Items {
			if it.Category == scope {
				items = append(items, it)
			}
		}
		cats = []string{scope}
	}
	groups := GroupByCategory(&model.State{Categories: cats}, items)

	imageCount := 0
	for _, it := range items {
		for _, tr := range it.Translations {
			imageCount += len(tr.QImages)
			imageCount += len(ImageRefs(tr.A))
		}
	}

	// 标签计数，供顶部快捷筛选使用
	tagCount := map[string]int{}
	for _, it := range items {
		for _, t := range it.Tags {
			tagCount[t]++
		}
	}
	tagNames := sortedTagNames(tagCount)

	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString("<title>" + EscapeHTML(title) + "</title>\n")
	b.WriteString("<style>" + shareCSS + "</style>\n</head>\n<body data-lang=\"" + EscapeHTML(lang) + "\">\n")

	b.WriteString("<header class=\"hero\">\n<div class=\"wrap\">\n")
	b.WriteString("<div class=\"eyebrow\">MOM · 现场问答</div>\n")
	b.WriteString("<h1>" + EscapeHTML(title) + "</h1>\n")
	if subtitle != "" {
		b.WriteString("<p class=\"sub\">" + EscapeHTML(subtitle) + "</p>\n")
	}
	b.WriteString(fmt.Sprintf("<div class=\"meta\"><span><b>%d</b> 条问答</span><span><b>%d</b> 个分类</span><span><b>%d</b> 张配图</span><span>生成于 %s</span></div>\n",
		len(items), len(groups), imageCount, time.Now().Format("2006-01-02 15:04")))
	b.WriteString("</div>\n</header>\n")

	b.WriteString("<div class=\"toolbar\" id=\"bar\">\n<div class=\"wrap\">\n")
	b.WriteString("<div class=\"searchrow\">\n")
	b.WriteString("<div class=\"search\">" + iconSearch)
	b.WriteString("<input id=\"q\" type=\"search\" autocomplete=\"off\" placeholder=\"搜索问题、回答、标签或报错关键词…\" aria-label=\"搜索 FAQ\"></div>\n")
	b.WriteString("<span class=\"result\" id=\"result\"></span>\n")
	b.WriteString("<div class=\"tools\">")
	b.WriteString("<button class=\"mini\" id=\"expand\" type=\"button\">收起全部</button>")
	b.WriteString("<button class=\"mini\" id=\"fontsize\" type=\"button\" title=\"切换大字号，适合车间手机阅读\">A+</button>")
	b.WriteString("<button class=\"mini\" id=\"print\" type=\"button\">打印 / PDF</button>")
	b.WriteString("</div>\n")
	b.WriteString("</div>\n")
	b.WriteString("<div class=\"chips\" id=\"chips\"><button class=\"chip active\" data-filter=\"all\" type=\"button\">全部 <span>" + fmt.Sprint(len(items)) + "</span></button>")
	for _, g := range groups {
		b.WriteString(fmt.Sprintf("<button class=\"chip\" data-filter=\"cat:%s\" type=\"button\">%s <span>%d</span></button>",
			EscapeHTML(g.Category), EscapeHTML(g.Category), len(g.Items)))
	}
	for _, t := range tagNames {
		b.WriteString(fmt.Sprintf("<button class=\"chip tag\" data-filter=\"tag:%s\" type=\"button\">#%s <span>%d</span></button>",
			EscapeHTML(t), EscapeHTML(t), tagCount[t]))
	}
	b.WriteString("</div>\n</div>\n</div>\n")

	b.WriteString("<main class=\"wrap\" id=\"list\">\n")
	qNum := 1
	for _, g := range groups {
		b.WriteString(fmt.Sprintf("<section class=\"group\"><h2>%s <span>%d 条</span></h2>\n", EscapeHTML(g.Category), len(g.Items)))
		for _, it := range g.Items {
			tr := itemTranslation(it, lang, st.MasterLang)
			q := strings.TrimSpace(tr.Q)
			if q == "" {
				q = "未填写问题"
			}
			answer := strings.TrimSpace(tr.A)
			if answer == "" {
				answer = fmt.Sprintf("*（%s 待补充）*", lang)
			}
			searchText := strings.ToLower(strings.Join([]string{q, tr.A, it.Category, strings.Join(it.Tags, " ")}, " "))

			b.WriteString(fmt.Sprintf("<article class=\"qa\" id=\"qa-%s\" data-id=\"%s\" data-text=\"%s\" data-cat=\"%s\" data-tags=\"%s\">\n",
				EscapeHTML(it.ID), EscapeHTML(it.ID), EscapeHTML(searchText), EscapeHTML(it.Category), EscapeHTML(strings.Join(it.Tags, "|"))))
			b.WriteString("<div class=\"qbox\">\n")
			b.WriteString("<div class=\"qhead\"><span class=\"num\">Q" + fmt.Sprint(qNum) + "</span>")
			b.WriteString("<span class=\"qlabel\">问题</span>")
			b.WriteString("<h3 class=\"qt\">" + EscapeHTML(q) + "</h3>")
			for _, t := range it.Tags {
				b.WriteString("<span class=\"tagpill\">#" + EscapeHTML(t) + "</span>")
			}
			b.WriteString("<button class=\"qa-toggle\" type=\"button\" aria-expanded=\"true\">收起</button>")
			b.WriteString("</div>\n")

			if len(tr.QImages) > 0 {
				b.WriteString("<div class=\"shots\">\n")
				for i, im := range tr.QImages {
					alt := friendlyAlt(im.Alt, i+1)
					b.WriteString("<figure><img src=\"" + EscapeHTML(resolve(im.Src)) + "\" alt=\"" + EscapeHTML(alt) + "\">")
					b.WriteString("<figcaption>" + EscapeHTML(alt) + "</figcaption></figure>\n")
				}
				b.WriteString("</div>\n")
			}

			bodyHTML := RenderMarkdown(AbsolutizeImages(answer))
			bodyHTML = replaceImageSrc(bodyHTML, resolve)
			b.WriteString("</div>\n") // qbox
			b.WriteString("<div class=\"bridge\"><span class=\"arrow\">↓</span><span class=\"btxt\">回答与处理步骤</span></div>\n")
			b.WriteString("<div class=\"answer\">" + bodyHTML + "</div>\n")
			b.WriteString("<div class=\"fb\"><span class=\"fb-q\">这条解答对你有帮助吗？</span>" +
				"<div class=\"fb-acts\">" +
				"<button class=\"fb-btn\" type=\"button\" data-fb=\"1\">👍 有帮助</button>" +
				"<button class=\"fb-btn\" type=\"button\" data-fb=\"0\">👎 还没解决</button>" +
				"</div>" +
				"<span class=\"fb-thanks\" hidden>已记录你的反馈，谢谢</span></div>\n")
			b.WriteString("</article>\n")
			qNum++
		}
		b.WriteString("</section>\n")
	}
	if len(items) == 0 {
		b.WriteString("<div class=\"blank\">当前范围内暂无问答。</div>\n")
	}
	b.WriteString("</main>\n")
	b.WriteString("<div class=\"empty\" id=\"empty\" hidden>没有匹配的问答，换个关键词试试。</div>\n")
	b.WriteString("<div class=\"lightbox\" id=\"lightbox\" hidden><div class=\"lb-bar\">" +
		"<span class=\"lb-cap\" id=\"lightboxCap\"></span>" +
		"<a class=\"lb-open\" id=\"lightboxOpen\" href=\"#\" target=\"_blank\" rel=\"noopener\">查看原图</a>" +
		"<button class=\"lb-close\" type=\"button\" aria-label=\"关闭\">×</button>" +
		"</div><img id=\"lightboxImg\" class=\"lb-img\" alt=\"\"></div>\n")
	b.WriteString("<button class=\"totop\" id=\"totop\" type=\"button\" title=\"回到顶部\" hidden>↑</button>\n")
	b.WriteString("<footer class=\"wrap\">本页由 MOM FAQ 工作台生成 · 图片已内嵌，可离线打开</footer>\n")
	b.WriteString("<script>" + shareJS + "</script>\n")
	b.WriteString("</body>\n</html>\n")
	return b.String()
}

var reBareAsset = regexp.MustCompile(`^[A-Za-z0-9_-]{6,}$`)

// friendlyAlt 把图片 alt 变成给人看的说明：内部文件名（如 mom_261207045321_1svd）
// 对外读者没有意义，统一显示成「问题现象截图 N」。
func friendlyAlt(alt string, idx int) string {
	alt = strings.TrimSpace(alt)
	if alt == "" || strings.EqualFold(alt, "image") || reBareAsset.MatchString(alt) {
		return fmt.Sprintf("问题现象截图 %d", idx)
	}
	return alt
}

func itemTranslation(it model.Item, lang, master string) model.Translation {
	if tr, ok := it.Translations[lang]; ok {
		return tr
	}
	return it.TranslationOf(master)
}

func sortedTagNames(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

var reShareImgSrc = regexp.MustCompile(`src="(/images/[^"]+)"`)

func replaceImageSrc(html string, resolve func(string) string) string {
	if resolve == nil {
		return html
	}
	return reShareImgSrc.ReplaceAllStringFunc(html, func(m string) string {
		src := m[5 : len(m)-1]
		return `src="` + EscapeHTML(resolve(src)) + `"`
	})
}

// iconSearch 内联放大镜图标：不依赖外部字体/图片，离线单文件也能正常显示。
const iconSearch = `<svg viewBox="0 0 24 24" width="17" height="17" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="M20 20l-3.6-3.6"/></svg>`

const shareCSS = `
[hidden]{display:none!important}
:root{
  --bg:#f2f5f9;--card:#fff;--ink:#0f172a;--ink2:#334155;--sub:#64748b;--mute:#94a3b8;
  --line:#e6ebf2;--line2:#eef3f9;--blue:#2563eb;--blue2:#1d4ed8;--soft:#eff6ff;--soft2:#dbeafe;
  --green:#059669;--greensoft:#ecfdf5;--amber:#b45309;--ambersoft:#fffbeb;
  --radius:16px;--shadow:0 1px 2px rgba(15,23,42,.04),0 10px 28px -16px rgba(15,23,42,.18);
}
*{box-sizing:border-box}
html{scroll-behavior:smooth;-webkit-text-size-adjust:100%}
body{margin:0;background:var(--bg);color:var(--ink);font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","Noto Sans SC","PingFang SC","Microsoft YaHei",sans-serif;font-size:15px;line-height:1.7;-webkit-font-smoothing:antialiased}
::selection{background:var(--soft2);color:var(--blue2)}
.wrap{max-width:900px;margin:0 auto;padding-left:20px;padding-right:20px}

/* ---------- 头部 ---------- */
.hero{position:relative;background:linear-gradient(180deg,#fff,#fbfdff);border-bottom:1px solid var(--line);padding:44px 0 32px}
.hero:before{content:"";position:absolute;left:0;right:0;top:0;height:3px;background:linear-gradient(90deg,#2563eb,#38bdf8 52%,#a78bfa)}
.eyebrow{display:inline-block;font-size:11px;font-weight:600;letter-spacing:1.6px;color:var(--blue);background:var(--soft);border-radius:99px;padding:3px 11px;margin-bottom:14px}
h1{font-size:28px;line-height:1.34;margin:0 0 10px;letter-spacing:-.2px;font-weight:700}
.sub{margin:0;color:var(--sub);font-size:14px;max-width:720px}
.meta{display:flex;flex-wrap:wrap;align-items:center;margin-top:18px;font-size:12px;color:var(--mute)}
.meta span{display:inline-flex;align-items:center;gap:4px}
.meta b{color:#475569;font-weight:600}
.meta span+span:before{content:"";width:3px;height:3px;border-radius:50%;background:#cbd5e1;margin:0 10px}

/* ---------- 工具条 ---------- */
.toolbar{position:sticky;top:0;z-index:20;background:rgba(255,255,255,.93);backdrop-filter:saturate(180%) blur(12px);border-bottom:1px solid var(--line);padding:12px 0 10px;transition:box-shadow .2s}
.toolbar.stuck{box-shadow:0 10px 24px -18px rgba(15,23,42,.55)}
.searchrow{display:flex;gap:10px;align-items:center}
.search{flex:1;display:flex;align-items:center;gap:9px;background:#f8fafc;border:1px solid var(--line);border-radius:11px;padding:0 13px;height:42px;transition:border-color .15s,box-shadow .15s,background .15s}
.search:focus-within{border-color:#93c5fd;box-shadow:0 0 0 3px var(--soft);background:#fff}
.search svg{flex:none;color:var(--mute)}
.search input{border:0;background:transparent;outline:0;width:100%;min-width:0;font-size:14px;color:var(--ink)}
.result{flex:none;font-size:11.5px;color:var(--sub);background:#f1f5f9;border-radius:99px;padding:5px 10px;white-space:nowrap;font-variant-numeric:tabular-nums}
.tools{flex:none;display:flex;border:1px solid var(--line);border-radius:10px;overflow:hidden;background:#fff}
.mini{border:0;border-right:1px solid var(--line);background:#fff;padding:0 12px;height:38px;font-size:12px;font-weight:600;color:#475569;cursor:pointer;white-space:nowrap;transition:background .15s,color .15s}
.mini:last-child{border-right:0}
.mini:hover{background:var(--soft);color:var(--blue2)}
.chips{display:flex;gap:6px;overflow-x:auto;margin-top:10px;padding-bottom:2px;scrollbar-width:none}
.chips::-webkit-scrollbar{display:none}
.chip{flex-shrink:0;border:1px solid var(--line);background:#fff;border-radius:99px;padding:5px 12px;font-size:12px;color:#475569;cursor:pointer;white-space:nowrap;transition:.15s}
.chip span{font-size:10px;color:var(--mute);margin-left:3px}
.chip:hover{border-color:#cbd5e1;color:var(--blue2)}
.chip.active{background:var(--blue);border-color:var(--blue);color:#fff;box-shadow:0 6px 14px -9px rgba(37,99,235,.9)}
.chip.active span{color:#dbeafe}
.chip.tag{border-style:dashed}

/* ---------- 列表 ---------- */
main{padding-top:26px;padding-bottom:40px;min-height:50vh}
.group{margin-bottom:32px}
.group h2{display:flex;align-items:center;gap:9px;font-size:13px;margin:0 0 12px;color:#1e293b;font-weight:600;letter-spacing:.2px}
.group h2:before{content:"";flex:none;width:3px;height:15px;border-radius:2px;background:var(--blue)}
.group h2 span{font-size:11px;font-weight:400;color:var(--mute);background:#fff;border:1px solid var(--line);border-radius:99px;padding:1px 8px}
.qa{background:var(--card);border:1px solid var(--line);border-radius:var(--radius);margin-bottom:16px;box-shadow:var(--shadow);overflow:hidden;scroll-margin-top:104px;transition:box-shadow .2s}
.qa:hover{box-shadow:0 1px 2px rgba(15,23,42,.04),0 18px 42px -24px rgba(15,23,42,.36)}
.qa.linked{outline:2px solid var(--blue);outline-offset:2px;box-shadow:0 0 0 6px var(--soft)}

/* 问题区 */
.qbox{position:relative;background:#f8fafc;padding:18px 22px 18px 24px}
.qbox:before{content:"";position:absolute;left:0;top:0;bottom:0;width:3px;background:linear-gradient(180deg,#2563eb,#60a5fa)}
.qhead{display:flex;align-items:flex-start;gap:8px;flex-wrap:wrap}
.num{flex:none;height:22px;display:inline-flex;align-items:center;font-size:11px;font-weight:700;color:#fff;background:var(--blue);border-radius:6px;padding:0 8px;margin-top:1px;letter-spacing:.5px;font-variant-numeric:tabular-nums}
.qlabel{flex:none;height:22px;display:inline-flex;align-items:center;font-size:11px;font-weight:700;color:var(--blue);background:var(--soft);border:1px solid var(--soft2);border-radius:6px;padding:0 7px;margin-top:1px;letter-spacing:1px}
.qt{font-size:16.5px;line-height:1.55;margin:0;flex:1;min-width:220px;font-weight:600;color:#0f172a}
mark{background:#fef08a;color:inherit;border-radius:3px;padding:0 2px}
.tagpill{flex:none;font-size:11px;color:#475569;background:#fff;border:1px solid var(--line);border-radius:99px;padding:1px 8px;margin-top:3px}
.qa-toggle{margin-left:auto;margin-top:1px;flex:none;font-size:11px;color:#64748b;background:#fff;border:1px solid var(--line);border-radius:7px;padding:3px 9px;cursor:pointer;transition:.15s}
.qa-toggle:hover{color:var(--blue2);border-color:#bfdbfe;background:var(--soft)}
.qa.collapsed .bridge,.qa.collapsed .answer,.qa.collapsed .shots,.qa.collapsed .fb{display:none}

/* 问题截图：不裁切，完整可见 */
.shots{display:flex;gap:10px;flex-wrap:wrap;margin:14px 0 0}
.shots figure{margin:0}
.shots img{max-width:360px;width:auto;height:auto;max-height:240px;object-fit:contain;background:#fff;border:1px solid var(--line);border-radius:10px;cursor:zoom-in;display:block;transition:border-color .15s,box-shadow .15s}
.shots img:hover{border-color:#bfdbfe;box-shadow:0 10px 22px -14px rgba(37,99,235,.5)}
.shots figcaption{font-size:10.5px;color:var(--mute);margin-top:5px}

/* 问答分隔 */
.bridge{display:flex;align-items:center;gap:9px;padding:15px 22px 9px;color:var(--mute);font-size:11px;font-weight:600;letter-spacing:.8px}
.bridge:before,.bridge:after{content:"";flex:1;height:1px}
.bridge:before{background:linear-gradient(90deg,transparent,var(--line))}
.bridge:after{background:linear-gradient(90deg,var(--line),transparent)}
.bridge .arrow{color:var(--blue);font-size:13px;line-height:1}
.bridge .btxt{white-space:nowrap}

/* 回答正文 */
.answer{margin:0;padding:6px 22px 18px;background:#fff;color:var(--ink2)}
.answer p{margin:0 0 12px;line-height:1.85}
.answer ol,.answer ul{margin:0 0 14px;padding:0;list-style:none;counter-reset:step}
.answer ol>li{counter-increment:step;position:relative;padding-left:38px;margin-bottom:10px;line-height:1.85;min-height:24px}
.answer ol>li:before{content:counter(step);position:absolute;left:0;top:2px;width:24px;height:24px;border-radius:50%;background:var(--soft);color:var(--blue2);border:1px solid var(--soft2);font-size:11.5px;font-weight:700;text-align:center;line-height:24px}
.answer ul>li{position:relative;padding-left:19px;margin-bottom:6px}
.answer ul>li:before{content:"";position:absolute;left:3px;top:11px;width:5px;height:5px;border-radius:50%;background:#94a3b8}
.answer li p{margin:0}
.answer img{max-width:100%;height:auto;display:block;margin:12px 0;border:1px solid var(--line);border-radius:10px;cursor:zoom-in;transition:border-color .15s,box-shadow .15s}
/* 列表里的截图向左侧补齐到正文宽度：截图是车间对照的主要依据，不该被步骤缩进压窄 */
.answer ol>li img{margin-left:-38px;width:calc(100% + 38px);max-width:none}
.answer ul>li img{margin-left:-19px;width:calc(100% + 19px);max-width:none}
.answer img:hover{border-color:#bfdbfe;box-shadow:0 14px 30px -20px rgba(15,23,42,.5)}
.answer blockquote{margin:12px 0;padding:10px 14px;border-left:4px solid #f59e0b;background:var(--ambersoft);color:#78350f;border-radius:0 8px 8px 0;font-size:14px}
.answer blockquote p{margin:0}
.answer blockquote strong{color:#b45309}
.answer code{font-family:ui-monospace,Consolas,monospace;background:#f1f5f9;color:#be123c;padding:1px 5px;border-radius:4px;font-size:.9em}
.answer pre{background:#0f172a;color:#f8fafc;padding:10px 12px;border-radius:8px;overflow-x:auto}
.answer pre code{background:none;color:inherit;padding:0}
.answer hr{border:0;border-top:1px solid var(--line);margin:14px 0}
.answer>*:last-child{margin-bottom:0}
.html-attach{display:inline-flex;align-items:center;gap:11px;max-width:100%;margin:10px 0;padding:10px 14px 10px 11px;
  background:#f8fafc;border:1px solid var(--line);border-left:3px solid #2563eb;border-radius:9px;
  text-decoration:none;color:inherit;transition:background .15s,border-color .15s}
.html-attach:hover{background:#eff6ff;border-color:#bfdbfe;border-left-color:#1d4ed8}
.html-attach-ico{flex:0 0 auto;font:700 9.5px/1 ui-monospace,Consolas,monospace;letter-spacing:.06em;
  color:#fff;background:#2563eb;border-radius:5px;padding:7px 6px}
.html-attach-txt{display:flex;flex-direction:column;min-width:0}
.html-attach-txt b{font-size:13.5px;font-weight:600;color:#0f172a;overflow-wrap:anywhere}
.html-attach-txt em{font-style:normal;font-size:11px;color:#64748b;margin-top:2px}

/* ---------- 反馈 ---------- */
.fb{display:flex;align-items:center;gap:12px;flex-wrap:wrap;padding:14px 22px 16px;background:#f8fafc;border-top:1px solid var(--line2)}
.fb-q{display:inline-flex;align-items:center;gap:7px;font-size:12.5px;font-weight:600;color:#475569}
.fb-q:before{content:"?";flex:none;width:17px;height:17px;border-radius:50%;background:#fff;border:1px solid var(--line);color:var(--mute);font-size:11px;font-weight:700;display:inline-flex;align-items:center;justify-content:center;line-height:1}
.fb-acts{display:flex;gap:8px;margin-left:auto}
.fb-btn{display:inline-flex;align-items:center;justify-content:center;gap:6px;height:32px;padding:0 14px;border:1px solid var(--line);background:#fff;border-radius:99px;font-size:12.5px;color:#475569;cursor:pointer;white-space:nowrap;transition:transform .15s,box-shadow .15s,background .15s,border-color .15s,color .15s}
.fb-btn:hover{transform:translateY(-1px);box-shadow:0 8px 18px -12px rgba(15,23,42,.55)}
.fb-btn[data-fb="1"]:hover{border-color:#86efac;background:var(--greensoft);color:#047857}
.fb-btn[data-fb="0"]:hover{border-color:#fcd34d;background:var(--ambersoft);color:var(--amber)}
.fb-btn:disabled{opacity:.45;cursor:default;transform:none;box-shadow:none}
.fb-thanks{display:inline-flex;align-items:center;gap:7px;margin-left:auto;font-size:12px;font-weight:600;color:var(--green)}
.fb-thanks:before{content:"✓";flex:none;width:17px;height:17px;border-radius:50%;background:var(--green);color:#fff;font-size:11px;display:inline-flex;align-items:center;justify-content:center;line-height:1}
.fb.voted .fb-acts{display:none}


/* ---------- 其它 ---------- */
.blank,.empty{text-align:center;color:var(--mute);padding:44px 10px}
footer{padding:22px 20px 34px;text-align:center;font-size:11px;color:var(--mute);border-top:1px solid var(--line)}
.totop{position:fixed;right:22px;bottom:24px;z-index:30;width:38px;height:38px;border-radius:50%;border:1px solid var(--line);background:rgba(255,255,255,.95);color:#475569;font-size:15px;line-height:1;cursor:pointer;box-shadow:0 10px 24px -14px rgba(15,23,42,.6);transition:color .15s,border-color .15s,transform .15s}
.totop:hover{color:var(--blue);border-color:#bfdbfe;transform:translateY(-2px)}
.lightbox{position:fixed;inset:0;z-index:99;background:rgba(8,15,30,.92);backdrop-filter:blur(4px);display:flex;align-items:center;justify-content:center;padding:56px 24px 32px;cursor:zoom-out;animation:fade .18s ease}
@keyframes fade{from{opacity:0}to{opacity:1}}
.lightbox img{max-width:94vw;max-height:82vh;border-radius:10px;box-shadow:0 30px 80px -24px rgba(0,0,0,.7);cursor:zoom-out}
.lb-bar{position:absolute;left:0;right:0;top:0;display:flex;align-items:center;gap:14px;padding:13px 20px;font-size:12px}
.lb-cap{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:#94a3b8}
.lb-open{flex:none;color:#e2e8f0;text-decoration:none;border:1px solid rgba(255,255,255,.24);border-radius:8px;padding:5px 11px;font-size:11.5px}
.lb-open:hover{background:rgba(255,255,255,.12)}
.lb-close{flex:none;width:32px;height:32px;border-radius:50%;border:1px solid rgba(255,255,255,.24);background:transparent;color:#fff;font-size:19px;line-height:1;cursor:pointer}
.lb-close:hover{background:rgba(255,255,255,.14)}

/* ---------- 适配 ---------- */
@media(max-width:640px){
  .wrap{padding-left:14px;padding-right:14px}
  .hero{padding:28px 0 22px}
  h1{font-size:22px}
  .meta{font-size:11.5px}
  .searchrow{flex-wrap:wrap}
  .search{flex:1 1 100%;order:1}
  .result{order:2}
  .tools{order:3;margin-left:auto}
  .mini{height:36px;padding:0 10px}
  .qbox{padding:15px 16px 16px 18px}
  /* 标题独占一行：390px 下不至于被徽标和按钮挤到单字换行 */
  .qhead{gap:6px}
  /* 第一行：编号 + 问题 + 收起图标；第二行才是整行标题 */
  .num,.qlabel{order:1}
  .qa-toggle{order:2}
  .qt{order:3;flex:1 1 100%;font-size:15.5px;min-width:0;margin-top:5px;line-height:1.5}
  .tagpill{order:4;margin-top:0}
  .qa-toggle{font-size:0;width:28px;height:28px;padding:0;display:inline-flex;align-items:center;justify-content:center;margin-top:0}
  .qa-toggle::after{content:"⌄";font-size:16px;line-height:1;color:#64748b}
  .qa-toggle[aria-expanded="false"]::after{content:"⌃"}
  .bridge{padding:14px 16px 8px}
  .answer{padding:4px 16px 18px;font-size:15px}
  .answer ol>li{padding-left:32px}
  .answer ol>li img{margin-left:-32px;width:calc(100% + 32px)}
  .answer ul>li img{margin-left:-16px;width:calc(100% + 16px)}
  .fb{flex-direction:column;align-items:stretch;gap:10px;padding:14px 16px 16px}
  .fb-acts{margin-left:0}
  .fb-btn{flex:1;height:38px;font-size:13px}
  .fb-thanks{margin-left:0}
  .shots img{max-width:100%;max-height:230px}
  .search input{font-size:16px}
  .totop{right:14px;bottom:16px}
  .lightbox{padding:52px 12px 20px}
  body.bigfont{font-size:17px}
  body.bigfont .qt{font-size:17.5px}
  body.bigfont .answer{font-size:16.5px;line-height:1.9}
  body.bigfont .answer blockquote{font-size:16px}
  body.bigfont .fb-btn{font-size:14px;height:42px}
  body.bigfont .chip{font-size:13px;padding:6px 13px}
  body.bigfont .search input{font-size:17px}
}
@media print{
  .toolbar,.lightbox,.totop,footer,.fb{display:none!important}
  body{background:#fff}
  .hero{padding:0 0 12px}
  .hero:before{display:none}
  .qa{box-shadow:none;border-color:#e5e7eb;break-inside:avoid;page-break-inside:avoid}
  .qbox{background:#fff}
  .qa-toggle{display:none}
  .answer img{border-color:#e5e7eb}
  a{text-decoration:none;color:inherit}
}`

const shareJS = `(function(){
  var q = document.getElementById('q');
  var result = document.getElementById('result');
  var empty = document.getElementById('empty');
  var cards = [].slice.call(document.querySelectorAll('.qa'));
  var groups = [].slice.call(document.querySelectorAll('.group'));
  var filter = 'all';
  var query = '';
  var original = cards.map(function(c){
    return { title: c.querySelector('.qt').textContent, html: c.innerHTML };
  });
  var lb = document.getElementById('lightbox');
  var lbImg = document.getElementById('lightboxImg');
  var lbCap = document.getElementById('lightboxCap');
  var lbOpen = document.getElementById('lightboxOpen');
  var bar = document.getElementById('bar');
  var totop = document.getElementById('totop');

  function esc(s){ return String(s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;'); }
  function markTitle(i){
    var node = cards[i].querySelector('.qt');
    if (!query) { node.innerHTML = esc(original[i].title); return; }
    var safe = esc(original[i].title);
    var re = new RegExp('(' + query.replace(/[.*+?^${}()|[\]\\]/g,'\\$&') + ')','ig');
    node.innerHTML = safe.replace(re,'<mark>$1</mark>');
  }
  function apply(){
    var shown = 0;
    cards.forEach(function(c,i){
      var hay = (c.getAttribute('data-text')||'').toLowerCase();
      var catOk = filter==='all' || filter==='cat:'+c.getAttribute('data-cat') ||
        (filter.indexOf('tag:')===0 && (c.getAttribute('data-tags')||'').split('|').indexOf(filter.slice(4))>=0);
      var ok = catOk && (!query || hay.indexOf(query)>=0);
      c.hidden = !ok;
      if (ok){ shown++; markTitle(i); }
    });
    groups.forEach(function(g){
      var any = [].slice.call(g.querySelectorAll('.qa')).some(function(c){ return !c.hidden; });
      g.hidden = !any;
    });
    result.textContent = shown + ' / ' + cards.length + ' 条';
    empty.hidden = shown > 0;
  }
  q.addEventListener('input',function(){ query = q.value.trim().toLowerCase(); apply(); });
  document.addEventListener('keydown',function(e){
    if (e.key==='Escape'){
      if (lb && !lb.hidden){ closeLb(); return; }
      if (document.activeElement===q){ q.value=''; query=''; apply(); q.blur(); }
      return;
    }
    if (e.key==='/' && document.activeElement!==q){ e.preventDefault(); q.focus(); }
  });
  document.getElementById('chips').addEventListener('click',function(e){
    var b = e.target.closest('.chip'); if(!b) return;
    filter = b.getAttribute('data-filter');
    [].slice.call(this.querySelectorAll('.chip')).forEach(function(x){ x.classList.toggle('active', x===b); });
    apply();
  });
  var expanded = true;
  var expandBtn = document.getElementById('expand');
  function syncOne(card){
    var btn = card.querySelector('.qa-toggle');
    var open = !card.classList.contains('collapsed');
    if (btn){ btn.textContent = open ? '收起' : '展开'; btn.setAttribute('aria-expanded', String(open)); }
    return open;
  }
  function setAll(open){
    expanded = open;
    cards.forEach(function(c){ c.classList.toggle('collapsed', !open); syncOne(c); });
    expandBtn.textContent = open ? '收起全部' : '展开全部';
  }
  document.getElementById('list').addEventListener('click',function(e){
    var btn = e.target.closest('.qa-toggle');
    if(!btn) return;
    var card = btn.closest('.qa');
    card.classList.toggle('collapsed');
    var open = syncOne(card);
    if (open !== expanded) {
      var anyCollapsed = cards.some(function(c){ return c.classList.contains('collapsed'); });
      var anyOpen = cards.some(function(c){ return !c.classList.contains('collapsed'); });
      expandBtn.textContent = anyCollapsed && !anyOpen ? '展开全部' : (anyOpen && !anyCollapsed ? '收起全部' : '全部收起');
    }
  });
  expandBtn.addEventListener('click',function(){
    var anyOpen = cards.some(function(c){ return !c.classList.contains('collapsed'); });
    setAll(!anyOpen);
  });
  window.addEventListener('beforeprint',function(){ setAll(true); });
  document.getElementById('print').addEventListener('click',function(){ window.print(); });
  // 大字号模式：车间手机阅读友好；记住偏好
  var fsBtn = document.getElementById('fontsize');
  try { if (localStorage.getItem('momfaq_bigfont') === '1') document.body.classList.add('bigfont'); } catch(e){}
  if (fsBtn) fsBtn.addEventListener('click',function(){
    var on = document.body.classList.toggle('bigfont');
    try { localStorage.setItem('momfaq_bigfont', on ? '1' : '0'); } catch(e){}
    fsBtn.textContent = on ? 'A-' : 'A+';
  });
  // 单文件分享页里附件是 base64 内联的，点开时现造一个 blob 页，仍可离线使用。
  document.addEventListener('click',function(e){
    var a = e.target.closest('a.html-attach[data-html]');
    if(!a) return;
    var holder = document.getElementById('htmlbundles');
    if(!holder) return; // 走服务器版分享页，直接用 /html/xxx
    var map = {};
    try { map = JSON.parse(holder.textContent || '{}'); } catch (err) { map = {}; }
    var b64 = map[a.getAttribute('data-html')];
    if(!b64){ e.preventDefault(); alert('这个附件没有随分享页一起导出，请改用「下载分享包」。'); return; }
    e.preventDefault();
    var bin = atob(b64), bytes = new Uint8Array(bin.length);
    for(var i=0;i<bin.length;i++) bytes[i] = bin.charCodeAt(i);
    var url = URL.createObjectURL(new Blob([bytes], {type:'text/html;charset=utf-8'}));
    var win = window.open(url, '_blank');
    if(!win) alert('浏览器拦截了新窗口，请允许弹出窗口后重试。');
  });
  // 图片放大：点任意配图打开灯箱，带说明与原图入口；点遮罩或按 Esc 关闭。
  function openLb(img){
    var alt = img.getAttribute('alt') || '';
    if (alt.toLowerCase() === 'image') alt = '';
    lbImg.src = img.currentSrc || img.src;
    lbImg.alt = alt;
    lbCap.textContent = alt;
    lbOpen.href = lbImg.src;
    lb.hidden = false;
  }
  function closeLb(){ lb.hidden = true; }
  document.addEventListener('click',function(e){
    var img = e.target.closest('img');
    if(!img || img.closest('.lightbox')) return;
    openLb(img);
  });
  if (lb){
    lb.addEventListener('click',function(e){
      if (e.target.closest('.lb-close') || !e.target.closest('img')) closeLb();
    });
  }
  function focusLinked(){
    var m = location.hash.match(/item=([^&]+)/);
    if(!m) return;
    var id = decodeURIComponent(m[1]);
    [].slice.call(document.querySelectorAll('.qa.linked')).forEach(function(c){ c.classList.remove('linked'); });
    var el = document.getElementById('qa-' + id);
    if(!el) return;
    el.classList.add('linked');
    setTimeout(function(){ el.scrollIntoView({block:'center', behavior:'smooth'}); }, 60);
  }
  // 滚动时给工具条加投影、超过一屏显示「回到顶部」
  function onScroll(){
    var y = window.pageYOffset || document.documentElement.scrollTop || 0;
    if (bar) bar.classList.toggle('stuck', y > 8);
    if (totop) totop.hidden = y < 700;
  }
  window.addEventListener('scroll', onScroll, {passive:true});
  if (totop) totop.addEventListener('click', function(){ window.scrollTo({top:0, behavior:'smooth'}); });
  onScroll();

  window.addEventListener('hashchange', focusLinked);
  apply();
  focusLinked();

  // ---- 埋点与反馈：只有从服务器打开时才上报，离线文件静默失败 ----
  var LANG = document.body.getAttribute('data-lang') || '';
  function track(payload){
    try {
      payload.lang = LANG;
      fetch('/api/share/track', { method:'POST', keepalive:true,
        headers:{'Content-Type':'application/json'}, body: JSON.stringify(payload) }).catch(function(){});
    } catch(e){}
  }
  var trackTimer = null;
  q.addEventListener('input', function(){
    clearTimeout(trackTimer);
    trackTimer = setTimeout(function(){
      var kw = q.value.trim();
      if (!kw) return;
      var shown = [].slice.call(cards).filter(function(c){ return !c.hidden; }).length;
      track({ kind:'search', kw:kw, ok: shown > 0 });
    }, 800);
  });
  cards.forEach(function(c){
    var t = c.querySelector('.qa-toggle');
    if (t) t.addEventListener('click', function(){ track({ kind:'view', itemId: c.getAttribute('data-id') }); });
  });
  [].slice.call(document.querySelectorAll('.fb')).forEach(function(fb){
    fb.addEventListener('click', function(e){
      var btn = e.target.closest('.fb-btn');
      if (!btn) return;
      var card = fb.closest('.qa');
      track({ kind:'feedback', itemId: card ? card.getAttribute('data-id') : '', ok: btn.getAttribute('data-fb') === '1' });
      fb.querySelectorAll('.fb-btn').forEach(function(b){ b.disabled = true; });
      fb.classList.add('voted');
      var th = fb.querySelector('.fb-thanks');
      if (th) th.hidden = false;
    });
  });
})();`
