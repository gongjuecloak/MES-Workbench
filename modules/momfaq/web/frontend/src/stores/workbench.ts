import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { api } from '@/services/api/client'

export interface QImage { src: string; alt: string }
export interface Translation {
  q: string
  a: string
  qImages?: QImage[]
  status: string
  owner?: string
  due?: string
  note?: string
}
export interface Item {
  id: string
  category: string
  tags: string[]
  collapsed?: boolean
  updatedAt?: string
  reviewDays?: number
  translations: Record<string, Translation>
}
export interface TrashEntry {
  item: Item
  deletedAt: string
  deletedBy?: string
}
export interface WorkbenchState {
  schemaVersion: string
  masterLang: string
  languages: { code: string; name: string }[]
  titles: Record<string, string>
  subtitles?: Record<string, string>
  categories: string[]
  tagLibrary: string[]
  options?: { useDetails: boolean; includeToc: boolean; autoSave: boolean }
  items: Item[]
  trash?: TrashEntry[]
  savedAt: string
}

export interface SaveConflict {
  id: string
  mine?: Item
  server?: Item
  base?: Item
  [k: string]: unknown
}

const LS_FAV = 'mom-favorites-v1'
const LS_RECENT = 'mom-recent-v1'

function readLS<T>(key: string, fallback: T): T {
  try { const v = localStorage.getItem(key); return v ? JSON.parse(v) as T : fallback } catch { return fallback }
}
function writeLS(key: string, value: unknown) {
  try { localStorage.setItem(key, JSON.stringify(value)) } catch { /* ignore */ }
}
export function nowStamp() {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}
export function newItemId(seq = 0) {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  const rand = Math.random().toString(36).slice(2, 6)
  return `qa_${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}${p(d.getHours())}${p(d.getMinutes())}${p(d.getSeconds())}_${seq}_${rand}`
}

