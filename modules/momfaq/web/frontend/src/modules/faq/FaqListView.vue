<script setup lang="ts">
// 问题库：左侧分类、顶部筛选、中间问题列表、宽屏右侧动态。
// 列表只做「找得到」这件事，点进去才是答案正文。
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  Search, Plus, X, ChevronRight, SlidersHorizontal, ArrowUpDown,
  Inbox, Clock3, Languages,
} from 'lucide-vue-next'
import { useWorkbenchStore, type Item } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import StatusTag from '@/components/ui/StatusTag.vue'
import { api } from '@/services/api/client'
import { categoryCounts, excerpt, fmtDay, isFresh, topTags, safeSnippet, trackSearch } from '@/services/faq'

const route = useRoute()
const router = useRouter()
const wb = useWorkbenchStore()
const auth = useAuthStore()

const q = ref(String(route.query.q || ''))
const cat = ref(String(route.query.cat || ''))
const tag = ref(String(route.query.tag || ''))
const status = ref(String(route.query.status || ''))
const lang = ref(String(route.query.lang || ''))
const sort = ref<'relevance' | 'updated' | 'title' | 'created'>('relevance')
const limit = ref(20)
const showFilters = ref(false)

// 服务端全文检索命中，保留后端相关度顺序。
// 'done' 且空数组＝服务器确认无命中（不回退）；'failed'＝网络失败，才用本地宽泛匹配兜底。
interface SearchHit { itemId: string; lang: string; title: string; snippet: string }
const serverHits = ref<SearchHit[]>([])
const searchState = ref<'idle' | 'loading' | 'done' | 'failed'>('idle')
let searchTimer: ReturnType<typeof setTimeout> | null = null
let searchSeq = 0

const master = computed(() => wb.master)
const counts = computed(() => categoryCounts(wb.items, lang.value || master.value, master.value))
const totalAll = computed(() => [...counts.value.values()].reduce((a, b) => a + b, 0))

const cats = computed(() => {
  const declared = wb.categories.length ? wb.categories : [...counts.value.keys()]
  return declared.map(name => ({ name, count: counts.value.get(name) || 0 }))
    .sort((a, b) => b.count - a.count || a.name.localeCompare(b.name, 'zh'))
})

const statusOptions = [
  { v: '', label: '全部' },
  { v: 'synced', label: '已解决' },
  { v: 'review', label: '待审核' },
  { v: 'draft', label: '完善中' },
]

function titleOf(it: Item) { return wb.titleOf(it, lang.value || master.value) }
function statusOf(it: Item) { return wb.trOf(it, lang.value || master.value).status }
// 服务端命中时显示带高亮的片段；其余情况回退到正文摘录。
function snippetOf(it: Item): string {
  if (searchState.value === 'done') {
    const hit = serverHits.value.find(h => h.itemId === it.id)
    if (hit?.snippet) return hit.snippet
  }
  return excerpt(it, lang.value || master.value, 130)
}

// 后端全文检索：防抖 + 序号丢弃过期响应；服务器明确返回时用其结果，网络失败再回退本地。
function runSearch() {
  const kw = q.value.trim()
  const seq = ++searchSeq
  if (searchTimer) clearTimeout(searchTimer)
  if (!kw) { serverHits.value = []; searchState.value = 'idle'; return }
  searchState.value = 'loading'
  searchTimer = setTimeout(async () => {
    try {
      const r = await api.get<{ hits: SearchHit[] }>(`/api/search?q=${encodeURIComponent(kw)}`, true)
      if (seq !== searchSeq) return
      serverHits.value = r.hits || []
      searchState.value = 'done'
      trackSearch(kw, serverHits.value.length > 0)
    } catch {
      if (seq !== searchSeq) return
      serverHits.value = []
      searchState.value = 'failed'
      // 网络失败不算「零结果」，不污染缺口统计。
    }
  }, 240)
}

