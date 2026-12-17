<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import {
  ShieldCheck, Search, AlertTriangle, CheckCircle2, RefreshCw, Filter,
  FileWarning, Link2Off, Copy, CalendarClock, FolderX, ImageOff, Languages, Pencil, Database, Wrench,
} from 'lucide-vue-next'
import { useWorkbenchStore, type Item } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import { api } from '@/services/api/client'
import { toast } from '@/components/ui/toast'

const router = useRouter()
const wb = useWorkbenchStore()
const auth = useAuthStore()
const q = ref('')
const kindFilter = ref('')
const serverIssues = ref<{ kind: string; itemId?: string; lang?: string; detail: string }[]>([])
const loadingIssues = ref(false)

interface Issue { kind: string; kindKey: string; item?: Item; detail: string; to?: string; tone: string }
const KIND_ICONS: Record<string, { icon: unknown; tone: string }> = {
  '空标题': { icon: FileWarning, tone: 'danger' },
  '空回答': { icon: FileWarning, tone: 'warning' },
  '标题重复': { icon: Copy, tone: 'warning' },
  '图片断链': { icon: ImageOff, tone: 'danger' },
  '附件断链': { icon: Link2Off, tone: 'danger' },
  '缺主语言': { icon: Languages, tone: 'danger' },
  '复核超期': { icon: CalendarClock, tone: 'warning' },
  '未分类': { icon: FolderX, tone: 'warning' },
  '结构': { icon: FileWarning, tone: 'danger' },
  '重复ID': { icon: Copy, tone: 'danger' },
  '孤儿图片': { icon: ImageOff, tone: 'warning' },
  '存储一致性': { icon: Database, tone: 'warning' },
}

const issues = computed<Issue[]>(() => {
  const out: Issue[] = []
  const master = wb.master
  // 客户端规则
  const titleMap = new Map<string, string[]>()
  for (const it of wb.items) {
    const tr = wb.trOf(it, master)
    if (!(tr.q || '').trim()) out.push({ kind: '空标题', kindKey: '空标题', item: it, detail: it.id, to: it.id, tone: 'danger' })
    else {
      const key = tr.q.trim()
      titleMap.set(key, [...(titleMap.get(key) || []), it.id])
    }
    if (!(tr.a || '').trim()) out.push({ kind: '空回答', kindKey: '空回答', item: it, detail: tr.q || it.id, to: it.id, tone: 'warning' })
    if (!(it.category || '').trim() || it.category === '未分类') out.push({ kind: '未分类', kindKey: '未分类', item: it, detail: tr.q || it.id, to: it.id, tone: 'warning' })
    const od = wb.overdueDays(it)
    if (od) out.push({ kind: '复核超期', kindKey: '复核超期', item: it, detail: `${tr.q || it.id} · 超期 ${od} 天`, to: it.id, tone: 'warning' })
  }
  for (const [title, ids] of titleMap) {
    if (ids.length > 1) for (const id of ids) out.push({ kind: '标题重复', kindKey: '标题重复', item: wb.items.find(i => i.id === id), detail: `${title}（${ids.length} 条重复）`, to: id, tone: 'warning' })
  }
  // 服务端规则
  for (const s of serverIssues.value) {
    const meta = KIND_ICONS[s.kind] || { tone: 'warning' }
    out.push({
      kind: s.kind, kindKey: s.kind,
      item: s.itemId ? wb.items.find(i => i.id === s.itemId) : undefined,
      detail: s.detail || s.kind, to: s.itemId, tone: meta.tone,
    })
  }
  return out
})

const filtered = computed(() => issues.value.filter(i =>
  (!kindFilter.value || i.kindKey === kindFilter.value) &&
  (!q.value || i.detail.toLowerCase().includes(q.value.toLowerCase()))))

const kindCounts = computed(() => {
  const m = new Map<string, number>()
  for (const i of issues.value) m.set(i.kindKey, (m.get(i.kindKey) || 0) + 1)
  return [...m.entries()].sort((a, b) => b[1] - a[1])
})

async function refresh() {
  loadingIssues.value = true
  try {
    const r = await api.get<{ issues: { kind: string; itemId?: string; lang?: string; detail: string }[] }>('/api/validate', true)
    serverIssues.value = r.issues || []
  } catch { toast('服务端质检加载失败', 'warning') }
  loadingIssues.value = false
}
onMounted(refresh)

const repairing = ref(false)
const storageIssues = computed(() => issues.value.filter(i => i.kind === '存储一致性').length)
async function repairStorage() {
  if (!confirm('以磁盘 Markdown 正文为准，把未被登记的改动 / 孤立文件同步进数据库？\n不会删除任何历史版本。')) return
  repairing.value = true
  try {
    await api.post('/api/storage/repair', { mode: 'sync' })
    await wb.load()
    await refresh()
    toast('存储一致性已修复', 'success')
  } catch (e) {
    toast((e as Error).message, 'error')
  } finally {
    repairing.value = false
  }
}

