<script setup lang="ts">
import { computed, ref, watch, nextTick, onMounted, onUnmounted } from 'vue'
import { useRouter } from 'vue-router'
import { Search, CornerDownLeft, Command, FilePlus2, ShieldCheck, Languages, FolderOpen, Download, Upload, Lightbulb, Settings2 } from 'lucide-vue-next'
import { useUiStore } from '@/stores/ui'
import { useAuthStore } from '@/stores/auth'
import { useWorkbenchStore } from '@/stores/workbench'
import { api } from '@/services/api/client'
import { navGroups } from '@/app/router/nav'
import { toast } from '@/components/ui/toast'
import { trackSearch, safeSnippet } from '@/services/faq'

const router = useRouter()
const ui = useUiStore()
const auth = useAuthStore()
const wb = useWorkbenchStore()

const q = ref('')
const mode = ref<'all' | 'items' | 'cmd'>('all')
const activeIdx = ref(0)
const inputEl = ref<HTMLInputElement | null>(null)
const serverHits = ref<{ itemId: string; title: string; snippet: string; lang: string }[]>([])
let searchTimer: ReturnType<typeof setTimeout> | null = null

interface Cmd { id: string; label: string; hint: string; icon: unknown; run: () => void; section: string }
const commands = computed<Cmd[]>(() => {
  const navCmds: Cmd[] = navGroups.flatMap(g => g.items
    .filter(it => !it.admin || auth.isAdmin)
    .map(it => ({
      id: 'nav:' + it.to, label: it.label, hint: it.hint || '切换页面', icon: FolderOpen,
      run: () => router.push(it.to), section: '页面导航',
    })))
  const actions: Cmd[] = [
    { id: 'new', label: '新建问答', hint: '记录一个新问题', icon: FilePlus2, section: '快捷操作',
      run: () => { if (!auth.canEdit) return toast('只读权限', 'warning'); router.push('/faq/new') } },
    { id: 'quality', label: '内容质检', hint: '检查空标题、断链、重复等', icon: ShieldCheck, section: '快捷操作', run: () => router.push('/content/quality') },
    { id: 'lang', label: '多语言管理', hint: '并排编辑与翻译对照', icon: Languages, section: '快捷操作', run: () => router.push('/content/languages') },
    { id: 'gaps', label: '知识缺口', hint: '从搜索词找选题', icon: Lightbulb, section: '快捷操作', run: () => router.push('/analytics/gaps') },
    { id: 'export', label: '导出内容', hint: 'Markdown / ZIP / DOCX', icon: Download, section: '快捷操作', run: () => router.push('/system/config') },
    { id: 'import', label: '导入内容', hint: '从文档 / 表格 / Markdown', icon: Upload, section: '快捷操作', run: () => router.push('/system/config') },
    { id: 'config', label: '系统配置', hint: '账号、备份、关于', icon: Settings2, section: '快捷操作', run: () => { if (auth.isAdmin) router.push('/system/config'); else toast('仅管理员可访问', 'warning') } },
  ]
  return [...actions, ...navCmds]
})

const localItemHits = computed(() => {
  const kw = q.value.trim().toLowerCase()
  if (!kw || mode.value === 'cmd') return []
  return wb.items.filter(it => wb.titleOf(it).toLowerCase().includes(kw) || wb.trOf(it).a.toLowerCase().includes(kw)).slice(0, 8)
})

const filteredCmds = computed(() => {
  const kw = q.value.trim().toLowerCase()
  const list = mode.value === 'items' ? [] : commands.value
  return (kw ? list.filter(c => (c.label + c.hint).toLowerCase().includes(kw)) : list).slice(0, 12)
})

