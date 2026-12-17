<script setup lang="ts">
// 首页 = 一个搜索框 + 分类索引 + 最新解决的问题。
// 不做仪表盘式的指标堆叠：用户来这里只为一件事——找到那个问题的答案。
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { Search, ArrowRight, ArrowUpRight, Plus, Clock3, Tag } from 'lucide-vue-next'
import { useWorkbenchStore, type Item } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import StatusTag from '@/components/ui/StatusTag.vue'
import { categoryCounts, excerpt, fmtDay, isFresh, statusMeta, topTags } from '@/services/faq'

const router = useRouter()
const wb = useWorkbenchStore()
const auth = useAuthStore()

const kw = ref('')
const master = computed(() => wb.master)
const items = computed(() => wb.items.filter(it => (it.translations?.[master.value]?.q || '').trim()))

const counts = computed(() => categoryCounts(wb.items, master.value, master.value))

const cats = computed(() => {
  const declared = wb.categories.length ? wb.categories : [...counts.value.keys()]
  return declared
    .map(name => ({ name, count: counts.value.get(name) || 0 }))
    .sort((a, b) => b.count - a.count)
})

const total = computed(() => items.value.length)
const catCount = computed(() => cats.value.filter(c => c.count > 0).length)
const weekUpdated = computed(() => items.value.filter(it => isFresh(it.updatedAt, 7)).length)
const pending = computed(() => items.value.filter(it => ['draft', 'review'].includes(wb.trOf(it).status)).length)

const stats = computed(() => [
  { value: total.value, label: '问题总数', to: '/faq' },
  { value: catCount.value, label: '问题分类', to: '/knowledge/categories' },
  { value: weekUpdated.value, label: '本周更新', to: '/recent-changes' },
  { value: pending.value, label: '待完善', to: '/maintain' },
])

const solved = computed(() => items.value
  .filter(it => ['synced', 'published'].includes(wb.trOf(it).status))
  .sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || ''))
  .slice(0, 6))

const needsWork = computed(() => items.value
  .filter(it => ['draft', 'review'].includes(wb.trOf(it).status))
  .sort((a, b) => (b.updatedAt || '').localeCompare(a.updatedAt || ''))
  .slice(0, 4))

const tags = computed(() => topTags(wb.items, 12))
const hot = computed(() => {
  const t = tags.value.slice(0, 4).map(x => x.tag)
  return t.length >= 3 ? t : ['工单下达', '条码异常', '数据导入', '品检']
})

function search(term?: string) {
  const q = (term ?? kw.value).trim()
  router.push({ path: '/faq', query: q ? { q } : {} })
}
function trunc(s: string, n = 74) { return s.length > n ? s.slice(0, n) + '…' : s }
function catCountOf(name: string) { return counts.value.get(name) || 0 }
function excerptOf(it: Item) { return excerpt(it, master.value) }
</script>

