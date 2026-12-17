<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import {
  BookOpen, CheckCircle2, FileEdit, Clock3, Languages, AlertTriangle,
  TrendingUp, ArrowRight, Sparkles,
} from 'lucide-vue-next'
import { useWorkbenchStore, type Item } from '@/stores/workbench'
import { api } from '@/services/api/client'

const router = useRouter()
const wb = useWorkbenchStore()
const stats = ref<Record<string, unknown>>({})

const items = computed(() => wb.items)
const master = computed(() => wb.data?.masterLang || 'zh')

function trOf(it: Item) { return it.translations?.[master.value] }
function isDraft(it: Item) { return trOf(it)?.status === 'draft' }
function isReview(it: Item) { return trOf(it)?.status === 'review' }
function isSynced(it: Item) { return trOf(it)?.status === 'synced' }

function overdueOf(it: Item): number {
  if (!it.reviewDays || !it.updatedAt) return 0
  const days = Math.floor((Date.now() - new Date(it.updatedAt).getTime()) / 86400000)
  return days > it.reviewDays ? days - it.reviewDays : 0
}
const overdueItems = computed(() => items.value.filter(it => overdueOf(it) > 0))

// 待翻译：非主语言缺失或 draft 的条目
const pendingTranslation = computed(() => {
  const langs = wb.languages.filter(l => l.code !== master.value)
  return items.value.filter(it => langs.some(l => !it.translations?.[l.code] || it.translations[l.code].status === 'draft')).length
})

const overview = computed(() => [
  { label: '知识总数', value: items.value.length, icon: BookOpen, tone: 'accent', to: '/knowledge' },
  { label: '已发布', value: items.value.filter(isSynced).length, icon: CheckCircle2, tone: 'success', to: '/content/review' },
  { label: '草稿', value: items.value.filter(isDraft).length, icon: FileEdit, tone: 'neutral', to: '/content/review' },
  { label: '待审核', value: items.value.filter(isReview).length, icon: Clock3, tone: 'warning', to: '/content/review' },
  { label: '待翻译', value: pendingTranslation.value, icon: Languages, tone: 'accent', to: '/content/languages' },
  { label: '待复核', value: overdueItems.value.length, icon: AlertTriangle, tone: 'danger', to: '/content/recycle' },
])

const recent = computed(() => [...items.value]
  .filter(it => it.updatedAt)
  .sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || ''))
  .slice(0, 6))

function fmtDate(s?: string) {
  if (!s) return '—'
  const d = new Date(s)
  return isNaN(d.getTime()) ? s : d.toLocaleDateString('zh-CN', { month: '2-digit', day: '2-digit' }) + ' ' + d.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
}
function titleOf(it: Item) { return trOf(it)?.q || '（未填写问题）' }

onMounted(async () => {
  try { stats.value = await api.get('/api/share/stats', true) } catch { /* 忽略 */ }
})
</script>
<template>
  <div class="dash">
    <div class="dash-head">
      <div>
        <h1 class="dash-title">工作概览</h1>
        <p class="dash-sub">欢迎回来，这里是知识库的整体状况与待办。</p>
      </div>
      <div class="dash-updated">数据更新于 {{ fmtDate(wb.data?.savedAt) }}</div>
    </div>

    <div class="stat-grid">
      <RouterLink v-for="s in overview" :key="s.label" :to="s.to" class="stat-card card" :class="`tone-${s.tone}`">
        <div class="stat-icon"><component :is="s.icon" :size="19" :stroke-width="1.8" /></div>
        <div class="stat-value">{{ s.value }}</div>
        <div class="stat-label">{{ s.label }}</div>
      </RouterLink>
    </div>

    <div class="dash-row">
      <section class="card panel">
        <div class="panel-head">
          <div class="panel-title"><TrendingUp :size="16" /> 最近编辑</div>
          <RouterLink to="/work/recent" class="panel-more">查看全部 <ArrowRight :size="13" /></RouterLink>
        </div>
        <div v-if="recent.length" class="recent-list">
          <RouterLink v-for="it in recent" :key="it.id" to="/knowledge" class="recent-item">
            <span class="recent-dot"></span>
            <span class="recent-title">{{ titleOf(it) }}</span>
            <span class="recent-cat">{{ it.category }}</span>
            <span class="recent-time">{{ fmtDate(it.updatedAt) }}</span>
          </RouterLink>
        </div>
        <div v-else class="panel-empty">还没有编辑记录</div>
      </section>

      <section class="card panel">
        <div class="panel-head">
          <div class="panel-title"><Sparkles :size="16" /> 快速开始</div>
        </div>
        <div class="quick-list">
          <RouterLink to="/knowledge" class="quick-item">
            <span class="quick-num">01</span><span><strong>浏览全部知识</strong><small>按分类与标签快速定位</small></span><ArrowRight :size="15" />
          </RouterLink>
          <RouterLink to="/content/quality" class="quick-item">
            <span class="quick-num">02</span><span><strong>内容质检</strong><small>发现空标题、失效图片等问题</small></span><ArrowRight :size="15" />
          </RouterLink>
          <RouterLink to="/analytics/gaps" class="quick-item">
            <span class="quick-num">03</span><span><strong>知识缺口</strong><small>从真实搜索词找下一篇选题</small></span><ArrowRight :size="15" />
          </RouterLink>
        </div>
      </section>
    </div>
  </div>
