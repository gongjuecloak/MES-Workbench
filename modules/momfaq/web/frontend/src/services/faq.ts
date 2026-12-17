// FAQ 阅读侧的结构化工具。
//
// 数据模型只有「问题（Q）+ 回答（A）」两段正文：正文仍然是一份 Markdown，
// 但填写时约定用二级标题分节（问题描述 / 原因分析 / 解决方案 / 操作步骤 / 注意事项）。
// 详情页据此把长答案拆成带编号的段落，既能扫读，也不破坏 Markdown 作为唯一正文。
import type { Item } from '@/stores/workbench'
import { api } from '@/services/api/client'

export type SectionKind = 'desc' | 'cause' | 'solution' | 'steps' | 'note' | 'other'

export interface AnswerSection {
  key: string
  title: string
  kind: SectionKind
  markdown: string
}

export interface ParsedAnswer {
  intro: string
  sections: AnswerSection[]
}

const KIND_RULES: { kind: SectionKind; test: RegExp }[] = [
  { kind: 'desc', test: /(问题|现象|背景|场景).*(描述|说明|表现)?/ },
  { kind: 'cause', test: /(原因|为什么|分析|根因)/ },
  { kind: 'solution', test: /(解决|处理|方案|办法|对策)/ },
  { kind: 'steps', test: /(步骤|操作|流程|怎么做)/ },
  { kind: 'note', test: /(注意|提醒|风险|前置|限制)/ },
]

export function sectionKind(title: string): SectionKind {
  const t = (title || '').trim()
  for (const r of KIND_RULES) if (r.test.test(t)) return r.kind
  return 'other'
}

/** 按二级标题拆回答；没有二级标题时整段作为「解答」。 */
export function parseAnswer(md: string): ParsedAnswer {
  const text = (md || '').replace(/\r\n/g, '\n')
  if (!text.trim()) return { intro: '', sections: [] }
  const lines = text.split('\n')
  const intro: string[] = []
  const sections: AnswerSection[] = []
  let cur: { title: string; buf: string[] } | null = null

  const flush = () => {
    if (!cur) return
    const body = cur.buf.join('\n').trim()
    if (body || cur.title) {
      sections.push({
        key: `s${sections.length + 1}`,
        title: cur.title,
        kind: sectionKind(cur.title),
        markdown: body,
      })
    }
    cur = null
  }

  for (const line of lines) {
    const m = /^##\s+(.+?)\s*#*\s*$/.exec(line)
    if (m) {
      flush()
      cur = { title: m[1].trim(), buf: [] }
      continue
    }
    if (cur) cur.buf.push(line)
    else intro.push(line)
  }
  flush()

  const introText = intro.join('\n').trim()
  // 完全没分节：整篇作为一节「解答」，详情页会加上编号标题，避免一大块裸文本。
  if (!sections.length && introText) {
    return {
      intro: '',
      sections: [{ key: 's1', title: '', kind: 'solution', markdown: introText }],
    }
  }
  // 只有一个「其它」小节且没有引导段：同样按整篇解答呈现。
  if (!introText && sections.length === 1 && sections[0].kind === 'other') {
    return { intro: '', sections: [{ ...sections[0], title: '' }] }
  }
  return { intro: introText, sections }
}

export const KIND_LABEL: Record<SectionKind, string> = {
  desc: '问题描述',
  cause: '原因分析',
  solution: '解决方案',
  steps: '操作步骤',
  note: '注意事项',
  other: '',
}

const STATUS_META: Record<string, { label: string; cls: string; note: string }> = {
  synced: { label: '已解决', cls: 'tag tag-success', note: '答案已确认可用' },
  published: { label: '已解决', cls: 'tag tag-success', note: '答案已确认可用' },
  review: { label: '待审核', cls: 'tag tag-warning', note: '已提交，等待确认' },
  draft: { label: '完善中', cls: 'tag', note: '内容还在补充' },
  archived: { label: '已归档', cls: 'tag', note: '已不再适用' },
}

export function statusMeta(status?: string) {
  return STATUS_META[status || 'draft'] || { label: status || '完善中', cls: 'tag', note: '' }
}

/** 答案首段纯文本，用于列表扫读。 */
export function excerpt(item: Item, lang: string, max = 96): string {
  const a = item.translations?.[lang]?.a || ''
  if (!a) return ''
  const plain = a
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/!\[[^\]]*\]\([^)]*\)/g, ' ')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/^#{1,6}\s+/gm, '')
    .replace(/[*_`>~-]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
  return plain.length > max ? plain.slice(0, max) + '…' : plain
}

export function fmtDay(s?: string): string {
  if (!s) return '—'
  const t = new Date((s || '').replace(' ', 'T'))
  if (isNaN(t.getTime())) return s || '—'
  const diff = Date.now() - t.getTime()
  const day = 86400000
  if (diff < 0) return '刚刚'
  if (diff < 3600000) return `${Math.max(1, Math.round(diff / 60000))} 分钟前`
  if (diff < day) return `${Math.round(diff / 3600000)} 小时前`
  if (diff < day * 7) return `${Math.round(diff / day)} 天前`
  return `${t.getMonth() + 1} 月 ${t.getDate()} 日`
}

export function isFresh(s?: string, days = 7): boolean {
  if (!s) return false
  const t = new Date((s || '').replace(' ', 'T')).getTime()
  return !isNaN(t) && Date.now() - t < days * 86400000
}

/** 列表页与首页共用：把分类 / 标签统计出来。 */
export function categoryCounts(items: Item[], lang: string, master: string) {
  const map = new Map<string, number>()
  for (const it of items) {
    if (!(it.translations?.[lang]?.q || it.translations?.[master]?.q || '').trim()) continue
    map.set(it.category || '未分类', (map.get(it.category || '未分类') || 0) + 1)
  }
  return map
}

export function topTags(items: Item[], limit = 14): { tag: string; count: number }[] {
  const map = new Map<string, number>()
  for (const it of items) for (const t of it.tags || []) map.set(t, (map.get(t) || 0) + 1)
  return [...map.entries()]
    .map(([tag, count]) => ({ tag, count }))
    .sort((a, b) => b.count - a.count)
    .slice(0, limit)
}

/**
 * 上报一次站内搜索（含零结果）到知识缺口统计。
 * 只记关键词与是否有命中；失败静默，埋点不能影响搜索体验。
 */
export function trackSearch(kw: string, ok: boolean) {
  const term = (kw || '').trim()
  if (!term) return
  void api.post('/api/share/track', { kind: 'search', kw: term, ok }, true).catch(() => { /* 埋点失败不影响用户 */ })
}

/**
 * 清洗后端 FTS5 的 snippet：先整体转义，再把高亮标记 <mark> 还原。
 * snippet 由用户正文拼成，直接 v-html 会注入脚本，必须只放行 mark 这一个标签。
 */
export function safeSnippet(s: string): string {
  const esc = (x: string) => x.replace(/[&<>"']/g, c => (
    ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' } as Record<string, string>)[c]
  ))
  return esc(s || '')
    .replace(/&lt;mark&gt;/g, '<mark>')
    .replace(/&lt;\/mark&gt;/g, '</mark>')
}
