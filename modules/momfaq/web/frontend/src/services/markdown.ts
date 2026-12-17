// 客户端 Markdown 渲染：供预览、详情、可视化编辑回填共用。
// 用 marked（GFM：表格 / 任务清单 / 删除线）+ DOMPurify 白名单净化，
// 保证「可视化编辑器看到的」与「详情页/导出看到的」是同一套解析结果。
import { marked } from 'marked'
import DOMPurify from 'dompurify'

// 后端 bluemonday 用近似白名单，这里保持同构，避免前端能注入后端会剥掉的东西
const ALLOWED_TAGS = [
  'p', 'br', 'strong', 'b', 'em', 'i', 'del', 's', 'code', 'pre', 'blockquote',
  'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'ul', 'ol', 'li', 'hr', 'a', 'img',
  'table', 'thead', 'tbody', 'tr', 'th', 'td', 'mark', 'input', 'span', 'sup', 'sub',
  'div', 'details', 'summary',
]
const ALLOWED_ATTR = [
  'href', 'src', 'alt', 'title', 'class', 'type', 'checked', 'disabled',
  'start', 'colspan', 'rowspan', 'align', 'target', 'rel',
]

export function escapeHtml(s: string) {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
}

// 内容里的图片是相对路径（./images/xxx 或 ../images/xxx），在 SPA 深层路由下
// 浏览器会错误解析成 /content/images/...；统一归一到站点绝对路径 /images/...
export function normalizeImageSrc(src: string): string {
  if (/^(https?:|data:|blob:|\/)/.test(src)) return src
  const m = src.match(/(?:\.\.\/|\.\/)*images\//)
  if (m) return '/' + src.slice(m[0].length - 'images/'.length)
  try { return new URL(src, location.origin + '/').href } catch { return src }
}

// `==高亮==` 是本项目自定义语法；marked 不认识，先转成 <mark>，
// 但必须跳过代码块/行内代码，否则会把代码里的 == 也吃掉。
function preprocessHighlight(md: string): string {
  let inFence = false
  return md.split('\n').map(line => {
    if (/^\s*```/.test(line)) { inFence = !inFence; return line }
    if (inFence) return line
    return line.replace(/==([^=\n`]+)==/g, '<mark>$1</mark>')
  }).join('\n')
}

/** Markdown → 安全 HTML（GFM：表格、任务清单、删除线；支持 ==高亮==） */
export function renderMarkdown(md: string): string {
  if (!md) return ''
  const raw = marked.parse(preprocessHighlight(md), { async: false, gfm: true, breaks: false }) as string
  // 相对图片路径归一化（只处理 src="..."，不碰代码块里的示例文本）
  const fixed = raw.replace(/src="((?:\.\.\/|\.\/)+images\/[^"]*)"/g, (_m, src) => `src="${normalizeImageSrc(src)}"`)
  const fragment = DOMPurify.sanitize(fixed, {
    RETURN_DOM_FRAGMENT: true,
    ALLOWED_TAGS,
    ALLOWED_ATTR,
    // html: 是本项目「附件/交互页面」的自定义链接协议（阅读页会用 blob 打开），
    // DOMPurify 默认会剥掉它，导致链接退化成纯文本、编辑保存后丢失附件引用。
    ALLOWED_URI_REGEXP: /^(?:(?:https?|mailto|tel|html):|[^a-z]|[a-z+.\-]+(?:[^a-z+.\-:]|$))/i,
  })
  if (!fragment) return ''
  for (const img of fragment.querySelectorAll('img[title]')) {
    const title = img.getAttribute('title') || ''
    const match = title.match(/(?:^| )wb-width=([1-9]\d{0,3}|(?:[1-9]\d?|100)%)$/)
    if (!match) continue
    img.setAttribute('width', match[1])
    if(match[1].endsWith('%')) (img as HTMLImageElement).style.width='calc('+match[1]+' - 6px)'
    img.setAttribute('title', title.slice(0, match.index))
  }
  for (const link of fragment.querySelectorAll('a[href]')) {
    const href = link.getAttribute('href') || ''
    const match = /^(?:html:(?:(?:\.\/|\/)html\/)?|(?:\.\/|\/)?html\/)([\w.-]+\.html?)$/i.exec(href)
    if (match) {
      link.setAttribute('href', '/html/' + match[1])
      link.setAttribute('target', '_blank')
      link.setAttribute('rel', 'noopener noreferrer')
      link.classList.add('html-attach')
      link.setAttribute('title', '打开 HTML 附件 · ' + match[1])
    } else if (/^html:/i.test(href)) {
      link.removeAttribute('href')
    }
  }
  const wrapper = document.createElement('div')
  wrapper.append(fragment)
  return wrapper.innerHTML
}

/** 纯文本摘要（列表/搜索高亮用），去掉标记符号 */
export function plainText(md: string, max = 160): string {
  const html = renderMarkdown(md)
  const text = html.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim()
  return text.length > max ? text.slice(0, max) + '…' : text
}
