// HTML → Markdown（可视化编辑器保存时用）。
// 与 markdown.ts 的解析方向对称：保证「打开 → 编辑 → 保存」不改变原有格式语义，
// 图片仍写回相对路径 ./images/xxx，与现有文档保持一致。
import TurndownService from 'turndown'
import { tables, strikethrough } from 'turndown-plugin-gfm'

let td: TurndownService | null = null

function service(): TurndownService {
  if (td) return td
  td = new TurndownService({
    headingStyle: 'atx',        // ## 标题
    hr: '---',
    bulletListMarker: '-',      // 与现有文档一致
    codeBlockStyle: 'fenced',   // ``` 代码块
    emDelimiter: '_',           // 现有文档用 _斜体_
    strongDelimiter: '**',
    linkStyle: 'inlined',
  })
  // 只用表格与删除线：任务清单自己处理，gfm 的 taskListItems 会与自定义规则重复加 [x]
  td.use([tables, strikethrough])
  td.addRule('htmlAttachment', {
    filter: node => node.nodeName === 'A' && /^\/html\/[\w.-]+\.html?$/i.test(node.getAttribute('href') || ''),
    replacement: (text, node) => {
      const name = (node as HTMLElement).getAttribute('href')!.slice(6)
      return '[' + (text || name) + '](html:' + name + ')'
    },
  })

  // 图片：把运行时归一化的 /images/x 写回相对路径 ./images/x
  td.addRule('imageRel', {
    filter: 'img',
    replacement: (_content, node) => {
      const el = node as HTMLImageElement
      const src = (el.getAttribute('src') || '').replace(/^\/images\//, './images/')
      const alt = el.getAttribute('alt') || ''
      const title = el.getAttribute('title')
      if (!src) return ''
      const width = el.getAttribute('width') || ''
      const caption = [title, /^(?:[1-9]\d{0,3}|(?:[1-9]\d?|100)%)$/.test(width) ? 'wb-width=' + width : ''].filter(Boolean).join(' ')
      return `![${alt}](${src}${caption ? ` "${caption}"` : ''})`
    },
  })

  // 高亮：<mark> → ==文本==
  td.addRule('highlight', {
    filter: ['mark'],
    replacement: (content) => `==${content}==`,
  })

  // 任务清单：TipTap 是 ul[data-type=taskList] > li[data-checked]，原生是 li > input[type=checkbox]
  td.addRule('taskItemTipTap', {
    filter: (node) =>
      node.nodeName === 'LI' &&
      node.parentNode?.nodeName === 'UL' &&
      (node as HTMLElement).hasAttribute('data-checked'),
    replacement: (content, node) => {
      const checked = (node as HTMLElement).getAttribute('data-checked') === 'true'
      const text = content.replace(/^\s*\[[ xX]\]\s*/, '').replace(/\n+/g, ' ').trim()
      return `- [${checked ? 'x' : ' '}] ${text}\n`
    },
  })

  td.addRule('taskItemNative', {
    filter: (node) =>
      node.nodeName === 'LI' &&
      !!node.querySelector?.('input[type="checkbox"]'),
    replacement: (content, node) => {
      const box = node.querySelector('input[type="checkbox"]') as HTMLInputElement | null
      const checked = !!box?.checked || !!box?.hasAttribute('checked')
      const text = content.replace(/\n+/g, ' ').trim()
      return `- [${checked ? 'x' : ' '}] ${text}\n`
    },
  })

  // 表格单元格里 TipTap 会塞 <p>，直接输出会带换行破坏表格；这里压成一行
  td.addRule('tableCell', {
    filter: ['th', 'td'],
    replacement: (content, node) => {
      const idx = node.parentNode ? Array.prototype.indexOf.call(node.parentNode.childNodes, node) : 0
      const prefix = idx === 0 ? '| ' : ''
      return `${prefix}${content.trim().replace(/\n+/g, ' ')} |`
    },
  })

  return td
}

/** 预处理：清掉 TipTap 表格的 colgroup，单元格内的段落压平 */
function cleanHtml(html: string): string {
  if (!html) return ''
  if (typeof document === 'undefined') return html
  const box = document.createElement('div')
  box.innerHTML = html

  box.querySelectorAll('colgroup').forEach(n => n.remove())

  box.querySelectorAll('td, th').forEach(cell => {
    const parts: string[] = []
    cell.childNodes.forEach(ch => {
      if (ch.nodeType === 1 && (ch as Element).tagName === 'P') {
        parts.push((ch as Element).innerHTML)
      } else if (ch.nodeType === 3) {
        parts.push(ch.textContent || '')
      } else if (ch.nodeType === 1) {
        parts.push((ch as Element).outerHTML)
      }
    })
    cell.innerHTML = parts.join(' ')
  })

  // 空段落是可视化编辑常见的占位残留，去掉避免产生多余空行
  box.querySelectorAll('p').forEach(p => {
    if (!p.textContent?.trim() && !p.querySelector('img')) p.remove()
  })

  return box.innerHTML
}

/** HTML → Markdown；结果会做轻量规范化（去掉 3 个以上空行、行尾空格） */
export function htmlToMarkdown(html: string): string {
  if (!html) return ''
  const cleaned = cleanHtml(html)
  let md = service().turndown(cleaned)
  md = md
    .split('\n')
    .map(l => l.replace(/\s+$/, ''))
    .join('\n')
    // turndown 的列表项会多补一个空格（`-  文本` / `1.  文本`），
    // 统一成项目现有写法，避免每次保存都产生无意义的整篇 diff。
    .replace(/^( {0,3})([-*+])\s{2,}/gm, '$1$2 ')
    .replace(/^( {0,3})(\d+)\.\s{2,}/gm, '$1$2. ')
    .replace(/\n{3,}/g, '\n\n')
    .trim()
  return md
}

/** 判断一段 Markdown 是否「可视化编辑器能无损表达」：含原始 HTML 时提示用户用源码模式 */
export function hasRawHtml(md: string): boolean {
  const stripped = md
    .replace(/```[\s\S]*?```/g, '')
    .replace(/`[^`\n]*`/g, '')
  return /<\/?[a-zA-Z][^>]*>/.test(stripped)
}