<template>
  <div class="page home">
    <!-- 搜索区 -->
    <section class="hero">
      <div class="hero-kicker">
        <span class="kicker-bar"></span>
        <span class="eyebrow">MOM · 制造运营管理系统</span>
      </div>
      <h1 class="hero-title">遇到问题，先在这里搜一下</h1>
      <p class="hero-sub">
        工单、条码、品检、仓库、基础资料——一线遇到过的坑和解决办法，都攒在这里。
      </p>

      <form class="search" role="search" @submit.prevent="search()">
        <Search :size="19" class="search-icon" />
        <input
          v-model="kw" class="search-input" type="search"
          placeholder="输入问题、关键词或错误提示，例如：工单下达后没有生成条码"
          aria-label="搜索问题"
        />
        <button class="btn btn-primary search-btn" type="submit">搜索</button>
      </form>

      <div class="hot">
        <span class="hot-label eyebrow">常见</span>
        <button v-for="t in hot" :key="t" class="chip" @click="search(t)">{{ t }}</button>
      </div>
    </section>

    <!-- 台账式统计 -->
    <section class="ledger" aria-label="知识库概况">
      <RouterLink v-for="s in stats" :key="s.label" :to="s.to" class="ledger-cell">
        <span class="ledger-num num">{{ s.value }}</span>
        <span class="ledger-label">{{ s.label }}</span>
      </RouterLink>
    </section>

    <!-- 分类索引 -->
    <section class="block">
      <div class="section-head">
        <h2 class="section-title">按分类查找</h2>
        <span class="section-count">{{ catCount }} / {{ cats.length }}</span>
        <span class="spacer"></span>
        <RouterLink class="link-quiet" to="/faq">浏览全部问题 <ArrowRight :size="13" /></RouterLink>
      </div>
      <div class="cat-grid">
        <RouterLink
          v-for="(c, i) in cats" :key="c.name"
          class="cat-cell" :class="{ empty: !c.count }"
          :to="{ path: '/faq', query: { cat: c.name } }"
        >
          <span class="cat-idx num">{{ String(i + 1).padStart(2, '0') }}</span>
          <span class="cat-name">{{ c.name }}</span>
          <span class="cat-count num">{{ c.count }}</span>
        </RouterLink>
      </div>
    </section>

    <div class="cols">
      <!-- 最新解决 -->
      <section class="col-main">
        <div class="section-head">
          <h2 class="section-title">最新解决的问题</h2>
          <span class="spacer"></span>
          <RouterLink class="link-quiet" to="/recent-changes">最近更新 <ArrowRight :size="13" /></RouterLink>
        </div>

        <div v-if="solved.length" class="rows">
          <RouterLink v-for="it in solved" :key="it.id" class="row" :to="`/faq/${it.id}`">
            <span class="row-state">
              <StatusTag :status="wb.trOf(it).status" />
            </span>
            <span class="row-body">
              <span class="row-q">{{ wb.titleOf(it, master) }}</span>
              <span class="row-ex">{{ excerptOf(it) }}</span>
              <span class="row-meta">
                <span>{{ it.category }}</span>
                <span class="meta-sep">·</span>
                <Clock3 :size="11" />
                <span>{{ fmtDay(it.updatedAt) }}</span>
              </span>
            </span>
            <ArrowUpRight :size="15" class="row-go" />
          </RouterLink>
        </div>
        <div v-else class="empty card">
          <div class="empty-title">还没有标记为「已解决」的问题</div>
          <div class="empty-desc">答案确认可用后，把状态改成「已发布」，它就会出现在这里。</div>
        </div>
      </section>

      <!-- 侧栏：待完善 + 标签 -->
      <aside class="col-side">
        <section class="side-block">
          <div class="section-head">
            <h2 class="section-title">需要补充</h2>
            <span class="section-count">{{ pending }}</span>
          </div>
          <div v-if="needsWork.length" class="mini-list">
            <RouterLink v-for="it in needsWork" :key="it.id" class="mini-row" :to="`/faq/${it.id}`">
              <span class="mini-dot" :class="wb.trOf(it).status"></span>
              <span class="mini-text">
                <span class="mini-q">{{ trunc(wb.titleOf(it, master), 30) }}</span>
                <span class="mini-sub">{{ statusMeta(wb.trOf(it).status).label }} · {{ fmtDay(it.updatedAt) }}</span>
              </span>
            </RouterLink>
          </div>
          <p v-else class="side-empty">没有待完善的问题。</p>
        </section>

        <section class="side-block">
          <div class="section-head">
            <h2 class="section-title">常用标签</h2>
            <Tag :size="13" class="side-icon" />
          </div>
          <div v-if="tags.length" class="tag-cloud">
            <RouterLink
              v-for="t in tags" :key="t.tag" class="chip chip-sm"
              :to="{ path: '/faq', query: { tag: t.tag } }"
            >
              {{ t.tag }}<span class="chip-n num">{{ t.count }}</span>
            </RouterLink>
          </div>
          <p v-else class="side-empty">还没有标签。</p>
        </section>
      </aside>
    </div>

    <!-- 兜底：找不到就提问 -->
    <section class="foot-cta">
      <div>
        <div class="foot-title">没找到答案？</div>
        <div class="foot-sub">把问题写下来，会有人补上答案——下一个遇到同样问题的人就不用再摸索。</div>
      </div>
      <RouterLink v-if="auth.canEdit" class="btn btn-accent" to="/faq/new"><Plus :size="15" /> 提交一个问题</RouterLink>
      <span v-else class="eyebrow">只读账号 · 可联系管理员补充</span>
    </section>
  </div>
