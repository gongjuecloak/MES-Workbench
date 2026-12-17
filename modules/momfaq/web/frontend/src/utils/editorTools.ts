// 编辑器文本操作工具：迁移自旧版成熟逻辑，保证 Markdown 无损。

export interface TextAreaApi {
  value: string
  selectionStart: number
  selectionEnd: number
  focus(): void
  setSelectionRange(a: number, b: number): void
  dispatchEvent(e: Event): boolean
}

export function insertAtCursor(ta: TextAreaApi, text: string) {
  const s = ta.selectionStart, e = ta.selectionEnd
  ta.value = ta.value.slice(0, s) + text + ta.value.slice(e)
  ta.focus()
  const pos = s + text.length
  ta.setSelectionRange(pos, pos)
  ta.dispatchEvent(new Event('input', { bubbles: true }))
}

export function wrapSelection(ta: TextAreaApi, before: string, after: string, placeholder: string) {
  const s = ta.selectionStart, e = ta.selectionEnd
  const sel = ta.value.slice(s, e) || placeholder
  ta.value = ta.value.slice(0, s) + before + sel + after + ta.value.slice(e)
  ta.focus()
  ta.setSelectionRange(s + before.length, s + before.length + sel.length)
  ta.dispatchEvent(new Event('input', { bubbles: true }))
}

export function prefixLines(ta: TextAreaApi, prefix: string) {
  const s = ta.selectionStart, e = ta.selectionEnd
  const block = ta.value.slice(s, e)
  const lines = block.split('\n').map(l => prefix + l).join('\n')
  ta.value = ta.value.slice(0, s) + lines + ta.value.slice(e)
  ta.focus()
  ta.setSelectionRange(s, s + lines.length)
  ta.dispatchEvent(new Event('input', { bubbles: true }))
}

export function numberLines(ta: TextAreaApi) {
  const s = ta.selectionStart, e = ta.selectionEnd
  const block = ta.value.slice(s, e)
  const lines = block.split('\n').map((l, i) => `${i + 1}. ${l.replace(/^\d+\.\s*/, '')}`).join('\n')
  ta.value = ta.value.slice(0, s) + lines + ta.value.slice(e)
  ta.focus()
  ta.setSelectionRange(s, s + lines.length)
  ta.dispatchEvent(new Event('input', { bubbles: true }))
}

export function makeTableMd(rows: number, cols: number) {
  const line = (fill: string) => '|' + Array(cols).fill(fill).join('|') + '|'
  const body: string[] = []
  for (let i = 0; i < rows; i++) body.push(line(i === 0 ? ' 表头 ' : (i === 1 ? ' --- ' : ' 内容 ')))
  if (rows < 2) body.push(line(' --- '))
  return '\n' + body.join('\n') + '\n'
}

