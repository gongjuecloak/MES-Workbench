package docs

import (
	"regexp"
	"sync"

	"github.com/microcosm-cc/bluemonday"
)

// 回答正文允许来自外部 MD / CSV / DOCX，渲染前必须做白名单净化。
// goldmark 只负责 Markdown 语法，原始 HTML 要靠这里关住 XSS。
var (
	sanitizeOnce   sync.Once
	sanitizePolicy *bluemonday.Policy
)

func htmlPolicy() *bluemonday.Policy {
	sanitizeOnce.Do(func() {
		p := bluemonday.NewPolicy()
		p.AllowElements(
			"a", "b", "blockquote", "br", "code", "del", "details", "div", "em",
			"h1", "h2", "h3", "h4", "h5", "h6", "hr", "i", "img", "li", "mark",
			"ol", "p", "pre", "s", "small", "span", "strong", "sub", "summary",
			"sup", "table", "tbody", "td", "th", "thead", "tr", "u", "ul",
		)
		p.AllowAttrs("class", "id", "title", "data-html").Globally()
		p.AllowAttrs("href", "target", "rel").OnElements("a")
		p.AllowAttrs("src", "alt", "width", "height").OnElements("img")
		p.AllowAttrs("open").OnElements("details")
		// GFM 勾选清单（- [ ] / - [x]）由 goldmark 渲染成 <input type="checkbox">，
		// 只放行 checkbox 形态，其余 input 一律剥掉。
		p.AllowAttrs("type").Matching(regexp.MustCompile(`^checkbox$`)).OnElements("input")
		p.AllowAttrs("checked", "disabled").OnElements("input")
		p.AllowStandardURLs()
		p.AllowURLSchemes("html") // [标题](html:xxx.html) 附件链接
		p.AllowDataURIImages()
		sanitizePolicy = p
	})
	return sanitizePolicy
}

// SanitizeHTML 只保留 FAQ 正文需要的标签与属性，剥离 script / iframe / svg /
// on* 事件、javascript: 链接等危险内容。
func SanitizeHTML(raw string) string {
	return htmlPolicy().Sanitize(raw)
}