</template>
<style scoped>
.dash { padding: 28px 32px; max-width: 1400px; }
.dash-head { display: flex; align-items: flex-end; justify-content: space-between; margin-bottom: 22px; }
.dash-title { font-size: var(--fs-2xl); font-weight: 600; letter-spacing: -.02em; }
.dash-sub { color: var(--text-secondary); font-size: var(--fs-base); margin-top: 4px; }
.dash-updated { font-size: var(--fs-xs); color: var(--text-tertiary); }
.stat-grid { display: grid; grid-template-columns: repeat(6, 1fr); gap: 12px; margin-bottom: 20px; }
@media (max-width: 1200px) { .stat-grid { grid-template-columns: repeat(3, 1fr); } }
@media (max-width: 640px) {
  .dash { padding: 18px 14px; }
  .stat-grid { grid-template-columns: repeat(2, 1fr); gap: 8px; }
  .dash-head { align-items: flex-start; }
  .dash-updated { display: none; }
}
.stat-card { padding: 16px; display: flex; flex-direction: column; gap: 3px; transition: border-color .12s, transform .12s; }
.stat-card:hover { border-color: var(--accent-border); transform: translateY(-2px); }
.stat-icon { width: 32px; height: 32px; border-radius: var(--radius-sm); display: flex; align-items: center; justify-content: center; margin-bottom: 8px; background: var(--surface-hover); color: var(--text-secondary); }
.tone-accent .stat-icon { background: var(--accent-soft); color: var(--accent); }
.tone-success .stat-icon { background: var(--success-soft); color: var(--success); }
.tone-warning .stat-icon { background: var(--warning-soft); color: var(--warning); }
.tone-danger .stat-icon { background: var(--danger-soft); color: var(--danger); }
.stat-value { font-size: 24px; font-weight: 600; line-height: 1.2; }
.stat-label { font-size: var(--fs-sm); color: var(--text-secondary); }
.dash-row { display: grid; grid-template-columns: 1.5fr 1fr; gap: 16px; }
@media (max-width: 900px) { .dash-row { grid-template-columns: 1fr; } }
.panel { padding: 0; overflow: hidden; }
.panel-head { display: flex; align-items: center; justify-content: space-between; padding: 14px 18px; border-bottom: 1px solid var(--border); }
.panel-title { display: flex; align-items: center; gap: 7px; font-size: var(--fs-md); font-weight: 600; }
.panel-title svg { color: var(--accent); }
.panel-more { display: flex; align-items: center; gap: 4px; font-size: var(--fs-sm); color: var(--text-secondary); }
.panel-empty { padding: 40px; text-align: center; color: var(--text-tertiary); }
.recent-list { padding: 6px 0; }
.recent-item { display: flex; align-items: center; gap: 10px; padding: 9px 18px; font-size: var(--fs-base); }
.recent-item:hover { background: var(--surface-sub); }
.recent-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--accent); flex: none; }
.recent-title { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.recent-cat { font-size: var(--fs-xs); color: var(--text-secondary); padding: 1px 7px; background: var(--surface-hover); border-radius: 4px; }
.recent-time { font-size: var(--fs-xs); color: var(--text-tertiary); white-space: nowrap; }
.quick-list { padding: 8px 10px; }
.quick-item { display: flex; align-items: center; gap: 12px; padding: 11px 10px; border-radius: var(--radius-sm); }
.quick-item:hover { background: var(--surface-sub); }
.quick-item > span:nth-child(2) { flex: 1; display: flex; flex-direction: column; }
.quick-item strong { font-size: var(--fs-base); font-weight: 500; }
.quick-item small { font-size: var(--fs-xs); color: var(--text-tertiary); }
.quick-item > svg { color: var(--text-tertiary); }
.quick-num { font-family: var(--font-mono); font-size: var(--fs-sm); color: var(--accent); }
</style>
