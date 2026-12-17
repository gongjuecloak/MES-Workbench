<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  BarChart3, Search, Lightbulb, MessageSquareText, RefreshCw, TrendingUp,
  Eye, ThumbsUp, ThumbsDown, Flame, Target, Download, ArrowRight, Plus, Info,
  BookOpen, CheckCircle2, FolderOpen, Languages,
} from 'lucide-vue-next'
import { useWorkbenchStore } from '@/stores/workbench'
import { api } from '@/services/api/client'
import { toast } from '@/components/ui/toast'

const route = useRoute()
const router = useRouter()
const wb = useWorkbenchStore()
const kind = computed(() =>
  route.path.includes('search') ? 'search' :
  route.path.includes('gaps') ? 'gaps' :
  route.path.includes('feedback') ? 'feedback' : 'overview')

const meta = computed(() => ({
  overview: { title: '内容统计', icon: BarChart3, sub: '知识库整体数据，全部来自真实接口。' },
  search: { title: '搜索分析', icon: Search, sub: '真实搜索关键词与热度，发现用户关注点。' },
  gaps: { title: '知识缺口', icon: Lightbulb, sub: '零结果搜索词 = 用户想要但知识库没有的内容。' },
  feedback: { title: '用户反馈', icon: MessageSquareText, sub: '分享页收到的"这条解答有用吗"反馈统计。' },
}[kind.value]))

interface KwCount { kw: string; n: number; similar?: number }
interface ItemStat { itemId: string; views?: number; helpful?: number; notHelp?: number }
const stats = ref<{
  zeroKw: KwCount[]; topKw: KwCount[]; views: ItemStat[]; feedback: ItemStat[]
  total: number; generatedAt: string
} | null>(null)
const loading = ref(false)

async function refresh() {
  loading.value = true
  try {
    stats.value = await api.get<typeof stats.value>('/api/share/stats', true)
  } catch {
    // viewer 无权限时静默：显示本地统计
    stats.value = null
  }
  loading.value = false
}
onMounted(refresh)

function titleOf(id: string) {
  const it = wb.items.find(i => i.id === id)
  return it ? wb.titleOf(it) : id
}
const maxTop = computed(() => Math.max(1, ...(stats.value?.topKw || []).map(k => k.n)))
const maxView = computed(() => Math.max(1, ...(stats.value?.views || []).map(v => v.views || 0)))

// 分类分布 / 语言覆盖（本地真实数据）
const catDist = computed(() => {
  const m = new Map<string, number>()
  for (const it of wb.items) m.set(it.category, (m.get(it.category) || 0) + 1)
  return [...m.entries()].sort((a, b) => b[1] - a[1])
})
const maxCat = computed(() => Math.max(1, ...catDist.value.map(c => c[1])))

function exportCsv() {
  const rows = [['类型', '关键词/条目', '次数']]
  for (const k of stats.value?.topKw || []) rows.push(['热词', k.kw, String(k.n)])
  for (const k of stats.value?.zeroKw || []) rows.push(['缺口词', k.kw, String(k.n)])
  for (const v of stats.value?.views || []) rows.push(['浏览', titleOf(v.itemId), String(v.views || 0)])
  const csv = '\uFEFF' + rows.map(r => r.join(',')).join('\n')
  const url = URL.createObjectURL(new Blob([csv], { type: 'text/csv' }))
  const a = document.createElement('a'); a.href = url; a.download = '内容分析.csv'; a.click()
  URL.revokeObjectURL(url)
  toast('CSV 已导出', 'success')
}

function createFromGap(kw: string) {
  const it = wb.createItem()
  it.translations[wb.master] = { q: kw + '？', a: '', qImages: [], status: 'draft' }
  wb.addItem(it)
  toast('已创建草稿，前往知识库补全内容')
  router.push({ path: '/content/editor', query: { id: it.id } })
}
</script>