</template>

<style scoped>
.home { padding-top: 40px; }

/* ---------- Hero ---------- */
.hero { max-width: 860px; }
.hero-kicker { display: flex; align-items: center; gap: 10px; margin-bottom: 18px; }
.kicker-bar { width: 22px; height: 3px; background: var(--accent); flex: none; }
.hero-title {
  font-size: clamp(30px, 4vw, var(--fs-4xl));
  line-height: 1.16; font-weight: 700; letter-spacing: -.035em;
  text-wrap: balance;
}
.hero-sub {
  margin-top: 14px; max-width: 620px;
  font-size: var(--fs-md); line-height: 1.75; color: var(--text-secondary);
}

.search {
  display: flex; align-items: center; gap: 12px;
  height: var(--control-h-xl); margin-top: 28px; padding: 0 6px 0 18px;
  background: var(--surface); border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  transition: border-color var(--dur) var(--ease), box-shadow var(--dur) var(--ease);
}
.search:focus-within { border-color: var(--accent); box-shadow: 0 0 0 4px var(--accent-soft); }
.search-icon { color: var(--text-tertiary); flex: none; }
.search-input {
  flex: 1; min-width: 0; height: 100%;
  border: 0; outline: none; background: transparent;
  font-size: var(--fs-md); color: var(--text);
}
.search-input::placeholder { color: var(--text-tertiary); }
.search-btn { height: 44px; padding: 0 24px; flex: none; }

.hot { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; margin-top: 14px; }
.hot-label { margin-right: 2px; }

/* ---------- 台账 ---------- */
.ledger {
  display: grid; grid-template-columns: repeat(4, 1fr);
  margin: 44px 0 48px;
  border-top: 1px solid var(--border-strong);
  border-bottom: 1px solid var(--border);
}
.ledger-cell {
  display: flex; flex-direction: column; gap: 6px;
  padding: 20px 0 18px 20px;
  border-left: 1px solid var(--border);
  color: var(--text);
  transition: background var(--dur) var(--ease);
}
.ledger-cell:first-child { border-left: 0; padding-left: 0; }
.ledger-cell:hover { background: var(--surface-sub); color: var(--accent); }
.ledger-num { font-size: 34px; font-weight: 600; line-height: 1; letter-spacing: -.03em; }
.ledger-label { font-size: var(--fs-sm); color: var(--text-secondary); }

/* ---------- 通用块 ---------- */
.block { margin-bottom: 52px; }
.link-quiet {
  display: inline-flex; align-items: center; gap: 5px;
  font-size: var(--fs-sm); color: var(--text-secondary);
}
.link-quiet:hover { color: var(--accent); }

