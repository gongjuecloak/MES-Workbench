<script setup lang="ts">
// 最近更改：Wiki 的时间线页面。
// 数据来自后端 activity_events（真实保存事件），按日期分组，支持时间/用户/语言/类型筛选。
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  Plus, Pencil, Trash2, RotateCcw, Languages, ShieldCheck, UploadCloud,
  FolderTree, Tag, RefreshCw, ArrowRight,
} from 'lucide-vue-next'
import { api } from '@/services/api/client'
import { toast } from '@/components/ui/toast'

interface Activity {
  id: number
  type: string
  itemId: string
  lang: string
  actor: string
  role?: string
  summary?: string
  minor: boolean
  q: string
  category: string
  createdAt: string
}

const route = useRoute()
const router = useRouter()

const items = ref<Activity[]>([])
const total = ref(0)
const actors = ref<string[]>([])
const langNames = ref<Record<string, string>>({})
const loading = ref(false)

const days = ref(Number(route.query.days) || 7)
const limit = ref(Number(route.query.limit) || 100)
const type = ref(String(route.query.type || ''))
const actor = ref(String(route.query.actor || ''))
const lang = ref(String(route.query.lang || ''))
const includeMinor = ref(route.query.minor === '1')

const TYPES = [
  { v: '', label: '全部操作' },
  { v: 'create', label: '新建' },
  { v: 'edit', label: '修改' },
  { v: 'translate', label: '翻译' },
  { v: 'review', label: '提交审核' },
  { v: 'publish', label: '发布' },
  { v: 'delete', label: '删除' },
  { v: 'restore', label: '恢复' },
  { v: 'category', label: '分类调整' },
  { v: 'tag', label: '标签调整' },
]

const TYPE_META: Record<string, { label: string; cls: string; icon: unknown }> = {
  create: { label: '新建', cls: 'create', icon: Plus },
  edit: { label: '修改', cls: 'edit', icon: Pencil },
  translate: { label: '翻译', cls: 'translate', icon: Languages },
  review: { label: '审核', cls: 'review', icon: ShieldCheck },
  publish: { label: '发布', cls: 'publish', icon: UploadCloud },
  delete: { label: '删除', cls: 'delete', icon: Trash2 },
  restore: { label: '恢复', cls: 'restore', icon: RotateCcw },
  category: { label: '分类', cls: 'meta', icon: FolderTree },
  tag: { label: '标签', cls: 'meta', icon: Tag },
}

async function load() {
  loading.value = true
  try {
    const qs = new URLSearchParams({
      days: String(days.value), limit: String(limit.value),
    })
    if (type.value) qs.set('type', type.value)
    if (actor.value) qs.set('actor', actor.value)
    if (lang.value) qs.set('lang', lang.value)
    if (includeMinor.value) qs.set('minor', '1')
    const r = await api.get<{
      items: Activity[]; total: number; actors: string[]; langNames: Record<string, string>
    }>(`/api/recent-changes?${qs.toString()}`, true)
    items.value = r.items || []
    total.value = r.total || 0
    actors.value = r.actors || []
    langNames.value = r.langNames || {}
    syncQuery()
  } catch (e) {
    toast('最近更改加载失败：' + (e as Error).message, 'error')
  } finally {
    loading.value = false
  }
}

function syncQuery() {
  const q: Record<string, string> = { days: String(days.value), limit: String(limit.value) }
  if (type.value) q.type = type.value
  if (actor.value) q.actor = actor.value
  if (lang.value) q.lang = lang.value
  if (includeMinor.value) q.minor = '1'
  router.replace({ query: q })
}

function setDays(d: number) { days.value = d; load() }
function setLimit(l: number) { limit.value = l; load() }
watch([type, actor, lang, includeMinor], load)

const groups = computed(() => {
  const out: { date: string; label: string; rows: Activity[] }[] = []
  for (const a of items.value) {
    const d = a.createdAt.slice(0, 10)
    let g = out[out.length - 1]
    if (!g || g.date !== d) {
      g = { date: d, label: dateLabel(d), rows: [] }
      out.push(g)
    }
    g.rows.push(a)
  }
  return out
})

