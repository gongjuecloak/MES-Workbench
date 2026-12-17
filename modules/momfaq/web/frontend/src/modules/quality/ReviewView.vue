<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  ClipboardCheck, CalendarClock, Search, Check, Clock3, AlertTriangle,
  CheckCircle2, FileEdit, ArrowRight, CheckSquare, Square, X,
} from 'lucide-vue-next'
import { useWorkbenchStore, type Item } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import StatusTag from '@/components/ui/StatusTag.vue'
import { toast } from '@/components/ui/toast'

const route = useRoute()
const router = useRouter()
const wb = useWorkbenchStore()
const auth = useAuthStore()
const isRecycle = computed(() => route.path.includes('recycle'))

const q = ref('')
const tab = ref<'all' | 'draft' | 'review' | 'synced'>('all')
const checked = ref<Set<string>>(new Set())

const rows = computed(() => wb.items.filter(it => {
  const st = wb.trOf(it, wb.master).status || 'draft'
  if (isRecycle.value) {
    if (!wb.overdueDays(it)) return false
  } else if (tab.value !== 'all' && st !== tab.value) return false
  if (q.value && !wb.titleOf(it).toLowerCase().includes(q.value.toLowerCase())) return false
  return true
}))

const counts = computed(() => ({
  draft: wb.items.filter(i => (wb.trOf(i).status || 'draft') === 'draft').length,
  review: wb.items.filter(i => wb.trOf(i).status === 'review').length,
  synced: wb.items.filter(i => wb.trOf(i).status === 'synced').length,
  overdue: wb.items.filter(i => wb.overdueDays(i)).length,
}))

const meta = computed(() => isRecycle.value
  ? { title: '复核计划', icon: CalendarClock, sub: '按复核周期检查超期内容，定期复核保证信息准确。' }
  : { title: '内容审核', icon: ClipboardCheck, sub: '按内容生命周期状态管理：草稿 → 待审核 → 已发布。' })

function toggleCheck(id: string) {
  const s = new Set(checked.value)
  if (s.has(id)) s.delete(id); else s.add(id)
  checked.value = s
}
function toggleAll() {
  const s = new Set(checked.value)
  if (rows.value.every(i => s.has(i.id))) rows.value.forEach(i => s.delete(i.id))
  else rows.value.forEach(i => s.add(i.id))
  checked.value = s
}
async function setStatus(status: string) {
  if (!auth.canEdit) return toast('只读权限', 'warning')
  let n = 0
  wb.items.forEach(it => { if (checked.value.has(it.id)) { it.translations[wb.master].status = status; wb.touch(it); n++ } })
  checked.value = new Set()
  const r = await wb.save()
  toast(r === 'ok' ? `已将 ${n} 条设为「${status === 'synced' ? '已发布' : status === 'review' ? '待审核' : '草稿'}」` : '保存失败', r === 'ok' ? 'success' : 'error')
}
async function markReviewed(it: Item) {
  if (!auth.canEdit) return
  it.updatedAt = new Date().toISOString().slice(0, 19).replace('T', ' ')
  const r = await wb.save()
  toast(r === 'ok' ? '已标记为复核完成' : '保存失败', r === 'ok' ? 'success' : 'error')
}
async function markAllReviewed() {
  if (!auth.canEdit) return
  const stamp = new Date().toISOString().slice(0, 19).replace('T', ' ')
  const ids = new Set(rows.value.map(i => i.id))
  wb.items.forEach(it => { if (ids.has(it.id)) it.updatedAt = stamp })
  const n = ids.size
  checked.value = new Set()
  const r = await wb.save()
  toast(r === 'ok' ? `已标记 ${n} 条复核完成` : '保存失败', r === 'ok' ? 'success' : 'error')
}
function openItem(it: Item) { wb.visit(it.id); router.push({ path: '/content/editor', query: { id: it.id } }) }

const statusTabs = computed(() => [
  { key: 'all' as const, label: '全部', count: wb.items.length },
  { key: 'draft' as const, label: '草稿', count: counts.value.draft },
  { key: 'review' as const, label: '待审核', count: counts.value.review },
  { key: 'synced' as const, label: '已发布', count: counts.value.synced },
])
</script>