// 关键词候选集：服务端命中优先（按相关度去重排序）→ 无结果保持空 → 失败才本地兜底。
function keywordMatches(): { items: Item[]; byServer: boolean } {
  const kw = q.value.trim().toLowerCase()
  if (!kw) return { items: wb.items.filter(it => (it.translations?.[master.value]?.q || '').trim()), byServer: false }

  if (searchState.value === 'done') {
    const byId = new Map(wb.items.map(it => [it.id, it]))
    const seen = new Set<string>()
    const items: Item[] = []
    for (const h of serverHits.value) {
      if (seen.has(h.itemId)) continue
      seen.add(h.itemId)
      const it = byId.get(h.itemId)
      if (it) items.push(it)
    }
    return { items, byServer: true }
  }

  if (searchState.value === 'failed' || searchState.value === 'loading') {
    // 离线兜底：跨语言、跨字段宽泛匹配，保证断网也能用。
    const items = wb.items.filter(it => {
      const hay = [it.category, ...(it.tags || []), ...Object.values(it.translations || {}).flatMap(tr => [tr.q, tr.a])]
        .join(' ').toLowerCase()
      return hay.includes(kw)
    })
    return { items, byServer: false }
  }
  return { items: [], byServer: true }
}

const filtered = computed(() => {
  const inLang = lang.value || master.value
  let { items: list, byServer } = keywordMatches()

  // 服务端命中只按条目存在性过滤；语言筛选仍作用于译文，避免命中语言与筛选语言错位时误杀。
  if (lang.value) list = list.filter(it => (it.translations?.[lang.value]?.q || '').trim())
  if (cat.value) list = list.filter(it => (it.category || '未分类') === cat.value)
  if (tag.value) list = list.filter(it => (it.tags || []).includes(tag.value))
  if (status.value) list = list.filter(it => {
    const s = statusOf(it)
    if (status.value === 'synced') return s === 'synced' || s === 'published'
    return s === status.value
  })

  if (byServer && sort.value === 'relevance') return list
  return [...list].sort((a, b) => {
    if (sort.value === 'title') return titleOf(a).localeCompare(titleOf(b), 'zh')
    if (sort.value === 'created') return b.id.localeCompare(a.id)
    return (b.updatedAt || '').localeCompare(a.updatedAt || '')
  })
})

const shown = computed(() => filtered.value.slice(0, limit.value))
const hasMore = computed(() => filtered.value.length > limit.value)

const activeFilters = computed(() => [cat.value, tag.value, status.value, lang.value].filter(Boolean).length)
const weekNew = computed(() => wb.items.filter(it => isFresh(it.updatedAt, 7)).length)
const tags = computed(() => topTags(wb.items, 16))

// 关键词变化触发全文检索；无关键词时回到默认的相关度模式。
watch(q, () => { if (!q.value.trim()) sort.value = 'relevance'; runSearch() }, { immediate: true })

// 只在筛选真的变化时回写 URL，避免初始渲染互相触发。
let syncing = false
watch([q, cat, tag, status, lang], () => {
  limit.value = 20
  if (syncing) return
  syncing = true
  const query: Record<string, string> = {}
  if (q.value.trim()) query.q = q.value.trim()
  if (cat.value) query.cat = cat.value
  if (tag.value) query.tag = tag.value
  if (status.value) query.status = status.value
  if (lang.value) query.lang = lang.value
  router.replace({ path: '/faq', query }).finally(() => { syncing = false })
})

function clearAll() {
  q.value = ''; cat.value = ''; tag.value = ''; status.value = ''; lang.value = ''
}
function pickCat(name: string) {
  cat.value = cat.value === name ? '' : name
  tag.value = ''
}
function pickTag(t: string) {
  tag.value = tag.value === t ? '' : t
  cat.value = ''
}
</script>