function dateLabel(d: string) {
  const dt = new Date(d + 'T00:00:00')
  const today = new Date(); today.setHours(0, 0, 0, 0)
  const diff = Math.round((today.getTime() - dt.getTime()) / 86400000)
  const week = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'][dt.getDay()]
  const base = `${dt.getFullYear()}年${dt.getMonth() + 1}月${dt.getDate()}日`
  if (diff === 0) return `今天 · ${base}`
  if (diff === 1) return `昨天 · ${base}`
  return `${base} ${week}`
}

function hhmm(s: string) { return s.slice(11, 16) }
function langName(code: string) { return langNames.value[code] || code || '—' }
function diffLink(a: Activity) {
  return { path: `/faq/${a.itemId}`, query: { tab: 'history', revAt: a.createdAt, lang: a.lang } }
}

onMounted(load)
</script>

<template>
  <div class="rc">
    <header class="rc-head">
      <div>
        <h1>最近更改</h1>
        <p class="rc-sub">这里是整个 Wiki 的知识变动记录，数据来自真实保存事件。</p>
      </div>
      <button class="btn btn-sm" :disabled="loading" @click="load">
        <RefreshCw :size="14" /> 刷新
      </button>
    </header>

    <div class="rc-filters card">
      <div class="frow">
        <span class="lb">时间范围</span>
        <div class="seg">
          <button v-for="d in [1, 3, 7, 14, 30]" :key="d" :class="{ on: days === d }" @click="setDays(d)">
            {{ d }} 天
          </button>
        </div>
        <span class="lb">显示</span>
        <select class="select" :value="limit" @change="setLimit(Number(($event.target as HTMLSelectElement).value))">
          <option :value="50">50 条</option>
          <option :value="100">100 条</option>
          <option :value="250">250 条</option>
        </select>
      </div>
      <div class="frow">
        <span class="lb">操作</span>
        <select v-model="type" class="select">
          <option v-for="t in TYPES" :key="t.v" :value="t.v">{{ t.label }}</option>
        </select>
        <span class="lb">用户</span>
        <select v-model="actor" class="select">
          <option value="">全部用户</option>
          <option v-for="a in actors" :key="a" :value="a">{{ a }}</option>
        </select>
        <span class="lb">语言</span>
        <select v-model="lang" class="select">
          <option value="">全部语言</option>
          <option v-for="(n, c) in langNames" :key="c" :value="c">{{ n }}</option>
        </select>
        <label class="chk"><input v-model="includeMinor" type="checkbox" /> 包含微小修改</label>
      </div>
      <div class="fstat">最近 {{ days }} 天 · 共 <b>{{ total }}</b> 条更改 · 当前显示 {{ items.length }} 条</div>
    </div>

    <div v-if="loading && !items.length" class="rc-loading">正在加载…</div>
    <div v-else-if="!items.length" class="empty" style="padding:48px 0">
      <div class="empty-title">这个范围内没有更改</div>
      <div class="empty-desc">换个时间范围或清除筛选看看；新建或修改知识后会立即出现在这里。</div>
    </div>

    <section v-for="g in groups" :key="g.date" class="rc-group">
      <h2 class="rc-date">{{ g.label }}</h2>
      <div class="rc-list">
        <div v-for="a in g.rows" :key="a.id" class="rc-row">
          <span class="rc-time">{{ hhmm(a.createdAt) }}</span>
          <span class="rc-type" :class="TYPE_META[a.type]?.cls || 'edit'">
            {{ TYPE_META[a.type]?.label || a.type }}
          </span>
          <div class="rc-main">
            <router-link class="rc-title" :to="`/faq/${a.itemId}`">
              {{ a.q || '（未填写标题）' }}
            </router-link>
            <div class="rc-meta">
              <span>{{ a.category || '未分类' }}</span>
              <span class="dot"></span>
              <span>{{ langName(a.lang) }}</span>
              <span class="dot"></span>
              <span>{{ a.actor || '未知用户' }}</span>
              <template v-if="a.summary">
                <span class="dot"></span>
                <span class="rc-summary">{{ a.summary }}</span>
              </template>
              <span v-if="a.minor" class="rc-minor">微小修改</span>
            </div>
          </div>
          <div class="rc-links">
            <router-link :to="diffLink(a)">差异 <ArrowRight :size="12" /></router-link>
            <router-link :to="`/faq/${a.itemId}`">查看</router-link>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.rc { max-width: 1200px; margin: 0 auto; padding: 20px 32px 48px; }