<template>
  <div class="review-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><component :is="meta.icon" :size="22" /> {{ meta.title }}</h1>
        <p class="page-sub">{{ meta.sub }}</p>
      </div>
      <div class="head-actions">
        <div class="search-box"><Search :size="15" /><input v-model="q" placeholder="搜索条目…" /></div>
        <button v-if="isRecycle && rows.length && auth.canEdit" class="btn btn-primary" @click="markAllReviewed"><Check :size="15" /> 全部标记已复核</button>
      </div>
    </div>

    <!-- 概览卡 -->
    <div v-if="!isRecycle" class="stat-row">
      <div class="stat-item card"><div class="si-icon draft"><FileEdit :size="18" /></div><div><div class="si-num">{{ counts.draft }}</div><div class="si-label">草稿</div></div></div>
      <div class="stat-item card"><div class="si-icon review"><Clock3 :size="18" /></div><div><div class="si-num">{{ counts.review }}</div><div class="si-label">待审核</div></div></div>
      <div class="stat-item card"><div class="si-icon synced"><CheckCircle2 :size="18" /></div><div><div class="si-num">{{ counts.synced }}</div><div class="si-label">已发布</div></div></div>
      <div class="stat-item card"><div class="si-icon overdue"><AlertTriangle :size="18" /></div><div><div class="si-num">{{ counts.overdue }}</div><div class="si-label">复核超期</div></div></div>
    </div>

    <!-- 待审核流程提示 -->
    <div v-if="!isRecycle" class="flow-tip">
      <span class="flow-step">创建内容</span><ArrowRight :size="13" />
      <span class="flow-step">草稿</span><ArrowRight :size="13" />
      <span class="flow-step">提交审核</span><ArrowRight :size="13" />
      <span class="flow-step">待审核</span><ArrowRight :size="13" />
      <span class="flow-step done">已发布</span>
    </div>

    <div v-if="!isRecycle" class="tabs">
      <button v-for="t in statusTabs" :key="t.key" :class="{ on: tab === t.key }" @click="tab = t.key">{{ t.label }} <span>{{ t.count }}</span></button>
    </div>

    <!-- 批量条 -->
    <div v-if="checked.size" class="batch-bar">
      <span class="batch-count">已选 {{ checked.size }} 条</span>
      <button class="btn btn-sm" @click="toggleAll">{{ rows.every(i => checked.has(i.id)) ? '取消全选' : '全选' }}</button>
      <template v-if="!isRecycle">
        <button class="btn btn-sm" @click="setStatus('synced')">发布</button>
        <button class="btn btn-sm" @click="setStatus('review')">提交审核</button>
        <button class="btn btn-sm" @click="setStatus('draft')">退回草稿</button>
      </template>
      <button v-else class="btn btn-sm btn-primary" @click="markAllReviewed"><Check :size="13" /> 标记已复核</button>
      <button class="icon-btn sm" @click="checked = new Set()"><X :size="13" /></button>
    </div>

    <div class="card list-wrap">
      <div class="list-head">
        <label class="check-wrap" @click.stop><component :is="rows.every(i => checked.has(i.id)) && rows.length ? CheckSquare : Square" :size="15" @click="toggleAll" /></label>
        <span>{{ rows.length }} 条内容</span>
      </div>
      <div v-for="it in rows" :key="it.id" class="review-row" @click="openItem(it)">
        <label class="check-wrap" @click.stop><component :is="checked.has(it.id) ? CheckSquare : Square" :size="15" @click="toggleCheck(it.id)" /></label>
        <div class="row-body">
          <div class="row-title">{{ wb.titleOf(it) }}</div>
          <div class="row-meta"><span class="cat-chip">{{ it.category }}</span><StatusTag :status="wb.trOf(it).status" /><span v-if="it.updatedAt" class="muted">更新 {{ it.updatedAt }}</span></div>
        </div>
        <div v-if="isRecycle" class="overdue-badge"><AlertTriangle :size="14" /> 超期 {{ wb.overdueDays(it) }} 天</div>
        <button v-if="isRecycle && auth.canEdit" class="btn btn-sm" @click.stop="markReviewed(it)"><Check :size="13" /> 已复核</button>
      </div>
      <div v-if="!rows.length" class="empty">
        <CheckCircle2 :size="34" :stroke-width="1.4" />
        <div class="empty-title">{{ isRecycle ? '没有超期内容' : '该状态下暂无内容' }}</div>
        <div class="empty-desc">{{ isRecycle ? '所有内容都在复核周期内' : '切换其他状态查看' }}</div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.review-page { padding: 26px 32px; max-width: 1100px; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 18px; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; }
