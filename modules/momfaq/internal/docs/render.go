package docs

import (
	"bytes"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
)

var mdEngine = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	goldmark.WithRendererOptions(html.WithUnsafe()), // 允许 <details>/<summary> 这类原样 HTML
)

// ==高亮== 是为不懂 Markdown 的用户准备的友好语法（工具栏「高亮」按钮生成），
// goldmark 不支持，这里先替换成 <mark>（bluemonday 白名单已放行）再交给引擎。
var reMarkSyntax = regexp.MustCompile(`==([^=\n]+)==`)

// RenderMarkdown 把 Markdown 渲染成 HTML 片段。
func RenderMarkdown(md string) string {
	var buf bytes.Buffer
	if err := mdEngine.Convert([]byte(reMarkSyntax.ReplaceAllString(md, "<mark>$1</mark>")), &buf); err != nil {
		return "<p>" + EscapeHTML(md) + "</p>"
	}
	return RenderAttachLinks(SanitizeHTML(buf.String()))
}

// 回答里用 [标题](html:文件名.html) 引用一个可交互 HTML 附件。
// 这里把它换成一张「附件卡片」，点击在新标签页打开（由服务端以 CSP sandbox 隔离）。
var reAttachLink = regexp.MustCompile(`<a href="html:([^"]+)"[^>]*>([\s\S]*?)</a>`)

var reSafeAttachName = regexp.MustCompile(`^[A-Za-z0-9._-]+\.html?$`)

// SafeAttachName 校验附件文件名。所有从 Markdown 正文里取出的附件名都必须过这一关，
// 否则构造 `../../secret.html` 就能把工作目录外的文件内联进分享页 / ZIP。
func SafeAttachName(name string) bool {
	name = strings.TrimSpace(name)
	name = strings.TrimPrefix(name, "./html/")
	name = strings.TrimPrefix(name, "/html/")
	return reSafeAttachName.MatchString(name)
}

// CleanAttachName 返回规范化后的安全文件名；不安全时返回空串。
func CleanAttachName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimPrefix(name, "./html/")
	name = strings.TrimPrefix(name, "/html/")
	if !SafeAttachName(name) {
		return ""
	}
	return name
}

// RenderAttachLinks 把 html: 链接改写成附件卡片。
func RenderAttachLinks(html string) string {
	return reAttachLink.ReplaceAllStringFunc(html, func(m string) string {
		sub := reAttachLink.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		name := CleanAttachName(sub[1])
		if name == "" {
			return m
		}
		label := strings.TrimSpace(sub[2])
		if label == "" {
			label = name
		}
		return `<a class="html-attach" href="/html/` + EscapeHTML(name) + `" target="_blank" rel="noopener noreferrer"` +
			` data-html="` + EscapeHTML(name) + `" title="在新页面打开交互页面：` + EscapeHTML(name) + `">` +
			`<span class="html-attach-ico">HTML</span>` +
			`<span class="html-attach-txt"><b>` + label + `</b><em>可交互页面 · 在新页面打开</em></span>` +
			`</a>`
	})
}

// HTMLAttachRefs 取出正文里引用的附件文件名，供断链检查与打包使用。
func HTMLAttachRefs(md string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range reAttachMDRef.FindAllStringSubmatch(md, -1) {
		name := CleanAttachName(m[1])
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

var reAttachMDRef = regexp.MustCompile(`\]\(html:([^)]+)\)`)

// AttachToRelative 把 MD 里的 html:xxx 改成 ./html/xxx，用于 ZIP 交付件。
func AttachToRelative(md string) string {
	return reAttachMDRef.ReplaceAllStringFunc(md, func(m string) string {
		sub := reAttachMDRef.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		name := CleanAttachName(sub[1])
		if name == "" {
			return m
		}
		return "](./html/" + name + ")"
	})
}

var reRelImage = regexp.MustCompile(`(!\[[^\]]*\]\()\./images/`)

// AbsolutizeImages 把 Markdown 里的 ./images/x.webp 改成 /images/x.webp，
// 这样打印页、预览页在任意路由下都能取到图片。
func AbsolutizeImages(md string) string {
	return reRelImage.ReplaceAllString(md, "${1}/images/")
}

// ImageRefs 返回 Markdown 正文里所有 ![]() 引用的 src。
func ImageRefs(md string) []string {
	out := []string{}
	for _, m := range reImg.FindAllStringSubmatch(md, -1) {
		if len(m) > 2 {
			out = append(out, strings.TrimSpace(m[2]))
		}
	}
	return out
}

// LocalImages 从一批 Markdown 文本里收集 ./images/ 与 /images/ 引用，返回文件名集合。
func LocalImages(texts ...string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range texts {
		for _, m := range reImg.FindAllStringSubmatch(t, -1) {
			src := strings.TrimSpace(m[2])
			name := ""
			switch {
			case strings.HasPrefix(src, "./images/"):
				name = strings.TrimPrefix(src, "./images/")
			case strings.HasPrefix(src, "images/"):
				name = strings.TrimPrefix(src, "images/")
			case strings.HasPrefix(src, "/images/"):
				name = strings.TrimPrefix(src, "/images/")
			}
			if name == "" || strings.ContainsAny(name, "/\\") {
				continue
			}
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}