.rc-head { display: flex; align-items: flex-start; gap: 16px; margin-bottom: 16px; }
.rc-head h1 { font-size: 24px; margin: 0 0 4px; font-weight: 600; }
.rc-sub { margin: 0; color: var(--text-tertiary); font-size: var(--fs-sm); }
.rc-head .btn { margin-left: auto; }

.rc-filters { padding: 12px 14px; display: flex; flex-direction: column; gap: 10px; margin-bottom: 18px; }
.rc-filters .select { width: auto; min-width: 132px; }
.frow { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.lb { font-size: var(--fs-xs); color: var(--text-tertiary); }
.seg { display: inline-flex; border: 1px solid var(--border); border-radius: var(--radius); overflow: hidden; }
.seg button { height: 30px; padding: 0 12px; border: 0; border-right: 1px solid var(--border); background: var(--surface); font-size: 12.5px; color: var(--text-secondary); cursor: pointer; }
.seg button:last-child { border-right: 0; }
.seg button:hover { background: var(--surface-hover); }
.seg button.on { background: var(--accent-soft); color: var(--accent); font-weight: 500; }
.chk { display: inline-flex; align-items: center; gap: 6px; font-size: 12.5px; color: var(--text-secondary); cursor: pointer; margin-left: auto; }
.fstat { font-size: var(--fs-xs); color: var(--text-tertiary); }
.fstat b { color: var(--text); }

.rc-loading { padding: 40px; text-align: center; color: var(--text-tertiary); }
.rc-group { margin-bottom: 22px; }
.rc-date { font-size: 13px; font-weight: 600; color: var(--text-secondary); margin: 0 0 8px; padding-bottom: 6px; border-bottom: 1px solid var(--border); }
.rc-list { display: flex; flex-direction: column; }
.rc-row { display: flex; align-items: flex-start; gap: 12px; padding: 10px 8px; border-radius: var(--radius); }
.rc-row:hover { background: var(--surface-sub); }
.rc-time { width: 46px; flex: none; font-size: 12.5px; color: var(--text-tertiary); font-variant-numeric: tabular-nums; padding-top: 1px; }
.rc-type { flex: none; font-size: 11px; padding: 1px 8px; border-radius: 99px; margin-top: 1px; border: 1px solid transparent; }
.rc-type.create { background: var(--success-soft); color: var(--success); }
.rc-type.edit { background: var(--accent-soft); color: var(--accent); }
.rc-type.translate { background: #F1EDFD; color: #6D4AC7; }
.rc-type.review { background: var(--warning-soft); color: var(--warning); }
.rc-type.publish { background: var(--success-soft); color: var(--success); }
.rc-type.delete { background: var(--danger-soft); color: var(--danger); }
.rc-type.restore { background: var(--success-soft); color: var(--success); }
.rc-type.meta { background: var(--surface-hover); color: var(--text-secondary); }
.rc-main { flex: 1; min-width: 0; }
.rc-title { font-size: var(--fs-md); color: var(--accent); text-decoration: none; font-weight: 500; }
.rc-title:hover { text-decoration: underline; }
.rc-meta { display: flex; align-items: center; gap: 7px; flex-wrap: wrap; margin-top: 2px; font-size: var(--fs-xs); color: var(--text-tertiary); }
.rc-meta .dot { width: 3px; height: 3px; border-radius: 50%; background: var(--border-strong); }
.rc-summary { color: var(--text-secondary); }
.rc-minor { background: var(--surface-hover); border-radius: 99px; padding: 0 6px; }
.rc-links { flex: none; display: flex; gap: 10px; font-size: 12px; }
.rc-links a { color: var(--text-secondary); text-decoration: none; display: inline-flex; align-items: center; gap: 3px; }
.rc-links a:hover { color: var(--accent); }
@media (max-width: 640px) {
  .rc-links { display: none; }
  .rc-row { gap: 8px; }
  .rc-time { width: 40px; }
}
</style>
