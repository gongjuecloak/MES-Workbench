// 往返校验：Markdown → HTML（可视化编辑器载入）→ Markdown（保存）→ HTML
// 语义等价即通过：标签结构 + 文本内容一致，忽略空白与属性细节差异。
import './setup-dom.js'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { renderMarkdown } from '../src/services/markdown'
import { htmlToMarkdown } from '../src/services/html2md'

function stripFrontmatter(md) {
  if (!md.startsWith('---')) return md
  const end = md.indexOf('\n---', 3)
  if (end < 0) return md
  return md.slice(end + 4)
}

function skeleton(html) {
  // 只保留标签名与文本，去掉属性与空白，用于结构比对
  const tags = []
  const re = /<(\/?[a-zA-Z0-9]+)[^>]*>|([^<]+)/g
  let m
  while ((m = re.exec(html))) {
    if (m[1]) tags.push('<' + m[1].toLowerCase() + '>')
    else {
      const t = m[2].replace(/\s+/g, ' ').trim()
      if (t) tags.push(t)
    }
  }
  return tags.join('|')
}

const root = process.argv[2] || '../data/content'
const files = []
;(function walk(dir) {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name)
    if (statSync(p).isDirectory()) walk(p)
    else if (name.endsWith('.md')) files.push(p)
  }
})(root)

let pass = 0
const fails = []

for (const f of files) {
  const md = stripFrontmatter(readFileSync(f, 'utf8')).trim()
  const html1 = renderMarkdown(md)
  const md2 = htmlToMarkdown(html1)
  const html2 = renderMarkdown(md2)
  const same = skeleton(html1) === skeleton(html2)
  if (same) pass++
  else fails.push({ f, html1, md2, html2 })
}

console.log(`往返校验：${pass}/${files.length} 通过`)
for (const fail of fails.slice(0, 3)) {
  console.log('\n--- 失败:', fail.f)
  console.log('原始 HTML:', fail.html1.slice(0, 200))
  console.log('转回 MD  :', fail.md2.slice(0, 200).replace(/\n/g, '⏎'))
  console.log('再转 HTML:', fail.html2.slice(0, 200))
}

// 额外用例：表格 / 任务清单 / 高亮 / 代码块 / 斜体 / 链接
const cases = [
  ['表格', '| 项目 | 数值 |\n| --- | --- |\n| A | 1 |\n| B | 2 |'],
  ['任务清单', '- [x] 已完成\n- [ ] 未完成'],
  ['高亮', '这里有 ==重点== 内容'],
  ['代码块', '```go\nfunc main() {}\n```'],
  ['下划线斜体', '这是 _强调_ 文字'],
  ['链接与图片', '[官网](https://example.com) ![图](./images/a.webp)'],
  ['标题与引用', '### 小标题\n\n> 引用一行'],
]
let casePass = 0
for (const [name, md] of cases) {
  const h1 = renderMarkdown(md)
  const back = htmlToMarkdown(h1)
  const h2 = renderMarkdown(back)
  const ok = skeleton(h1) === skeleton(h2)
  if (ok) casePass++
  else console.log(`\n用例失败：${name}\n  原始: ${h1}\n  MD  : ${back.replace(/\n/g, '⏎')}\n  再转: ${h2}`)
}
console.log(`语法用例：${casePass}/${cases.length} 通过`)

process.exit(pass === files.length && casePass === cases.length ? 0 : 1)