<template>
  <div class="ana-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><component :is="meta.icon" :size="22" /> {{ meta.title }}</h1>
        <p class="page-sub">{{ meta.sub }}</p>
      </div>
      <div class="head-actions">
        <span v-if="stats?.generatedAt" class="gen-time">数据生成于 {{ stats.generatedAt }}</span>
        <button class="btn" :disabled="loading" @click="refresh"><RefreshCw :size="15" :class="{ spin: loading }" /> 刷新</button>
        <button v-if="kind !== 'overview'" class="btn" @click="exportCsv"><Download :size="15" /> 导出 CSV</button>
      </div>
    </div>

    <!-- 内容统计 -->
    <template v-if="kind === 'overview'">
      <div class="stat-row">
        <div class="card stat-card"><div class="st-ic accent"><BookOpen :size="18" /></div><div><div class="st-num">{{ wb.items.length }}</div><div class="st-label">知识总数</div></div></div>
        <div class="card stat-card"><div class="st-ic success"><CheckCircle2 :size="18" /></div><div><div class="st-num">{{ wb.items.filter(i => wb.trOf(i).status === 'synced').length }}</div><div class="st-label">已发布</div></div></div>
        <div class="card stat-card"><div class="st-ic"><FolderOpen :size="18" /></div><div><div class="st-num">{{ wb.categories.length }}</div><div class="st-label">分类数</div></div></div>
        <div class="card stat-card"><div class="st-ic accent"><Languages :size="18" /></div><div><div class="st-num">{{ wb.languages.length }}</div><div class="st-label">语种数</div></div></div>
      </div>
      <div class="ana-grid">
        <div class="card panel">
          <div class="panel-head"><strong>分类分布</strong></div>
          <div class="panel-body">
            <div v-for="[cat, n] in catDist" :key="cat" class="bar-row">
              <span class="bar-label">{{ cat }}</span>
              <div class="bar-track"><div class="bar-fill" :style="{ width: (n / maxCat * 100) + '%' }"></div></div>
              <span class="bar-num">{{ n }}</span>
            </div>
            <div v-if="!catDist.length" class="panel-empty">暂无数据</div>
          </div>
        </div>
        <div class="card panel">
          <div class="panel-head"><strong>语言覆盖率</strong></div>
          <div class="panel-body">
            <div v-for="l in wb.languages" :key="l.code" class="bar-row">
              <span class="bar-label">{{ l.name }}</span>
              <div class="bar-track"><div class="bar-fill success" :style="{ width: (wb.items.filter(i => (i.translations[l.code]?.q || '').trim()).length / Math.max(1, wb.items.length) * 100) + '%' }"></div></div>
              <span class="bar-num">{{ wb.items.filter(i => (i.translations[l.code]?.q || '').trim()).length }}/{{ wb.items.length }}</span>
            </div>
          </div>
        </div>
      </div>
    </template>

    <!-- 搜索分析 -->
    <template v-else-if="kind === 'search'">
      <div v-if="!stats" class="card empty"><Info :size="30" /><div class="empty-title">暂无分享页统计数据</div><div class="empty-desc">分享页产生搜索/浏览后，这里会显示真实热词。你仍可在知识缺口页创建内容。</div></div>
      <template v-else>
        <div class="card panel">
          <div class="panel-head"><strong><Flame :size="16" /> 热门搜索词</strong><span class="muted">共 {{ stats.total }} 次互动</span></div>
          <div class="panel-body">
            <div v-for="k in stats.topKw" :key="k.kw" class="bar-row">
              <span class="bar-label">{{ k.kw }}</span>
              <div class="bar-track"><div class="bar-fill" :style="{ width: (k.n / maxTop * 100) + '%' }"></div></div>
              <span class="bar-num">{{ k.n }} 次</span>
            </div>
            <div v-if="!stats.topKw?.length" class="panel-empty">还没有热词记录</div>
          </div>
        </div>
        <div class="card panel" style="margin-top:14px">
          <div class="panel-head"><strong><Eye :size="16" /> 浏览排行</strong></div>
          <div class="panel-body">
            <div v-for="v in stats.views" :key="v.itemId" class="bar-row">
              <span class="bar-label long" :title="titleOf(v.itemId)">{{ titleOf(v.itemId) }}</span>
              <div class="bar-track"><div class="bar-fill success" :style="{ width: ((v.views || 0) / maxView * 100) + '%' }"></div></div>
              <span class="bar-num">{{ v.views }} 次</span>
            </div>
            <div v-if="!stats.views?.length" class="panel-empty">还没有浏览记录</div>
          </div>
        </div>
      </template>
    </template>

    <!-- 知识缺口 -->
    <template v-else-if="kind === 'gaps'">
      <div class="notice"><Lightbulb :size="16" /> 以下是真实用户在分享页搜索但没有找到结果的关键词，是下一篇知识的最佳选题。</div>
      <div class="card panel">
        <div class="panel-head"><strong><Target :size="16" /> 零结果搜索词</strong><span class="muted">{{ stats?.zeroKw?.length || 0 }} 个缺口</span></div>
        <div class="panel-body">
          <div v-for="k in stats?.zeroKw || []" :key="k.kw" class="gap-row">
            <div class="gap-word">{{ k.kw }}</div>
            <div class="gap-meta">搜索 {{ k.n }} 次<span v-if="k.similar !== undefined"> · 相似条目 {{ k.similar }}</span></div>
            <button class="btn btn-sm btn-primary" @click="createFromGap(k.kw)"><Plus :size="13" /> 新建知识</button>
          </div>
          <div v-if="!stats?.zeroKw?.length" class="panel-empty">暂时没有零结果搜索，知识覆盖良好</div>
        </div>
      </div>
    </template>

    <!-- 用户反馈 -->
    <template v-else>
      <div v-if="!stats" class="card empty"><Info :size="30" /><div class="empty-title">暂无反馈数据</div></div>
      <template v-else>
        <div class="stat-row">
          <div class="card stat-card"><div class="st-ic success"><ThumbsUp :size="18" /></div><div><div class="st-num">{{ stats.feedback?.reduce((n, f) => n + (f.helpful || 0), 0) || 0 }}</div><div class="st-label">有用反馈</div></div></div>
          <div class="card stat-card"><div class="st-ic danger"><ThumbsDown :size="18" /></div><div><div class="st-num">{{ stats.feedback?.reduce((n, f) => n + (f.notHelp || 0), 0) || 0 }}</div><div class="st-label">无用反馈</div></div></div>
        </div>
        <div class="card panel">
          <div class="panel-head"><strong><MessageSquareText :size="16" /> 条目反馈明细</strong></div>
          <div class="panel-body">
            <div v-for="f in stats.feedback" :key="f.itemId" class="feedback-row">
              <span class="fb-title" :title="titleOf(f.itemId)">{{ titleOf(f.itemId) }}</span>
              <span class="fb-good"><ThumbsUp :size="13" /> {{ f.helpful || 0 }}</span>
              <span class="fb-bad"><ThumbsDown :size="13" /> {{ f.notHelp || 0 }}</span>
            </div>
            <div v-if="!stats.feedback?.length" class="panel-empty">还没有收到反馈</div>
          </div>
        </div>
      </template>
    </template>
  </div>