<template>
  <div class="page lib">
    <!-- 页头 -->
    <header class="lib-head">
      <div>
        <div class="lib-kicker">
          <span class="eyebrow">问题库</span>
          <span class="lib-total num">{{ filtered.length }}</span>
        </div>
        <h1 class="page-title">所有问题</h1>
        <p class="page-sub">按分类、状态、语言筛选；搜索会同时匹配问题和答案正文。</p>
      </div>
      <div class="head-actions">
        <RouterLink v-if="auth.canEdit" class="btn btn-accent" to="/faq/new"><Plus :size="15" /> 新建问题</RouterLink>
      </div>
    </header>

    <!-- 工具条 -->
    <div class="bar">
      <div class="bar-search">
        <Search :size="15" />
        <input v-model="q" class="bar-input" type="search" placeholder="搜索问题或答案里的关键词…" aria-label="搜索问题" />
        <button v-if="q" class="bar-clear" title="清空" @click="q = ''"><X :size="13" /></button>
      </div>

      <div class="seg status-seg">
        <button
          v-for="s in statusOptions" :key="s.v" class="seg-btn" :class="{ on: status === s.v }"
          @click="status = s.v"
        >{{ s.label }}</button>
      </div>

      <button class="btn btn-sm filter-toggle" :class="{ on: showFilters }" @click="showFilters = !showFilters">
        <SlidersHorizontal :size="14" /> 筛选
        <span v-if="activeFilters" class="filter-n num">{{ activeFilters }}</span>
      </button>

      <span class="spacer"></span>

      <label class="sort">
        <ArrowUpDown :size="14" />
        <select v-model="sort" class="sort-select" aria-label="排序">
          <option v-if="q.trim()" value="relevance">相关度</option>
          <option value="updated">最近更新</option>
          <option value="title">按问题标题</option>
          <option value="created">最新创建</option>
        </select>
      </label>
    </div>

    <div v-if="showFilters" class="filters">
      <label class="field">
        <span class="field-label">语言</span>
        <select v-model="lang" class="select">
          <option value="">全部语言</option>
          <option v-for="l in wb.languages" :key="l.code" :value="l.code">{{ l.name }}</option>
        </select>
      </label>
      <label class="field">
        <span class="field-label">标签</span>
        <select v-model="tag" class="select">
          <option value="">全部标签</option>
          <option v-for="t in tags" :key="t.tag" :value="t.tag">{{ t.tag }}（{{ t.count }}）</option>
        </select>
      </label>
      <label class="field">
        <span class="field-label">分类</span>
        <select v-model="cat" class="select">
          <option value="">全部分类</option>
          <option v-for="c in cats" :key="c.name" :value="c.name">{{ c.name }}（{{ c.count }}）</option>
        </select>
      </label>
      <button v-if="activeFilters" class="btn btn-sm btn-ghost" @click="clearAll">清除筛选</button>
    </div>

    <!-- 主体：分类 / 列表 / 动态 -->
    <div class="body">
      <aside class="rail">
        <div class="rail-head">
          <span class="eyebrow">分类</span>
          <span class="section-count">{{ cats.length }}</span>
        </div>
        <button class="rail-item" :class="{ on: !cat }" @click="cat = ''">
          <span class="rail-name">全部问题</span>
          <span class="rail-count num">{{ totalAll }}</span>
        </button>
        <button
          v-for="c in cats" :key="c.name" class="rail-item"
          :class="{ on: cat === c.name, dim: !c.count }"
          @click="pickCat(c.name)"
        >
          <span class="rail-name">{{ c.name }}</span>
          <span class="rail-count num">{{ c.count }}</span>
        </button>
      </aside>

      <section class="list">
        <!-- 已选条件 -->
        <div v-if="cat || tag || status || lang || q" class="active-bar">
          <span class="active-label">已筛选</span>
          <button v-if="q" class="active-chip" @click="q = ''">关键词：{{ q }} <X :size="11" /></button>
          <button v-if="cat" class="active-chip" @click="cat = ''">{{ cat }} <X :size="11" /></button>
          <button v-if="tag" class="active-chip" @click="tag = ''">#{{ tag }} <X :size="11" /></button>
          <button v-if="status" class="active-chip" @click="status = ''">
            {{ statusOptions.find(s => s.v === status)?.label }} <X :size="11" />
          </button>
          <button v-if="lang" class="active-chip" @click="lang = ''">{{ wb.langName(lang) }} <X :size="11" /></button>
          <button class="active-clear" @click="clearAll">全部清除</button>
        </div>

        <div v-if="shown.length" class="rows">
          <RouterLink v-for="it in shown" :key="it.id" class="row" :to="`/faq/${it.id}`">
            <div class="row-top">
              <StatusTag :status="statusOf(it)" />
              <h3 class="row-q">{{ titleOf(it) }}</h3>
              <ChevronRight :size="15" class="row-go" />
            </div>
            <p v-if="snippetOf(it)" class="row-ex" :class="{ 'row-ex-hit': searchState === 'done' && q.trim() }" v-html="safeSnippet(snippetOf(it))"></p>
            <div class="row-meta">
              <span class="meta-cat">{{ it.category }}</span>
              <span v-for="t in (it.tags || []).slice(0, 3)" :key="t" class="meta-tag">#{{ t }}</span>
              <span class="spacer"></span>
              <span class="meta-item"><Languages :size="11" /> {{ wb.languages.filter(l => (it.translations?.[l.code]?.q || '').trim()).length }}</span>
              <span class="meta-item"><Clock3 :size="11" /> {{ fmtDay(it.updatedAt) }}</span>
            </div>
          </RouterLink>
        </div>

        <div v-else class="empty">
          <Inbox :size="30" :stroke-width="1.4" />
          <div class="empty-title">没有匹配的问题</div>
          <div class="empty-desc">
            {{ q || cat || tag || status ? '换个关键词，或清除部分筛选条件再试。' : '问题库还是空的，先建立第一条问题。' }}
          </div>
          <div class="empty-actions">
            <button v-if="q || cat || tag || status" class="btn btn-sm" @click="clearAll">清除筛选</button>
            <RouterLink v-if="auth.canEdit" class="btn btn-sm btn-primary"
              :to="{ path: '/faq/new', query: q.trim() ? { q: q.trim() } : {} }">
              {{ q.trim() ? `把「${q.trim()}」记成问题` : '新建问题' }}
            </RouterLink>
          </div>
        </div>

        <div v-if="hasMore" class="more">
          <button class="btn btn-sm" @click="limit += 20">再看 20 条（还有 {{ filtered.length - shown.length }} 条）</button>
        </div>
      </section>

      <aside class="aside">
        <div class="aside-block">
          <div class="rail-head">
            <span class="eyebrow">本周</span>
          </div>
          <div class="week-num num">{{ weekNew }}</div>
          <div class="week-label">条问题有更新</div>
          <RouterLink class="aside-link" to="/recent-changes">查看更新记录 <ChevronRight :size="12" /></RouterLink>
        </div>

        <div class="aside-block">
          <div class="rail-head">
            <span class="eyebrow">热门标签</span>
          </div>
          <div class="tag-cloud">
            <button v-for="t in tags.slice(0, 10)" :key="t.tag" class="chip chip-sm" :class="{ on: tag === t.tag }" @click="pickTag(t.tag)">
              {{ t.tag }}<span class="chip-n num">{{ t.count }}</span>
            </button>
          </div>
        </div>
      </aside>
    </div>
  </div>
