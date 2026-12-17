<script setup lang="ts">
// 答案质量待办：把「没帮助反馈 / 复核超期 / 待审核」聚合成一张按优先级排序的清单。
// 数据来自后端聚合接口，前端只负责排序展示与跳转，不改任何内容。
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { AlertTriangle, ThumbsDown, Clock3, ClipboardCheck, RefreshCw, ArrowUpRight, ListChecks } from 'lucide-vue-next'
import { api } from '@/services/api/client'
import { toast } from '@/components/ui/toast'

interface QueueRow {
  itemId: string
  title: string
  category: string
  lang: string
  status: string
  notHelp: number
  overdue: number
  review: boolean
  updatedAt: string
  score: number
  reasons: string[]
}
const router = useRouter()
const rows = ref<QueueRow[]>([])
const total = ref(0)
const generatedAt = ref('')
const loading = ref(false)

async function refresh() {
  loading.value = true
  try {
    const r = await api.get<{ items: QueueRow[]; total: number; generatedAt: string }>('/api/quality/queue', true)
    rows.value = r.items || []
    total.value = r.total || 0
    generatedAt.value = r.generatedAt || ''
  } catch (e) {
    toast('加载待办失败：' + (e as Error).message, 'error')
  } finally {
    loading.value = false
  }
}
onMounted(refresh)

const maxScore = computed(() => Math.max(1, ...rows.value.map(r => r.score)))
function open(r: QueueRow) { router.push(`/faq/${r.itemId}`) }
</script>

<template>
  <div class="page qq">
    <header class="page-head">
      <div>
        <div class="kicker"><span class="eyebrow">知识维护</span></div>
        <h1 class="page-title"><ListChecks :size="20" /> 答案质量待办</h1>
        <p class="page-sub">把没帮助反馈、复核超期、待审核合在一起——先修最该修的那条。</p>
      </div>
      <div class="head-actions">
        <span v-if="generatedAt" class="gen-time">更新于 {{ generatedAt }}</span>
        <button class="btn" :disabled="loading" @click="refresh"><RefreshCw :size="15" :class="{ spin: loading }" /> 刷新</button>
      </div>
    </header>

    <div v-if="rows.length" class="summary">
      <div class="sum-cell"><span class="sum-num num">{{ total }}</span><span class="sum-label">条待处理</span></div>
      <div class="sum-cell"><span class="sum-num num">{{ rows.filter(r => r.notHelp > 0).length }}</span><span class="sum-label">有差评</span></div>
      <div class="sum-cell"><span class="sum-num num">{{ rows.filter(r => r.overdue > 0).length }}</span><span class="sum-label">复核超期</span></div>
      <div class="sum-cell"><span class="sum-num num">{{ rows.filter(r => r.review).length }}</span><span class="sum-label">待审核</span></div>
    </div>

    <div v-if="rows.length" class="queue">
      <button v-for="(r, i) in rows" :key="r.itemId" class="q-row" @click="open(r)">
        <span class="q-rank num">{{ String(i + 1).padStart(2, '0') }}</span>
        <span class="q-body">
          <span class="q-title">{{ r.title }}</span>
          <span class="q-meta">{{ r.category }} · {{ r.status }}</span>
          <span class="q-reasons">
            <span v-if="r.notHelp > 0" class="reason danger"><ThumbsDown :size="11" /> {{ r.notHelp }} 人没帮助</span>
            <span v-if="r.overdue > 0" class="reason warn"><Clock3 :size="11" /> 超期 {{ r.overdue }} 天</span>
            <span v-if="r.review" class="reason"><ClipboardCheck :size="11" /> 待审核</span>
          </span>
        </span>
        <span class="q-score">
          <span class="score-bar"><i :style="{ width: (r.score / maxScore * 100) + '%' }"></i></span>
          <span class="score-num num">{{ r.score }}</span>
        </span>
        <ArrowUpRight :size="15" class="q-go" />
      </button>
    </div>

    <div v-else class="empty">
      <AlertTriangle :size="28" :stroke-width="1.4" />
      <div class="empty-title">没有需要优先处理的问题</div>
      <div class="empty-desc">收到差评、复核超期或提交待审核后，这里会出现待办。</div>
    </div>
  </div>
</template>

<style scoped>
.qq { max-width: 960px; }
.page-head { display: flex; align-items: flex-end; justify-content: space-between; gap: 20px; padding-bottom: 20px; border-bottom: 1px solid var(--border-strong); }
.kicker { margin-bottom: 8px; }
.page-title { display: inline-flex; align-items: center; gap: 9px; font-size: var(--fs-xl); font-weight: 650; letter-spacing: -.02em; }
.page-sub { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 6px; }
.gen-time { font-size: var(--fs-xs); color: var(--text-tertiary); }
.head-actions { display: flex; align-items: center; gap: 10px; flex: none; }

.summary { display: grid; grid-template-columns: repeat(4, 1fr); margin: 24px 0 8px; border-top: 1px solid var(--border-strong); border-bottom: 1px solid var(--border); }
.sum-cell { display: flex; flex-direction: column; gap: 5px; padding: 16px 0 14px 18px; border-left: 1px solid var(--border); }
.sum-cell:first-child { border-left: 0; padding-left: 0; }
.sum-num { font-size: 28px; font-weight: 600; line-height: 1; }
.sum-label { font-size: var(--fs-sm); color: var(--text-secondary); }

.queue { margin-top: 12px; }
.q-row { display: flex; align-items: center; gap: 14px; width: 100%; text-align: left; padding: 15px 8px 15px 0; border: 0; border-bottom: 1px solid var(--border); background: transparent; color: var(--text); cursor: pointer; }
.q-row:hover { background: var(--surface-sub); }
.q-rank { font-size: 12px; color: var(--text-tertiary); flex: none; width: 22px; }
.q-body { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 4px; }
.q-title { font-size: var(--fs-md); font-weight: 600; line-height: 1.5; }
.q-row:hover .q-title { color: var(--accent); }
.q-meta { font-size: var(--fs-xs); color: var(--text-tertiary); }
.q-reasons { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 2px; }
.reason { display: inline-flex; align-items: center; gap: 3px; font-size: var(--fs-xs); color: var(--text-secondary); padding: 2px 7px; border: 1px solid var(--border); border-radius: 999px; }
.reason.danger { color: var(--danger); border-color: var(--danger); }
.reason.warn { color: var(--warning); border-color: var(--warning); }
.q-score { display: flex; flex-direction: column; align-items: flex-end; gap: 5px; flex: none; width: 90px; }
.score-bar { width: 78px; height: 4px; border-radius: 2px; background: var(--border); overflow: hidden; }
.score-bar i { display: block; height: 100%; background: var(--accent); }
.score-num { font-size: var(--fs-xs); color: var(--text-tertiary); }
.q-go { flex: none; color: var(--text-tertiary); opacity: 0; transition: opacity var(--dur) var(--ease); }
.q-row:hover .q-go { opacity: 1; }

.empty { display: flex; flex-direction: column; align-items: center; text-align: center; padding: 64px 20px; color: var(--text-secondary); }
.empty-title { margin-top: 12px; font-size: var(--fs-md); font-weight: 600; color: var(--text); }
.empty-desc { font-size: var(--fs-sm); margin-top: 6px; }
.spin { animation: spin 1s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }

@media (max-width: 720px) {
  .summary { grid-template-columns: repeat(2, 1fr); }
  .sum-cell:nth-child(3) { border-left: 0; padding-left: 0; }
  .q-score { width: 54px; }
  .score-bar { width: 50px; }
}
</style>