export function clearFormat(ta: TextAreaApi) {
  const s = ta.selectionStart, e = ta.selectionEnd
  const sel = ta.value.slice(s, e)
  const clean = sel
    .replace(/^#{1,4}\s+/gm, '')
    .replace(/^\s*[-*]\s+|^\s*\d+\.\s+|^\s*-\s+\[[ xX]\]\s+/gm, '')
    .replace(/^&gt;\s?/gm, '')
    .replace(/\*\*|__|==|~~|`/g, '')
  ta.value = ta.value.slice(0, s) + clean + ta.value.slice(e)
  ta.focus()
  ta.setSelectionRange(s, s + clean.length)
  ta.dispatchEvent(new Event('input', { bubbles: true }))
}

/** 选中区工具分发。返回 true 表示已处理 */
export function applyTool(ta: TextAreaApi, kind: string, opts?: { url?: string; rows?: number; cols?: number }): boolean {
  switch (kind) {
    case 'bold': wrapSelection(ta, '**', '**', '加粗文字'); return true
    case 'italic': wrapSelection(ta, '*', '*', '斜体文字'); return true
    case 'strike': wrapSelection(ta, '~~', '~~', '删除线文字'); return true
    case 'code': wrapSelection(ta, '`', '`', '字段名'); return true
    case 'hl': wrapSelection(ta, '==', '==', '重点内容'); return true
    case 'link': {
      const url = opts?.url
      if (!url) return false
      const s = ta.selectionStart, e = ta.selectionEnd
      const sel = ta.value.slice(s, e) || url
      ta.value = ta.value.slice(0, s) + `[${sel}](${url})` + ta.value.slice(e)
      ta.focus(); ta.setSelectionRange(s, s + sel.length + url.length + 3)
      ta.dispatchEvent(new Event('input', { bubbles: true })); return true
    }
    case 'warn': insertAtCursor(ta, '\n> **注意**：这里写风险或前置条件\n\n'); return true
    case 'quote': insertAtCursor(ta, '\n> 引用内容\n\n'); return true
    case 'h': insertAtCursor(ta, '\n#### 小标题\n'); return true
    case 'ul': insertAtCursor(ta, '- 第一点\n- 第二点\n'); return true
    case 'ol': numberLines(ta); return true
    case 'check': insertAtCursor(ta, '- [ ] 待办事项一\n- [ ] 待办事项二\n'); return true
    case 'steps': insertAtCursor(ta, '1. 第一步：\n2. 第二步：\n3. 第三步：\n'); return true
    case 'hr': insertAtCursor(ta, '\n---\n'); return true
    case 'table': insertAtCursor(ta, makeTableMd(opts?.rows || 3, opts?.cols || 3)); return true
    case 'clear': clearFormat(ta); return true
    case 'info': insertAtCursor(ta, '\n> **说明**：这里补充背景信息\n\n'); return true
    case 'tipbox': insertAtCursor(ta, '\n> **提示**：这里写现场操作建议\n\n'); return true
    default: return false
  }
}

/** 回车续列表 */
export function continueListOnEnter(ta: TextAreaApi, e: KeyboardEvent): boolean {
  if (e.key !== 'Enter' || e.shiftKey) return false
  const pos = ta.selectionStart
  const before = ta.value.slice(0, pos)
  const lineStart = before.lastIndexOf('\n') + 1
  const line = before.slice(lineStart)
  const m = line.match(/^(\s*)([-*]\s+|-\s+\[[ xX]\]\s+|\d+\.\s+)/)
  if (!m) return false
  if (!line.trim()) { // 空列表项：退出列表
    e.preventDefault()
    ta.value = ta.value.slice(0, lineStart) + ta.value.slice(pos)
    ta.setSelectionRange(lineStart, lineStart)
    ta.dispatchEvent(new Event('input', { bubbles: true }))
    return true
  }
  let next = m[2].replace(/^\d+\./, (n) => String(parseInt(n) + 1))
  if (/\[[ xX]\]/.test(next)) next = '- [ ] '
  e.preventDefault()
  insertAtCursor(ta, '\n' + m[1] + next)
  return true
}

/** Word / 网页富文本粘贴清洗为 Markdown */
export function cleanHtmlToMd(html: string): string {
  const doc = new DOMParser().parseFromString(html, 'text/html')
  doc.querySelectorAll('script,style,meta,link').forEach(el => el.remove())
  const listTag = (el: Element, ordered: boolean): string => {
    return Array.from(el.children).map((li, i) => {
      const txt = (li as HTMLElement).innerText.trim()
      return `${ordered ? `${i + 1}.` : '-'} ${txt}`
    }).join('\n')
  }
  function walk(node: Node): string {
    if (node.nodeType === Node.TEXT_NODE) return (node.textContent || '').replace(/\s+/g, ' ')
    if (node.nodeType !== Node.ELEMENT_NODE) return ''
    const el = node as HTMLElement
    const tag = el.tagName.toLowerCase()
    if (tag === 'br') return '\n'
    if (tag === 'ul') return '\n' + listTag(el, false) + '\n'
    if (tag === 'ol') return '\n' + listTag(el, true) + '\n'
    if (tag === 'p' || tag === 'div') return '\n' + Array.from(el.childNodes).map(walk).join('') + '\n'
    if (tag === 'strong' || tag === 'b') return `**${Array.from(el.childNodes).map(walk).join('')}**`
    if (tag === 'em' || tag === 'i') return `*${Array.from(el.childNodes).map(walk).join('')}*`
    if (tag === 'u') return Array.from(el.childNodes).map(walk).join('')
    if (tag === 'code') return '`' + el.innerText + '`'
    if (tag === 'a') return `[${el.innerText}](${el.getAttribute('href') || ''})`
    if (tag === 'img') return `![${el.getAttribute('alt') || ''}](${el.getAttribute('src') || ''})`
    if (/^h[1-4]$/.test(tag)) return `\n${'#'.repeat(Number(tag[1]))} ${el.innerText}\n`
    return Array.from(el.childNodes).map(walk).join('')
  }
  const out = Array.from(doc.body.childNodes).map(walk).join('')
  return out.replace(/\n{3,}/g, '\n\n').trim()
}

export const TEMPLATES: Record<string, { label: string; q: string; a: string; desc: string }> = {
  faq: {
    label: '常见问题', desc: '一问一答的标准格式',
    q: '问题标题：这里写用户遇到的具体问题？',
    a: '简要回答：先给结论。\n\n详细说明：\n1. 背景与适用条件\n2. 处理步骤\n3. 验证结果\n',
  },
  troubleshoot: {
    label: '故障排查', desc: '现象—原因—步骤—验证',
    q: '出现「XX 异常/报错」时如何排查？',
    a: '**问题现象**\n描述异常表现与触发场景。\n\n**可能原因**\n1. 原因一\n2. 原因二\n\n**处理步骤**\n1. 第一步\n2. 第二步\n\n**验证结果**\n确认恢复正常的标准。\n',
  },
  guide: {
    label: '操作指导', desc: '面向现场的步骤化说明',
    q: '如何完成「XX 操作」？',
    a: '**适用场景**\n说明何时需要此操作。\n\n**操作步骤**\n1. 步骤一\n2. 步骤二\n3. 步骤三\n\n**注意事项**\n> **注意**：列出风险与限制条件。\n',
  },
  config: {
    label: '系统配置', desc: '参数与配置说明',
    q: '「XX 参数/开关」如何配置？',
    a: '**配置位置**\n说明在哪个系统/菜单。\n\n| 参数 | 值 | 说明 |\n| --- | --- | --- |\n| 参数1 | 值1 | 说明1 |\n\n**生效范围与影响**\n说明配置后的影响。\n',
  },
  process: {
    label: '业务流程', desc: '流程与角色说明',
    q: '「XX 流程」的完整步骤是什么？',
    a: '**流程概述**\n一句话说明。\n\n**参与角色**\n- 角色一：职责\n- 角色二：职责\n\n**流程步骤**\n1. 发起\n2. 审批\n3. 完成\n',
  },
  query: {
    label: '数据查询', desc: '报表与查询方法',
    q: '如何查询「XX 数据」？',
    a: '**查询入口**\n说明菜单路径。\n\n**筛选条件**\n- 条件一\n- 条件二\n\n**结果说明**\n解释字段含义。\n',
  },
  api: {
    label: '接口异常', desc: '接口报错排查',
    q: '接口「XX」返回错误如何排查？',
    a: '**错误现象**\n错误码与返回信息。\n\n**排查步骤**\n1. 检查网络与地址\n2. 查看接口日志\n3. 确认基础数据\n\n**代码与报错**\n```\n错误日志粘贴在这里\n```\n',
  },
  device: {
    label: '设备异常', desc: '设备/工位机问题',
    q: '「XX 设备」出现异常如何处理？',
    a: '**异常现象**\n描述表现。\n\n**排查方向**\n1. 电源/网络连接\n2. 硬件状态\n3. 账号与权限\n\n**处理步骤**\n1. 第一步\n2. 第二步\n\n> **注意**：现场操作安全提示。\n',
  },
}

export const FORMAT_HELP: [string, string][] = [
  ['加粗', '**文字**'], ['斜体', '*文字*'], ['高亮', '==文字=='], ['删除线', '~~文字~~'],
  ['行内代码', '`代码`'], ['代码块', '```语言 ... ```'], ['标题', '## 标题'],
  ['无序列表', '- 项目'], ['有序列表', '1. 项目'], ['任务清单', '- [ ] 待办'],
  ['引用', '> 引用'], ['链接', '[文字](网址)'], ['图片', '![说明](路径)'],
  ['表格', '| 列1 | 列2 |'], ['分割线', '---'], ['提示框', '> **注意**：内容'],
]