</template>

<style scoped>
.lib { padding-top: 28px; }

/* 页头 */
.lib-head { display: flex; align-items: flex-end; justify-content: space-between; gap: 20px; padding-bottom: 22px; }
.lib-kicker { display: flex; align-items: center; gap: 10px; margin-bottom: 10px; }
.lib-total {
  font-size: 11px; padding: 2px 8px; border-radius: 999px;
  background: var(--accent-soft); color: var(--accent); font-weight: 600;
}
.head-actions { flex: none; }

/* 工具条 */
.bar {
  display: flex; align-items: center; gap: 10px;
  padding: 10px 0 14px;
  border-top: 1px solid var(--border-strong);
  border-bottom: 1px solid var(--border);
}
.bar-search {
  display: flex; align-items: center; gap: 8px;
  height: var(--control-h); padding: 0 10px;
  border: 1px solid var(--border-strong); border-radius: var(--radius-sm);
  background: var(--surface); color: var(--text-tertiary);
  min-width: 260px; flex: 1; max-width: 420px;
  transition: border-color var(--dur) var(--ease), box-shadow var(--dur) var(--ease);
}
.bar-search:focus-within { border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-soft); }
.bar-input { flex: 1; min-width: 0; height: 100%; border: 0; outline: none; background: transparent; font-size: var(--fs-base); color: var(--text); }
.bar-clear { border: 0; background: transparent; color: var(--text-tertiary); cursor: pointer; display: flex; }
.filter-toggle.on { border-color: var(--accent); color: var(--accent); }
.filter-n {
  min-width: 16px; height: 16px; padding: 0 4px; border-radius: 8px;
  background: var(--accent); color: #fff; font-size: 9.5px;
  display: inline-flex; align-items: center; justify-content: center;
}
.sort { display: flex; align-items: center; gap: 6px; color: var(--text-tertiary); }
.sort-select {
  height: var(--control-h-sm); padding: 0 24px 0 8px;
  border: 1px solid var(--border); border-radius: var(--radius-sm);
  background: var(--surface) url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='11' height='11' viewBox='0 0 24 24' fill='none' stroke='%235C626B' stroke-width='2'%3E%3Cpath d='M6 9l6 6 6-6'/%3E%3C/svg%3E") no-repeat right 8px center;
  appearance: none; font-size: var(--fs-sm); color: var(--text-secondary); cursor: pointer;
}