export const useWorkbenchStore = defineStore('workbench', () => {
  const data = ref<WorkbenchState | null>(null)
  const loading = ref(false)
  const saving = ref(false)
  const error = ref('')
  const rev = ref(0)
  const fps = ref<Record<string, string>>({})
  const conflicts = ref<SaveConflict[]>([])
  const lastSaved = ref('')

  const items = computed(() => data.value?.items || [])
  const languages = computed(() => data.value?.languages || [])
  const categories = computed(() => data.value?.categories || [])
  const master = computed(() => data.value?.masterLang || 'zh')
  const favorites = ref<string[]>(readLS<string[]>(LS_FAV, []))
  const recentIds = ref<string[]>(readLS<string[]>(LS_RECENT, []))

  async function load() {
    loading.value = true
    error.value = ''
    try {
      // 后端 GET /api/state 返回 { state, meta, fps, merged }
      const resp = await api.get<{ state: WorkbenchState; meta?: { rev?: number }; fps?: Record<string, string> }>('/api/state')
      data.value = resp.state
      fps.value = resp.fps || {}
      if (resp.meta?.rev !== undefined) rev.value = resp.meta.rev
      try { rev.value = (await api.get<{ rev: number }>('/api/rev', true)).rev } catch { /* 忽略 */ }
    } catch (e) {
      error.value = (e as Error).message
    } finally {
      loading.value = false
    }
  }

  function langName(code: string) {
    return languages.value.find(l => l.code === code)?.name || code
  }

  function trOf(it: Item, lang = master.value): Translation {
    return it.translations?.[lang] || { q: '', a: '', status: 'draft', qImages: [] }
  }
  function titleOf(it: Item, lang = master.value) { return trOf(it, lang).q || '（未填写问题）' }

  /**
   * 保存整包 state，带 rev 与 baseFps 做冲突检测。
   * opts.summary 会写进「最近更改」的编辑摘要；opts.minor 标记微小修改（默认折叠）。
   */
  async function save(opts: { summary?: string; minor?: boolean } = {}): Promise<'ok' | 'conflict' | 'error'> {
    if (!data.value) return 'error'
    saving.value = true
    error.value = ''
    try {
      const resp = await api.put<{
        state?: WorkbenchState; meta?: { rev?: number }; fps?: Record<string, string>
        merged?: string[]; conflicts?: SaveConflict[]; error?: string
      }>('/api/state', {
        state: data.value, rev: rev.value, baseFps: fps.value,
        summary: opts.summary || '', minor: !!opts.minor,
      })
      // 服务端规范化后回填（如 Normalize 补的字段）
      if (resp.state) {
        data.value = resp.state
        fps.value = resp.fps || {}
        if (resp.meta?.rev !== undefined) rev.value = resp.meta.rev
        lastSaved.value = nowStamp()
      }
      conflicts.value = []
      return 'ok'
    } catch (e) {
      const err = e as { status?: number; body?: string; message?: string }
      if (err.status === 409) {
        try {
          const parsed = JSON.parse(err.body || '{}') as {
            conflicts?: SaveConflict[]; state?: WorkbenchState; fps?: Record<string, string>; error?: string
          }
          if (parsed.conflicts?.length) {
            conflicts.value = parsed.conflicts
            return 'conflict'
          }
          error.value = parsed.error || '内容已被外部修改，请刷新'
          if (parsed.state) { data.value = parsed.state; fps.value = parsed.fps || {} }
        } catch {
          error.value = '内容已被外部修改，请刷新'
        }
        return 'conflict'
      }
      error.value = err.message || '保存失败'
      return 'error'
    } finally {
      saving.value = false
    }
  }

  /** 解决冲突后：用服务端 state 覆盖本地（调用方先把保留的版本写回 data）再存 */
  function clearConflicts() { conflicts.value = [] }

  function createItem(category?: string): Item {
    const lang = master.value
    const it: Item = {
      id: newItemId(items.value.length),
      category: category || categories.value[0] || '未分类',
      tags: [],
      updatedAt: nowStamp(),
      reviewDays: 0,
      translations: {},
    }
    for (const l of languages.value) {
      it.translations[l.code] = { q: '', a: '', qImages: [], status: l.code === lang ? 'draft' : 'draft' }
    }
    return it
  }

  function addItem(it: Item, atTop = true) {
    if (!data.value) return
    if (atTop) data.value.items.unshift(it)
    else data.value.items.push(it)
  }

  function removeItem(id: string) {
    if (!data.value) return
    const idx = data.value.items.findIndex(i => i.id === id)
    if (idx < 0) return
    const [it] = data.value.items.splice(idx, 1)
    if (!data.value.trash) data.value.trash = []
    data.value.trash.unshift({ item: it, deletedAt: nowStamp() })
    // 回收站最多保留 100 条，7 天前的清掉
    const cutoff = Date.now() - 7 * 86400000
    data.value.trash = data.value.trash.filter(t => {
      const ts = new Date(t.deletedAt.replace(' ', 'T')).getTime()
      return isNaN(ts) || ts > cutoff
    }).slice(0, 100)
  }

  function restoreItem(id: string) {
    if (!data.value?.trash) return
    const idx = data.value.trash.findIndex(t => t.item.id === id)
    if (idx < 0) return
    const [t] = data.value.trash.splice(idx, 1)
    data.value.items.unshift(t.item)
  }

  function purgeItem(id: string) {
    if (!data.value?.trash) return
    data.value.trash = data.value.trash.filter(t => t.item.id !== id)
  }

  function touch(it: Item) { it.updatedAt = nowStamp() }

  function toggleFav(id: string) {
    const i = favorites.value.indexOf(id)
    if (i >= 0) favorites.value.splice(i, 1)
    else favorites.value.unshift(id)
    writeLS(LS_FAV, favorites.value)
  }
  function isFav(id: string) { return favorites.value.includes(id) }

  function visit(id: string) {
    const i = recentIds.value.indexOf(id)
    if (i >= 0) recentIds.value.splice(i, 1)
    recentIds.value.unshift(id)
    recentIds.value = recentIds.value.slice(0, 50)
    writeLS(LS_RECENT, recentIds.value)
  }

  function overdueDays(it: Item) {
    if (!it.reviewDays || !it.updatedAt) return 0
    const ts = new Date(it.updatedAt.replace(' ', 'T')).getTime()
    if (isNaN(ts)) return 0
    const days = Math.floor((Date.now() - ts) / 86400000)
    return days > it.reviewDays ? days - it.reviewDays : 0
  }

  return {
    data, loading, saving, error, rev, fps, conflicts, lastSaved,
    items, languages, categories, master, favorites, recentIds,
    load, save, clearConflicts, langName, trOf, titleOf,
    createItem, addItem, removeItem, restoreItem, purgeItem, touch,
    toggleFav, isFav, visit, overdueDays,
  }
})