.page-title svg { color: var(--accent); }
.page-sub { color: var(--text-secondary); margin-top: 5px; }
.head-actions { display: flex; gap: 8px; }
.search-box { display: flex; align-items: center; gap: 7px; height: var(--control-h); padding: 0 10px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); color: var(--text-tertiary); }
.search-box input { border: none; outline: none; background: transparent; width: 160px; }
.stat-row { display: grid; grid-template-columns: repeat(4, 1fr); gap: 10px; margin-bottom: 14px; }
.stat-item { display: flex; align-items: center; gap: 12px; padding: 14px 16px; }
.si-icon { width: 38px; height: 38px; border-radius: var(--radius-sm); display: flex; align-items: center; justify-content: center; }
.si-icon.draft { background: var(--surface-hover); color: var(--text-secondary); }
.si-icon.review { background: var(--warning-soft); color: var(--warning); }
.si-icon.synced { background: var(--success-soft); color: var(--success); }
.si-icon.overdue { background: var(--danger-soft); color: var(--danger); }
.si-num { font-size: 22px; font-weight: 600; line-height: 1; }
.si-label { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 3px; }
.flow-tip { display: flex; align-items: center; gap: 8px; padding: 10px 14px; margin-bottom: 14px; background: var(--surface-sub); border: 1px solid var(--border); border-radius: var(--radius-sm); font-size: var(--fs-sm); color: var(--text-secondary); flex-wrap: wrap; }
.flow-step { padding: 3px 9px; border-radius: 4px; background: var(--surface); border: 1px solid var(--border); }
.flow-step.done { background: var(--success-soft); border-color: transparent; color: var(--success); }
.tabs { display: flex; gap: 4px; margin-bottom: 12px; border-bottom: 1px solid var(--border); }
.tabs button { display: inline-flex; align-items: center; gap: 6px; height: 36px; padding: 0 14px; border: none; border-bottom: 2px solid transparent; background: transparent; color: var(--text-secondary); font-size: var(--fs-base); cursor: pointer; }
.tabs button.on { border-bottom-color: var(--accent); color: var(--accent); font-weight: 600; }
.tabs button span { padding: 0 6px; border-radius: 9px; background: var(--surface-hover); font-size: var(--fs-xs); }
.batch-bar { display: flex; align-items: center; gap: 6px; padding: 8px 12px; margin-bottom: 10px; background: var(--accent-soft); border: 1px solid var(--accent-border); border-radius: var(--radius-sm); }
.batch-count { font-size: var(--fs-sm); color: var(--accent); font-weight: 600; }
.icon-btn.sm { width: 22px; height: 22px; }
.list-wrap { overflow: hidden; }
.list-head { display: flex; align-items: center; gap: 9px; padding: 9px 16px; border-bottom: 1px solid var(--border); font-size: var(--fs-sm); color: var(--text-secondary); }
.check-wrap { display: inline-flex; cursor: pointer; color: var(--text-tertiary); }
.review-row { display: flex; align-items: center; gap: 11px; padding: 12px 16px; border-bottom: 1px solid var(--border); cursor: pointer; }
.review-row:hover { background: var(--surface-sub); }
.review-row:last-child { border-bottom: none; }
.row-body { flex: 1; min-width: 0; }
.row-title { font-size: var(--fs-md); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.row-meta { display: flex; align-items: center; gap: 8px; margin-top: 4px; font-size: var(--fs-xs); color: var(--text-tertiary); }
.cat-chip { padding: 1px 6px; background: var(--surface-hover); border-radius: 4px; }
.muted { color: var(--text-tertiary); }
.overdue-badge { display: inline-flex; align-items: center; gap: 5px; color: var(--warning); font-size: var(--fs-sm); }
@media (max-width: 760px) { .review-page { padding: 18px 14px; } .page-head { flex-direction: column; } .stat-row { grid-template-columns: repeat(2, 1fr); } }
</style>
