<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  Languages, Search, Copy, CheckCircle2, CircleDashed, AlertTriangle,
  Columns3, Pencil, Filter, X, ArrowRightLeft, Sparkles, Check,
} from 'lucide-vue-next'
import { useWorkbenchStore, type Item } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import Modal from '@/components/ui/Modal.vue'
import { toast } from '@/components/ui/toast'

const router = useRouter()
const wb = useWorkbenchStore()
const auth = useAuthStore()

const q = ref('')
const filter = ref<'all' | 'untranslated' | 'partial' | 'review'>('all')
const viewMode = ref<'table' | 'compare'>('table')
const editTarget = ref<{ item: Item; lang: string } | null>(null)
const editQ = ref('')
const editA = ref('')
const copyFrom = ref('')
const confirmCopy = ref(false)

const master = computed(() => wb.master)
const targetLangs = computed(() => wb.languages.filter(l => l.code !== master.value))

type LangState = 'done' | 'partial' | 'missing' | 'review'
function langState(it: Item, code: string): LangState {
  const tr = it.translations?.[code]
  if (!tr || !(tr.q || '').trim()) return 'missing'
  if (tr.status === 'review' || tr.status === 'pending') return 'review'
  if (!(tr.a || '').trim()) return 'partial'
  return 'done'
}

function matchedLangs(it: Item) {
  return wb.languages.filter(l => langState(it, l.code) !== 'missing').length
}

const rows = computed(() => {
  let list = [...wb.items]
  if (q.value) list = list.filter(it => wb.titleOf(it).toLowerCase().includes(q.value.toLowerCase()))
  if (filter.value === 'untranslated') list = list.filter(it => targetLangs.value.some(l => langState(it, l.code) === 'missing'))
  else if (filter.value === 'review') list = list.filter(it => wb.languages.some(l => langState(it, l.code) === 'review'))
  else if (filter.value === 'partial') list = list.filter(it => wb.languages.some(l => langState(it, l.code) === 'partial'))
  return list
})

const coverage = computed(() => {
  const total = wb.items.length * wb.languages.length
  const done = wb.items.reduce((n, it) => n + wb.languages.filter(l => langState(it, l.code) === 'done').length, 0)
  return total ? Math.round(done / total * 100) : 0
})

function stateIcon(st: LangState) {
  return st === 'done' ? CheckCircle2 : st === 'review' ? AlertTriangle : st === 'partial' ? CircleDashed : null
}
function stateColor(st: LangState) {
  return st === 'done' ? 'var(--success)' : st === 'review' ? 'var(--warning)' : st === 'partial' ? 'var(--accent)' : 'var(--text-tertiary)'
}

function openEdit(it: Item, code: string) {
  if (!auth.canEdit) return toast('只读权限', 'warning')
  const tr = it.translations[code] || { q: '', a: '', qImages: [], status: 'draft' }
  editTarget.value = { item: it, lang: code }
  editQ.value = tr.q || ''
  editA.value = tr.a || ''
}
async function saveEdit() {
  if (!editTarget.value) return
  const { item, lang } = editTarget.value
  if (!item.translations[lang]) item.translations[lang] = { q: '', a: '', qImages: [], status: 'draft' }
  item.translations[lang].q = editQ.value.trim()
  item.translations[lang].a = editA.value
  if (!item.translations[lang].q) item.translations[lang].status = 'draft'
  wb.touch(item)
  editTarget.value = null
  const r = await wb.save()
  toast(r === 'ok' ? '已保存译文' : '保存失败', r === 'ok' ? 'success' : 'error')
}

function startCopy(it: Item, lang: string) {
  copyFrom.value = `${it.id}|${lang}`
  confirmCopy.value = true
}
async function doCopy() {
  const [id, lang] = copyFrom.value.split('|')
  const it = wb.items.find(i => i.id === id)
  if (!it) return
  const src = it.translations[master.value]
  const dstLang = wb.langName(lang)
  if (it.translations[lang]?.q?.trim() && !confirm(`「${dstLang}」已有译文，复制会覆盖，确定继续？`)) return
  it.translations[lang] = {
    q: src.q || '', a: src.a || '', qImages: [], status: 'draft',
  }
  wb.touch(it)
  confirmCopy.value = false
  const r = await wb.save()
  toast(r === 'ok' ? `已从主语言复制到${dstLang}（状态重置为草稿）` : '保存失败', r === 'ok' ? 'success' : 'error')
}