.cat-grid {
  display: grid; grid-template-columns: repeat(4, 1fr);
  border-top: 1px solid var(--border);
}
.cat-cell {
  display: flex; align-items: baseline; gap: 10px;
  padding: 15px 16px 15px 0;
  border-bottom: 1px solid var(--border);
  color: var(--text);
  transition: color var(--dur) var(--ease), background var(--dur) var(--ease);
}
.cat-cell:hover { color: var(--accent); background: var(--surface-sub); }
.cat-cell.empty { color: var(--text-tertiary); }
.cat-idx { font-size: 10.5px; color: var(--text-tertiary); flex: none; }
.cat-name { flex: 1; font-size: var(--fs-base); font-weight: 500; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cat-count { font-size: var(--fs-sm); color: var(--text-tertiary); }

/* ---------- 两列 ---------- */
.cols { display: grid; grid-template-columns: minmax(0, 1fr) 300px; gap: 48px; }

.rows { border-top: 1px solid var(--border-strong); }
.row {
  display: flex; align-items: flex-start; gap: 14px;
  padding: 16px 10px 16px 0;
  border-bottom: 1px solid var(--border);
  color: var(--text);
  transition: background var(--dur) var(--ease);
}
.row:hover { background: var(--surface-sub); }
.row:hover .row-q { color: var(--accent); }
.row-state { flex: none; padding-top: 2px; width: 66px; }
.row-body { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 4px; }
.row-q { font-size: var(--fs-md); font-weight: 600; line-height: 1.5; letter-spacing: -.01em; }
.row-ex { font-size: var(--fs-sm); color: var(--text-secondary); line-height: 1.6; }
.row-meta {
  display: flex; align-items: center; gap: 6px;
  font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 2px;
}
.meta-sep { color: var(--border-strong); }
.row-go { flex: none; margin-top: 4px; color: var(--text-tertiary); opacity: 0; transition: opacity var(--dur) var(--ease); }
.row:hover .row-go { opacity: 1; color: var(--accent); }

/* 侧栏 */
.col-side { display: flex; flex-direction: column; gap: 34px; }
.side-block { min-width: 0; }
.side-icon { color: var(--text-tertiary); }
.mini-list { border-top: 1px solid var(--border); }
.mini-row {
  display: flex; align-items: flex-start; gap: 9px;
  padding: 11px 0; border-bottom: 1px solid var(--border);
  color: var(--text);
}
.mini-row:hover .mini-q { color: var(--accent); }
.mini-dot { width: 6px; height: 6px; margin-top: 7px; border-radius: 50%; flex: none; background: var(--text-tertiary); }
.mini-dot.review { background: var(--warning); }
.mini-dot.draft { background: var(--border-strong); }
.mini-text { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.mini-q { font-size: var(--fs-base); font-weight: 500; line-height: 1.5; }
.mini-sub { font-size: var(--fs-xs); color: var(--text-tertiary); }
.side-empty { font-size: var(--fs-sm); color: var(--text-tertiary); padding: 8px 0; }

.tag-cloud { display: flex; flex-wrap: wrap; gap: 8px; }
.chip-sm { height: 24px; padding: 0 9px; font-size: var(--fs-xs); }
.chip-n { font-family: var(--font-mono); font-size: 9.5px; color: var(--text-tertiary); margin-left: 2px; }

/* 底部 CTA */
.foot-cta {
  display: flex; align-items: center; justify-content: space-between; gap: 24px;
  margin-top: 56px; padding: 22px 24px;
  border: 1px solid var(--border-strong); border-left: 3px solid var(--accent);
  background: var(--surface);
}
.foot-title { font-size: var(--fs-md); font-weight: 650; }
.foot-sub { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 3px; }

@media (max-width: 1100px) {
  .cols { grid-template-columns: 1fr; gap: 40px; }
  .cat-grid { grid-template-columns: repeat(3, 1fr); }
}
@media (max-width: 760px) {
  .home { padding-top: 24px; }
  .ledger { grid-template-columns: repeat(2, 1fr); margin: 30px 0 36px; }
  .ledger-cell:nth-child(3) { border-left: 0; padding-left: 0; }
  .ledger-cell:nth-child(-n+2) { border-bottom: 1px solid var(--border); }
  .cat-grid { grid-template-columns: repeat(2, 1fr); }
  .search { height: auto; padding: 6px 6px 6px 14px; flex-wrap: wrap; }
  .search-input { height: 42px; font-size: var(--fs-base); }
  .search-btn { width: 100%; }
  .search-icon { display: none; }
  .foot-cta { flex-direction: column; align-items: flex-start; }
  .row-state { width: auto; }
  .row { flex-wrap: wrap; }
}
</style>