const rows = computed(() => {
  const out: { key: string; label: string; sub: string; subHtml?: string; badge?: string; section: string; icon: unknown; run: () => void }[] = []
  for (const it of localItemHits.value) out.push({
    key: 'item:' + it.id, label: wb.titleOf(it), sub: it.category, section: '知识条目', icon: Search,
    run: () => { wb.visit(it.id); router.push(`/faq/${it.id}`) },
  })
  for (const s of serverHits.value) {
    if (out.some(r => r.key === 'item:' + s.itemId)) continue
    const crossLang = s.lang && s.lang !== wb.master
    out.push({ key: 'srv:' + s.itemId, label: s.title || '（未命名）', sub: '', subHtml: safeSnippet(s.snippet),
      badge: crossLang ? wb.langName(s.lang) : undefined, section: '全文检索', icon: Search,
      run: () => {
        wb.visit(s.itemId)
        router.push({ path: `/faq/${s.itemId}`, query: crossLang ? { lang: s.lang } : {} })
      } })
  }
  for (const c of filteredCmds.value) out.push({ key: c.id, label: c.label, sub: c.hint, section: c.section, icon: c.icon, run: c.run })
  return out
})

watch(q, val => {
  if (searchTimer) clearTimeout(searchTimer)
  serverHits.value = []
  const kw = val.trim()
  if (kw.length < 2 || mode.value === 'cmd') return
  searchTimer = setTimeout(async () => {
    try {
      const r = await api.get<{ hits: { itemId: string; title: string; snippet: string; lang: string }[] }>(`/api/search?q=${encodeURIComponent(kw)}`, true)
      serverHits.value = r.hits || []
      const hasLocal = localItemHits.value.length > 0
      trackSearch(kw, serverHits.value.length > 0 || hasLocal)
    } catch { /* ignore */ }
  }, 260)
})

watch(() => ui.cmdkOpen, async open => {
  if (open) {
    q.value = ''; mode.value = 'all'; activeIdx.value = 0
    await nextTick(); inputEl.value?.focus()
  }
})

function move(delta: number) {
  activeIdx.value = (activeIdx.value + delta + rows.value.length) % Math.max(rows.value.length, 1)
}
function enter() { const r = rows.value[activeIdx.value]; if (r) { r.run(); ui.closeCmdk() } }
function onKey(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); ui.toggleCmdk(); return }
  if (!ui.cmdkOpen) return
  if (e.key === 'Escape') { ui.closeCmdk() }
  else if (e.key === 'ArrowDown') { e.preventDefault(); move(1) }
  else if (e.key === 'ArrowUp') { e.preventDefault(); move(-1) }
  else if (e.key === 'Enter') { e.preventDefault(); enter() }
}
onMounted(() => window.addEventListener('keydown', onKey))
onUnmounted(() => window.removeEventListener('keydown', onKey))
</script>

<template>
  <Teleport to="body">
    <div v-if="ui.cmdkOpen" class="cmdk-overlay" @mousedown.self="ui.closeCmdk()">
      <div class="cmdk">
        <div class="cmdk-input-row">
          <Search :size="18" />
          <input ref="inputEl" v-model="q" placeholder="搜索知识、执行命令…" />
          <kbd>ESC</kbd>
        </div>
        <div class="cmdk-tabs">
          <button :class="{ on: mode === 'all' }" @click="mode = 'all'; activeIdx = 0">全部</button>
          <button :class="{ on: mode === 'items' }" @click="mode = 'items'; activeIdx = 0">知识条目</button>
          <button :class="{ on: mode === 'cmd' }" @click="mode = 'cmd'; activeIdx = 0">快捷命令</button>
        </div>
        <div class="cmdk-list">
          <template v-for="(r, idx) in rows" :key="r.key">
            <div v-if="idx === 0 || rows[idx-1].section !== r.section" class="cmdk-section">{{ r.section }}</div>
            <button class="cmdk-row" :class="{ active: idx === activeIdx }" @mouseenter="activeIdx = idx" @click="r.run(); ui.closeCmdk()">
              <component :is="r.icon" :size="16" />
              <span class="cmdk-label">{{ r.label }}</span>
              <span v-if="r.badge" class="cmdk-badge">{{ r.badge }}</span>
              <span v-if="r.subHtml" class="cmdk-sub cmdk-snippet" v-html="r.subHtml"></span>
              <span v-else class="cmdk-sub">{{ r.sub }}</span>
              <CornerDownLeft v-if="idx === activeIdx" :size="14" />
            </button>
          </template>
          <div v-if="!rows.length" class="cmdk-empty">没有匹配结果</div>
        </div>
        <div class="cmdk-foot"><span><kbd>↑</kbd><kbd>↓</kbd> 选择</span><span><kbd>↵</kbd> 打开</span><span class="spacer"></span><span><Command :size="12" /> K 唤起</span></div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.cmdk-overlay { position: fixed; inset: 0; z-index: 300; background: rgba(32,36,44,.42); display: flex; align-items: flex-start; justify-content: center; padding-top: 12vh; }