function openEditor(it: Item, lang: string) {
  wb.visit(it.id)
  router.push({ path: '/content/editor', query: { id: it.id, lang } })
}
</script>

<template>
  <div class="lang-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><Languages :size="22" /> 多语言管理</h1>
        <p class="page-sub">对照维护各语种译文，主语言为{{ wb.langName(master) }}。原文修改后请复核对应译文。</p>
      </div>
      <div class="head-actions">
        <div class="search-box"><Search :size="15" /><input v-model="q" placeholder="搜索条目…" /><button v-if="q" class="icon-btn sm" @click="q = ''"><X :size="13" /></button></div>
        <div class="mode-switch">
          <button :class="{ on: viewMode === 'table' }" @click="viewMode = 'table'"><Columns3 :size="14" /> 对照表</button>
          <button :class="{ on: viewMode === 'compare' }" @click="viewMode = 'compare'"><ArrowRightLeft :size="14" /> 详情对照</button>
        </div>
      </div>
    </div>

    <!-- 覆盖率概览 -->
    <div class="coverage card">
      <div class="cov-left">
        <div class="cov-title">翻译覆盖率</div>
        <div class="cov-bar"><div class="cov-fill" :style="{ width: coverage + '%' }"></div></div>
      </div>
      <div class="cov-num">{{ coverage }}%</div>
      <div class="cov-langs">
        <div v-for="l in wb.languages" :key="l.code" class="cov-lang">
          <span class="ldot" :class="{ filled: wb.items.some(i => (i.translations[l.code]?.q || '').trim()) }"></span>
          {{ l.name }}
          <strong>{{ wb.items.filter(i => langState(i, l.code) === 'done').length }}/{{ wb.items.length }}</strong>
        </div>
      </div>
    </div>

    <!-- 筛选 -->
    <div class="filter-bar">
      <Filter :size="15" />
      <button :class="{ on: filter === 'all' }" @click="filter = 'all'">全部</button>
      <button :class="{ on: filter === 'untranslated' }" @click="filter = 'untranslated'">未翻译</button>
      <button :class="{ on: filter === 'partial' }" @click="filter = 'partial'">待补全</button>
      <button :class="{ on: filter === 'review' }" @click="filter = 'review'">待复核</button>
      <span class="spacer"></span>
      <span class="row-count">{{ rows.length }} 条</span>
    </div>

    <!-- 对照表 -->
    <div v-if="viewMode === 'table'" class="card table-wrap">
      <table class="table lang-table">
        <thead>
          <tr>
            <th style="min-width: 200px">问题（主语言）</th>
            <th v-for="l in wb.languages" :key="l.code" style="min-width: 120px">
              {{ l.name }} <span v-if="l.code === master" class="master-badge">主</span>
            </th>
            <th style="width: 90px">完成度</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="it in rows" :key="it.id">
            <td>
              <div class="q-cell" :title="wb.titleOf(it)">{{ wb.titleOf(it) }}</div>
              <div class="cat-cell">{{ it.category }}</div>
            </td>
            <td v-for="l in wb.languages" :key="l.code">
              <button class="lang-cell" :class="`st-${langState(it, l.code)}`" @click="openEdit(it, l.code)">
                <component v-if="stateIcon(langState(it, l.code))" :is="stateIcon(langState(it, l.code))" :size="13" :style="{ color: stateColor(langState(it, l.code)) }" />
                <span v-else class="empty-dot"></span>
                <span class="lang-cell-text">{{ (it.translations[l.code]?.q || '').trim() || '未翻译' }}</span>
                <span v-if="l.code !== master && auth.canEdit" class="cell-actions">
                  <span title="从主语言复制" @click.stop="startCopy(it, l.code)"><Copy :size="12" /></span>
                </span>
              </button>
            </td>
            <td><span class="done-count">{{ matchedLangs(it) }}/{{ wb.languages.length }}</span></td>
          </tr>
        </tbody>
      </table>
      <div v-if="!rows.length" class="empty"><div class="empty-title">没有匹配的条目</div></div>
    </div>

    <!-- 详情对照 -->
    <div v-else class="compare-list">
      <div v-for="it in rows" :key="it.id" class="card compare-card">
        <div class="compare-head">
          <strong>{{ wb.titleOf(it) }}</strong>
          <span class="cat-chip">{{ it.category }}</span>
          <span class="spacer"></span>
          <span class="done-count">{{ matchedLangs(it) }}/{{ wb.languages.length }} 语种</span>
        </div>
        <div class="compare-grid">
          <div v-for="l in wb.languages" :key="l.code" class="compare-cell">
            <div class="compare-lang">
              <span class="ldot" :class="{ filled: (it.translations[l.code]?.q || '').trim() }"></span>
              {{ l.name }}<span v-if="l.code === master" class="master-badge">主</span>
              <span class="spacer"></span>
              <span class="st-text" :style="{ color: stateColor(langState(it, l.code)) }">{{ { done: '已完成', partial: '待补全', missing: '未翻译', review: '待复核' }[langState(it, l.code)] }}</span>
            </div>
            <div class="compare-q">{{ (it.translations[l.code]?.q || '').trim() || '（无标题）' }}</div>
            <div class="compare-a">{{ (it.translations[l.code]?.a || '').replace(/[#*`>\-]/g, '').slice(0, 120) || '（无回答）' }}</div>
            <div class="compare-actions">
              <button class="btn btn-sm" @click="openEdit(it, l.code)"><Pencil :size="12" /> 编辑</button>
              <button class="btn btn-sm" @click="openEditor(it, l.code)"><Sparkles :size="12" /> 展开</button>
              <button v-if="l.code !== master && auth.canEdit" class="btn btn-sm" title="从主语言复制" @click="startCopy(it, l.code)"><Copy :size="12" /></button>
            </div>
          </div>
        </div>
      </div>
      <div v-if="!rows.length" class="empty"><div class="empty-title">没有匹配的条目</div></div>
    </div>

    <!-- 编辑译文 -->
    <Modal :open="!!editTarget" :title="`编辑${editTarget ? wb.langName(editTarget.lang) : ''}译文`" wide @close="editTarget = null">
      <template v-if="editTarget">
        <label class="field"><span>问题标题</span><input v-model="editQ" class="input" placeholder="输入译文标题" /></label>
        <label class="field" style="margin-top:14px"><span>回答内容（Markdown）</span><textarea v-model="editA" class="textarea" style="min-height:220px" placeholder="输入译文回答"></textarea></label>
        <div class="edit-note"><AlertTriangle :size="14" /> 译文修改会保存为该语种的草稿状态，请按流程复核后再发布。</div>
      </template>
      <template #footer><span class="spacer"></span><button class="btn" @click="editTarget = null">取消</button><button class="btn btn-primary" @click="saveEdit"><Check :size="15" /> 保存译文</button></template>
    </Modal>
  </div>
</template>

<style scoped>
.lang-page { padding: 26px 32px; max-width: 1500px; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 18px; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; }
.page-title svg { color: var(--accent); }
.page-sub { color: var(--text-secondary); margin-top: 5px; }
.head-actions { display: flex; gap: 10px; align-items: center; }
.search-box { display: flex; align-items: center; gap: 7px; height: var(--control-h); padding: 0 10px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); color: var(--text-tertiary); }
.search-box input { border: none; outline: none; background: transparent; width: 170px; }
.icon-btn.sm { width: 20px; height: 20px; }
.mode-switch { display: flex; padding: 2px; background: var(--surface-sub); border: 1px solid var(--border); border-radius: var(--radius-sm); }
.mode-switch button { display: inline-flex; align-items: center; gap: 5px; height: 28px; padding: 0 10px; border: none; border-radius: 4px; background: transparent; color: var(--text-secondary); font-size: var(--fs-sm); cursor: pointer; }
.mode-switch button.on { background: var(--surface); color: var(--accent); font-weight: 600; box-shadow: var(--shadow-sm); }
.coverage { display: flex; align-items: center; gap: 24px; padding: 16px 20px; margin-bottom: 16px; }
.cov-left { flex: 1; min-width: 160px; }
.cov-title { font-size: var(--fs-sm); color: var(--text-secondary); margin-bottom: 8px; }
.cov-bar { height: 8px; background: var(--surface-hover); border-radius: 4px; overflow: hidden; }
.cov-fill { height: 100%; background: var(--accent); border-radius: 4px; transition: width .3s; }
.cov-num { font-size: var(--fs-2xl); font-weight: 600; color: var(--accent); }
.cov-langs { display: flex; flex-direction: column; gap: 5px; }
.cov-lang { display: flex; align-items: center; gap: 8px; font-size: var(--fs-sm); color: var(--text-secondary); }
.cov-lang strong { color: var(--text); min-width: 42px; text-align: right; }
.ldot { width: 7px; height: 7px; border-radius: 50%; background: var(--border-strong); flex: none; }
.ldot.filled { background: var(--success); }
.filter-bar { display: flex; align-items: center; gap: 6px; margin-bottom: 12px; color: var(--text-tertiary); }
.filter-bar button { height: 28px; padding: 0 11px; border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--surface); color: var(--text-secondary); font-size: var(--fs-sm); cursor: pointer; }
.filter-bar button.on { background: var(--accent-soft); border-color: var(--accent-border); color: var(--accent); font-weight: 600; }
.row-count { font-size: var(--fs-sm); color: var(--text-tertiary); }
.table-wrap { overflow: auto; }
.lang-table th { position: sticky; top: 0; z-index: 2; }
.master-badge { display: inline-flex; padding: 0 5px; border-radius: 3px; background: var(--accent-soft); color: var(--accent); font-size: 10px; font-weight: 600; }
.q-cell { font-weight: 600; max-width: 260px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cat-cell { font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 2px; }
.lang-cell { display: flex; align-items: center; gap: 5px; width: 100%; padding: 6px 8px; border: 1px solid transparent; border-radius: var(--radius-sm); background: transparent; cursor: pointer; text-align: left; font-size: var(--fs-sm); }
.lang-cell:hover { border-color: var(--border); background: var(--surface-sub); }
.lang-cell.st-missing { opacity: .65; }
.lang-cell-text { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.empty-dot { width: 12px; height: 12px; border-radius: 50%; border: 1px dashed var(--border-strong); flex: none; }
.cell-actions { color: var(--text-tertiary); display: inline-flex; padding: 2px; }
.cell-actions:hover { color: var(--accent); }
.done-count { font-size: var(--fs-sm); color: var(--text-secondary); font-variant-numeric: tabular-nums; }
.compare-list { display: flex; flex-direction: column; gap: 12px; }
.compare-card { overflow: hidden; }
.compare-head { display: flex; align-items: center; gap: 10px; padding: 12px 16px; border-bottom: 1px solid var(--border); background: var(--surface-sub); }
.compare-head strong { font-size: var(--fs-md); }
.cat-chip { padding: 2px 7px; background: var(--surface-hover); border-radius: 4px; font-size: var(--fs-xs); color: var(--text-secondary); }
.compare-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); }
.compare-cell { padding: 14px 16px; border-right: 1px solid var(--border); }
.compare-cell:last-child { border-right: none; }
.compare-lang { display: flex; align-items: center; gap: 7px; font-size: var(--fs-sm); font-weight: 600; margin-bottom: 8px; }
.st-text { font-size: var(--fs-xs); font-weight: 500; }
.compare-q { font-size: var(--fs-base); font-weight: 500; line-height: 1.5; }
.compare-a { font-size: var(--fs-sm); color: var(--text-secondary); line-height: 1.6; margin-top: 5px; }
.compare-actions { display: flex; gap: 6px; margin-top: 10px; }
.field { display: flex; flex-direction: column; gap: 6px; }
.field > span { font-size: var(--fs-sm); color: var(--text-secondary); }
.edit-note { display: flex; align-items: center; gap: 7px; margin-top: 12px; padding: 9px 12px; background: var(--warning-soft); color: var(--warning); border-radius: var(--radius-sm); font-size: var(--fs-sm); }
@media (max-width: 860px) { .lang-page { padding: 18px 14px; } .page-head, .head-actions { flex-direction: column; align-items: stretch; } .coverage { flex-wrap: wrap; } }
</style>