</template>

<style scoped>
.ana-page { padding: 26px 32px; max-width: 1200px; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 18px; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; }
.page-title svg { color: var(--accent); }
.page-sub { color: var(--text-secondary); margin-top: 5px; }
.head-actions { display: flex; gap: 8px; align-items: center; }
.gen-time { font-size: var(--fs-xs); color: var(--text-tertiary); }
.spin { animation: spin .8s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.stat-row { display: grid; grid-template-columns: repeat(4, 1fr); gap: 10px; margin-bottom: 16px; }
.stat-card { display: flex; align-items: center; gap: 12px; padding: 16px; }
.st-ic { width: 36px; height: 36px; border-radius: var(--radius-sm); display: flex; align-items: center; justify-content: center; background: var(--surface-hover); color: var(--text-secondary); flex: none; }
.st-ic.accent { background: var(--accent-soft); color: var(--accent); }
.st-ic.success { background: var(--success-soft); color: var(--success); }
.st-ic.danger { background: var(--danger-soft); color: var(--danger); }
.st-num { font-size: 24px; font-weight: 600; line-height: 1; }
.st-label { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 4px; }
.ana-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; }
.panel { overflow: hidden; }
.panel-head { display: flex; align-items: center; justify-content: space-between; padding: 13px 16px; border-bottom: 1px solid var(--border); font-size: var(--fs-md); }
.panel-head strong { display: inline-flex; align-items: center; gap: 7px; }
.panel-head svg { color: var(--accent); }
.muted { font-size: var(--fs-sm); color: var(--text-tertiary); font-weight: 400; }
.panel-body { padding: 14px 16px; }
.bar-row { display: flex; align-items: center; gap: 10px; margin-bottom: 11px; font-size: var(--fs-sm); }
.bar-label { width: 90px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; flex: none; }
.bar-label.long { width: 180px; }
.bar-track { flex: 1; height: 8px; background: var(--surface-hover); border-radius: 4px; overflow: hidden; }
.bar-fill { height: 100%; background: var(--accent); border-radius: 4px; }
.bar-fill.success { background: var(--success); }
.bar-num { width: 44px; text-align: right; color: var(--text-secondary); flex: none; font-variant-numeric: tabular-nums; }
.panel-empty { padding: 28px; text-align: center; color: var(--text-tertiary); font-size: var(--fs-sm); }
.notice { display: flex; align-items: center; gap: 8px; padding: 11px 14px; margin-bottom: 14px; background: var(--warning-soft); color: var(--warning); border-radius: var(--radius-sm); font-size: var(--fs-sm); }
.gap-row { display: flex; align-items: center; gap: 12px; padding: 11px 0; border-bottom: 1px solid var(--border); }
.gap-row:last-child { border-bottom: none; }
.gap-word { font-size: var(--fs-md); font-weight: 600; min-width: 140px; }
.gap-meta { flex: 1; font-size: var(--fs-sm); color: var(--text-secondary); }
.feedback-row { display: flex; align-items: center; gap: 12px; padding: 9px 0; border-bottom: 1px solid var(--border); }
.feedback-row:last-child { border-bottom: none; }
.fb-title { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.fb-good { display: inline-flex; align-items: center; gap: 4px; color: var(--success); }
.fb-bad { display: inline-flex; align-items: center; gap: 4px; color: var(--danger); }
@media (max-width: 860px) { .ana-page { padding: 18px 14px; } .page-head, .head-actions { flex-direction: column; align-items: stretch; } .stat-row { grid-template-columns: repeat(2, 1fr); } .ana-grid { grid-template-columns: 1fr; } }
</style>
