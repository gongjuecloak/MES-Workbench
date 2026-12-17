<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Clock3, Star, ListTodo, Search, CheckCircle2, AlertTriangle, Languages, ArrowRight } from 'lucide-vue-next'
import { useWorkbenchStore, type Item } from '@/stores/workbench'
import StatusTag from '@/components/ui/StatusTag.vue'
import { toast } from '@/components/ui/toast'

const route = useRoute()
const router = useRouter()
const wb = useWorkbenchStore()
const q = ref('')
const kind = computed(() => route.path.includes('recent') ? 'recent' : route.path.includes('favorites') ? 'favorites' : 'todo')

const meta = computed(() => ({
  recent: { title: '最近访问', icon: Clock3, sub: '你最近查看过的知识，便于快速回到上次工作。' },
  favorites: { title: '我的收藏', icon: Star, sub: '星标收藏的知识，随时快速访问。' },
  todo: { title: '我的待办', icon: ListTodo, sub: '需要你关注的内容：草稿、待审核、待复核、待翻译。' },
}[kind.value]))

interface TodoRow { item: Item; reasons: { label: string; tone: string }[] }
const todoRows = computed<TodoRow[]>(() => {
  const rows: TodoRow[] = []
  for (const it of wb.items) {
    const reasons: { label: string; tone: string }[] = []
    const st = wb.trOf(it, wb.master).status
    if (st === 'draft') reasons.push({ label: '草稿', tone: 'tag' })
    if (st === 'review') reasons.push({ label: '待审核', tone: 'tag tag-warning' })
    const overdue = wb.overdueDays(it)
    if (overdue) reasons.push({ label: `复核超期 ${overdue} 天`, tone: 'tag tag-danger' })
    const missing = wb.languages.filter(l => l.code !== wb.master && !(wb.trOf(it, l.code).q || '').trim())
    if (missing.length) reasons.push({ label: `待翻译 ${missing.length} 语种`, tone: 'tag tag-primary' })
    if (reasons.length) rows.push({ item: it, reasons })
  }
  return rows
})

const rows = computed(() => {
  let list: Item[]
  if (kind.value === 'recent') list = wb.recentIds.map(id => wb.items.find(i => i.id === id)).filter(Boolean) as Item[]
  else if (kind.value === 'favorites') list = wb.favorites.map(id => wb.items.find(i => i.id === id)).filter(Boolean) as Item[]
  else list = todoRows.value.map(r => r.item)
  if (q.value) list = list.filter(it => wb.titleOf(it).toLowerCase().includes(q.value.toLowerCase()))
  return list
})

function reasonOf(id: string) { return todoRows.value.find(r => r.item.id === id)?.reasons || [] }
function open(it: Item) { wb.visit(it.id); router.push(`/faq/${it.id}`) }
</script>

<template>
  <div class="shortcut-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><component :is="meta.icon" :size="22" /> {{ meta.title }}</h1>
        <p class="page-sub">{{ meta.sub }}</p>
      </div>
      <div class="search-box"><Search :size="15" /><input v-model="q" placeholder="筛选…" /></div>
    </div>

    <div class="card list-wrap">
      <div v-for="it in rows" :key="it.id" class="shortcut-row" @click="open(it)">
        <div class="row-main">
          <div class="row-title">{{ wb.titleOf(it) }}</div>
          <div class="row-meta"><span class="cat-chip">{{ it.category }}</span><StatusTag :status="wb.trOf(it).status" /><span v-if="it.updatedAt" class="muted">{{ it.updatedAt }}</span></div>
          <div v-if="kind === 'todo'" class="row-reasons">
            <span v-for="(r, i) in reasonOf(it.id)" :key="i" :class="r.tone">{{ r.label }}</span>
          </div>
        </div>
        <ArrowRight :size="16" class="row-arrow" />
      </div>
      <div v-if="!rows.length" class="empty">
        <component :is="meta.icon" :size="34" :stroke-width="1.4" />
        <div class="empty-title">{{ q ? '没有匹配的知识' : '暂无内容' }}</div>
        <div class="empty-desc">{{ kind === 'favorites' ? '在知识列表点星标即可收藏' : kind === 'recent' ? '访问知识后会自动记录在这里' : '当前没有待办事项，一切都在正轨' }}</div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.shortcut-page { padding: 26px 32px; max-width: 1000px; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 18px; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; }
.page-title svg { color: var(--accent); }
.page-sub { color: var(--text-secondary); margin-top: 5px; }
.search-box { display: flex; align-items: center; gap: 7px; height: var(--control-h); padding: 0 10px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); color: var(--text-tertiary); }
.search-box input { border: none; outline: none; background: transparent; width: 160px; }
.list-wrap { overflow: hidden; }
.shortcut-row { display: flex; align-items: center; gap: 16px; padding: 13px 18px; border-bottom: 1px solid var(--border); cursor: pointer; }
.shortcut-row:hover { background: var(--surface-sub); }
.shortcut-row:last-child { border-bottom: none; }
.row-main { flex: 1; min-width: 0; }
.row-title { font-size: var(--fs-md); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.row-meta { display: flex; align-items: center; gap: 8px; margin-top: 5px; font-size: var(--fs-xs); color: var(--text-tertiary); }
.cat-chip { padding: 1px 6px; background: var(--surface-hover); border-radius: 4px; }
.muted { color: var(--text-tertiary); }
.row-reasons { display: flex; gap: 6px; margin-top: 6px; }
.row-arrow { color: var(--text-tertiary); flex: none; }
@media (max-width: 720px) { .shortcut-page, .shortcut-page { padding: 18px 14px; } .page-head { flex-direction: column; } }
</style>