function jumpTo(i: Issue) {
  if (!i.to) return
  wb.visit(i.to)
  router.push({ path: '/content/editor', query: { id: i.to } })
}
function iconOf(kind: string) { return (KIND_ICONS[kind] || { icon: AlertTriangle }).icon }
</script>

<template>
  <div class="quality-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><ShieldCheck :size="22" /> 内容质检</h1>
        <p class="page-sub">自动检查标题、回答、图片、附件、多语言与复核状态。数据来自真实内容。</p>
      </div>
      <div class="head-actions">
        <div class="search-box"><Search :size="15" /><input v-model="q" placeholder="筛选问题…" /></div>
        <button v-if="auth.isAdmin && storageIssues" class="btn" :disabled="repairing" @click="repairStorage">
          <Wrench :size="15" /> {{ repairing ? '修复中…' : `修复存储一致性（${storageIssues}）` }}
        </button>
        <button class="btn" :disabled="loadingIssues" @click="refresh"><RefreshCw :size="15" :class="{ spin: loadingIssues }" /> 重新检查</button>
      </div>
    </div>

    <div class="quality-summary card">
      <div class="qs-main">
        <div class="qs-num">{{ issues.length }}</div>
        <div class="qs-label">发现 {{ issues.length }} 个待处理问题</div>
      </div>
      <div class="qs-kinds">
        <button v-for="[kind, count] in kindCounts" :key="kind" class="qs-kind" :class="{ on: kindFilter === kind }" @click="kindFilter = kindFilter === kind ? '' : kind">
          <span class="qs-kind-name">{{ kind }}</span><span class="qs-kind-count">{{ count }}</span>
        </button>
        <button v-if="kindFilter" class="qs-clear" @click="kindFilter = ''">清除筛选</button>
      </div>
    </div>

    <div class="card issue-list">
      <div v-for="(i, idx) in filtered" :key="idx" class="issue-row" @click="jumpTo(i)">
        <div class="issue-icon" :class="`tone-${i.tone}`"><component :is="iconOf(i.kind)" :size="17" /></div>
        <div class="issue-body">
          <div class="issue-kind">{{ i.kind }}</div>
          <div class="issue-detail">{{ i.detail }}</div>
        </div>
        <button v-if="i.to" class="btn btn-sm"><Pencil :size="13" /> 去处理</button>
      </div>
      <div v-if="!filtered.length" class="empty">
        <CheckCircle2 :size="36" :stroke-width="1.4" />
        <div class="empty-title">没有发现问题</div>
        <div class="empty-desc">{{ kindFilter || q ? '试试调整筛选条件' : '内容状态良好，继续保持' }}</div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.quality-page { padding: 26px 32px; max-width: 1100px; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 18px; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; }
.page-title svg { color: var(--accent); }
.page-sub { color: var(--text-secondary); margin-top: 5px; }
.head-actions { display: flex; gap: 8px; }
.search-box { display: flex; align-items: center; gap: 7px; height: var(--control-h); padding: 0 10px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); color: var(--text-tertiary); }
.search-box input { border: none; outline: none; background: transparent; width: 160px; }
.spin { animation: spin .8s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.quality-summary { display: flex; align-items: center; gap: 24px; padding: 18px 20px; margin-bottom: 16px; }
.qs-main { flex: none; text-align: center; padding-right: 24px; border-right: 1px solid var(--border); }
.qs-num { font-size: 34px; font-weight: 600; color: var(--warning); line-height: 1; }
.qs-label { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 5px; }
.qs-kinds { display: flex; gap: 7px; flex-wrap: wrap; }
.qs-kind { display: inline-flex; align-items: center; gap: 7px; height: 30px; padding: 0 11px; border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--surface); font-size: var(--fs-sm); cursor: pointer; }
.qs-kind:hover, .qs-kind.on { border-color: var(--accent-border); background: var(--accent-soft); color: var(--accent); }
.qs-kind-count { padding: 0 6px; border-radius: 9px; background: var(--surface-hover); font-size: var(--fs-xs); }
.qs-clear { border: none; background: transparent; color: var(--accent); font-size: var(--fs-sm); cursor: pointer; }
.issue-list { overflow: hidden; }
.issue-row { display: flex; align-items: center; gap: 13px; padding: 12px 16px; border-bottom: 1px solid var(--border); cursor: pointer; }
.issue-row:hover { background: var(--surface-sub); }
.issue-row:last-child { border-bottom: none; }
.issue-icon { width: 34px; height: 34px; border-radius: var(--radius-sm); display: flex; align-items: center; justify-content: center; flex: none; }
.tone-danger { background: var(--danger-soft); color: var(--danger); }
.tone-warning { background: var(--warning-soft); color: var(--warning); }
.issue-body { flex: 1; min-width: 0; }
.issue-kind { font-size: var(--fs-base); font-weight: 600; }
.issue-detail { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 2px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
@media (max-width: 760px) { .quality-page { padding: 18px 14px; } .page-head { flex-direction: column; } .quality-summary { flex-direction: column; align-items: stretch; } .qs-main { border-right: none; border-bottom: 1px solid var(--border); padding: 0 0 14px; } }
</style>