.cmdk { width: min(620px, 94vw); background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius-lg); box-shadow: var(--shadow-pop); overflow: hidden; }
.cmdk-input-row { display: flex; align-items: center; gap: 10px; padding: 0 16px; height: 54px; border-bottom: 1px solid var(--border); color: var(--text-tertiary); }
.cmdk-input-row input { flex: 1; border: none; outline: none; background: transparent; font-size: 15px; color: var(--text); }
.cmdk-input-row kbd { padding: 2px 6px; border: 1px solid var(--border-strong); border-radius: 4px; font-size: 10px; font-family: var(--font-mono); }
.cmdk-tabs { display: flex; gap: 4px; padding: 8px 12px 4px; }
.cmdk-tabs button { padding: 4px 12px; border: none; border-radius: var(--radius-sm); background: transparent; color: var(--text-secondary); font-size: var(--fs-sm); cursor: pointer; }
.cmdk-tabs button.on { background: var(--accent-soft); color: var(--accent); font-weight: 600; }
.cmdk-list { max-height: 380px; overflow-y: auto; padding: 4px 8px 8px; }
.cmdk-section { padding: 8px 10px 4px; font-size: var(--fs-xs); font-weight: 600; color: var(--text-tertiary); text-transform: uppercase; letter-spacing: .05em; }
.cmdk-row { display: flex; align-items: center; gap: 10px; width: 100%; height: 38px; padding: 0 10px; border: none; border-radius: var(--radius-sm); background: transparent; color: var(--text); cursor: pointer; text-align: left; font-size: var(--fs-base); }
.cmdk-row svg { color: var(--text-tertiary); flex: none; }
.cmdk-row.active { background: var(--accent-soft); color: var(--accent); }
.cmdk-row.active svg { color: var(--accent); }
.cmdk-label { font-weight: 500; }
.cmdk-badge { flex: none; font-size: 10px; padding: 1px 5px; border: 1px solid var(--border); border-radius: 4px; color: var(--text-tertiary); }
.cmdk-row.active .cmdk-badge { border-color: var(--accent); color: var(--accent); }
.cmdk-sub { color: var(--text-tertiary); font-size: var(--fs-xs); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cmdk-row.active .cmdk-sub { color: var(--accent); }
.cmdk-snippet :deep(mark) { background: var(--warning-soft); color: var(--text); padding: 0 2px; border-radius: 2px; }
.cmdk-empty { padding: 36px; text-align: center; color: var(--text-tertiary); }
.cmdk-foot { display: flex; align-items: center; gap: 14px; padding: 9px 14px; border-top: 1px solid var(--border); background: var(--surface-sub); font-size: var(--fs-xs); color: var(--text-tertiary); }
.cmdk-foot span { display: inline-flex; align-items: center; gap: 4px; }
.cmdk-foot kbd { padding: 1px 5px; border: 1px solid var(--border-strong); border-radius: 4px; font-family: var(--font-mono); }
</style>