.filters {
  display: flex; align-items: flex-end; gap: 14px; flex-wrap: wrap;
  padding: 14px 0; border-bottom: 1px solid var(--border);
}
.field { display: flex; flex-direction: column; gap: 5px; }
.field-label { font-size: var(--fs-xs); color: var(--text-tertiary); }
.field .select { height: var(--control-h-sm); min-height: 28px; font-size: var(--fs-sm); width: auto; min-width: 140px; }

/* 主体 */
.body { display: grid; grid-template-columns: 200px minmax(0, 1fr) 240px; gap: 36px; padding-top: 24px; }

/* 分类栏 */
.rail { position: sticky; top: 8px; align-self: start; display: flex; flex-direction: column; gap: 1px; max-height: calc(100vh - 140px); overflow: auto; }
.rail-head { display: flex; align-items: center; justify-content: space-between; padding: 0 0 8px; }
.rail-item {
  display: flex; align-items: center; gap: 8px;
  height: 34px; padding: 0 8px; border: 0; border-radius: var(--radius-xs);
  background: transparent; color: var(--text-secondary); font-size: var(--fs-base);
  cursor: pointer; text-align: left;
}
.rail-item:hover { background: var(--surface-hover); color: var(--text); }
.rail-item.on { background: var(--accent-soft); color: var(--accent); font-weight: 600; }
.rail-item.dim { color: var(--text-tertiary); }
.rail-name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.rail-count { font-size: var(--fs-xs); color: var(--text-tertiary); }

/* 列表 */
.list { min-width: 0; }
.active-bar {
  display: flex; align-items: center; gap: 7px; flex-wrap: wrap;
  padding: 0 0 14px;
}
.active-label { font-size: var(--fs-xs); color: var(--text-tertiary); }
.active-chip {
  display: inline-flex; align-items: center; gap: 5px; height: 24px; padding: 0 8px;
  border: 1px solid var(--accent-border); border-radius: 999px;
  background: var(--accent-soft); color: var(--accent); font-size: var(--fs-xs);
  cursor: pointer; max-width: 260px; overflow: hidden; white-space: nowrap;
}
.active-clear { border: 0; background: transparent; color: var(--text-tertiary); font-size: var(--fs-xs); cursor: pointer; text-decoration: underline; }

.rows { border-top: 1px solid var(--border-strong); }
.row {
  display: block; padding: 16px 12px 15px 0;
  border-bottom: 1px solid var(--border);
  color: var(--text);
  transition: background var(--dur) var(--ease);
}
.row:hover { background: var(--surface-sub); }
.row-top { display: flex; align-items: center; gap: 10px; }
.row-q {
  flex: 1; min-width: 0; font-size: var(--fs-md); font-weight: 600;
  line-height: 1.5; letter-spacing: -.01em;
}
.row:hover .row-q { color: var(--accent); }
.row-go { flex: none; color: var(--text-tertiary); opacity: 0; transition: opacity var(--dur) var(--ease); }
.row:hover .row-go { opacity: 1; }
.row-ex { margin-top: 5px; font-size: var(--fs-sm); color: var(--text-secondary); line-height: 1.65; }
.row-ex :deep(mark) { background: var(--warning-soft); color: var(--text); padding: 0 2px; border-radius: 2px; }
.row-meta {
  display: flex; align-items: center; gap: 9px; flex-wrap: wrap;
  margin-top: 9px; font-size: var(--fs-xs); color: var(--text-tertiary);
}
.meta-cat { color: var(--text-secondary); font-weight: 500; }
.meta-tag { color: var(--text-tertiary); }
.meta-item { display: inline-flex; align-items: center; gap: 3px; }

.empty { padding: 64px 20px; }
.empty-actions { display: flex; gap: 8px; margin-top: 16px; }
.more { display: flex; justify-content: center; padding: 20px 0; }

/* 右侧 */
.aside { position: sticky; top: 8px; align-self: start; display: flex; flex-direction: column; gap: 28px; }
.aside-block { padding-bottom: 22px; border-bottom: 1px solid var(--border); }
.aside-block:last-child { border-bottom: 0; }
.week-num { font-size: 32px; font-weight: 600; line-height: 1; letter-spacing: -.03em; margin-top: 4px; }
.week-label { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 5px; }
.aside-link {
  display: inline-flex; align-items: center; gap: 4px; margin-top: 10px;
  font-size: var(--fs-sm); color: var(--text-secondary);
}
.aside-link:hover { color: var(--accent); }
.tag-cloud { display: flex; flex-wrap: wrap; gap: 7px; }
.chip-sm { height: 24px; padding: 0 9px; font-size: var(--fs-xs); border-radius: 999px; }
.chip.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
.chip-n { font-family: var(--font-mono); font-size: 9.5px; color: var(--text-tertiary); margin-left: 2px; }

@media (max-width: 1240px) {
  .body { grid-template-columns: 180px minmax(0, 1fr); }
  .aside { display: none; }
}
@media (max-width: 900px) {
  .body { grid-template-columns: 1fr; gap: 18px; }
  .rail {
    position: static; flex-direction: row; gap: 6px; overflow-x: auto;
    max-height: none; padding-bottom: 4px;
  }
  .rail-head { display: none; }
  .rail-item { flex: none; height: 30px; border: 1px solid var(--border); border-radius: 999px; padding: 0 12px; font-size: var(--fs-sm); }
  .rail-count { margin-left: 2px; }
  .bar { flex-wrap: wrap; }
  .bar-search { min-width: 100%; order: -1; }
  .status-seg { display: none; }
  .lib-head { flex-direction: column; align-items: flex-start; }
  .sort { margin-left: auto; }
}
</style>
