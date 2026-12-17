<script setup lang="ts">
import { computed, ref, watch, onMounted } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import {
  Search, Plus, SlidersHorizontal, Grid2X2, List, Star, Copy, Trash2,
  ChevronDown, X, Tag, FolderTree, Clock3, CheckSquare, Square, Languages,
  AlertTriangle, Eye, Pencil, MoreHorizontal, ArrowUpDown, Inbox, ArrowLeft, BookOpen,
} from 'lucide-vue-next'
import { useWorkbenchStore, type Item, nowStamp } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import StatusTag from '@/components/ui/StatusTag.vue'
import Modal from '@/components/ui/Modal.vue'
import { toast } from '@/components/ui/toast'

const router = useRouter()
const route = useRoute()
const wb = useWorkbenchStore()
const auth = useAuthStore()

const q = ref('')
const selCategory = ref('')
const selTag = ref('')
const selStatus = ref('')
const selLang = ref('')
const viewMode = ref<'list' | 'grid'>('list')
const selectedId = ref<string>('')
const mobileDetail = ref(false) // 手机端：false=列表，true=详情
const checked = ref<Set<string>>(new Set())
const sortBy = ref<'updated' | 'title' | 'created'>('updated')
const showFilter = ref(false)
const confirmDel = ref(false)
const batchCatOpen = ref(false)
const batchTagOpen = ref(false)
const batchCat = ref('')
const batchTag = ref('')

const master = computed(() => wb.master)
const allTags = computed(() => wb.data?.tagLibrary || [])

function statusOf(it: Item) { return wb.trOf(it, master.value).status || 'draft' }
function titleOf(it: Item) { return wb.titleOf(it, master.value) }
function answerOf(it: Item) { return wb.trOf(it, master.value).a || '' }
function langDone(it: Item) {
  return wb.languages.filter(l => (wb.trOf(it, l.code).q || '').trim()).length
}

const filtered = computed(() => {
  let list = [...wb.items]
  const kw = q.value.trim().toLowerCase()
  if (kw) list = list.filter(it => {
    const hay = [titleOf(it), answerOf(it), it.category, ...(it.tags || [])].join(' ').toLowerCase()
    return hay.includes(kw)
  })
  if (selCategory.value) list = list.filter(it => it.category === selCategory.value)
  if (selTag.value) list = list.filter(it => (it.tags || []).includes(selTag.value))
  if (selStatus.value) list = list.filter(it => statusOf(it) === selStatus.value)
  if (selLang.value) list = list.filter(it => (wb.trOf(it, selLang.value).q || '').trim())
  list.sort((a, b) => {
    if (sortBy.value === 'title') return titleOf(a).localeCompare(titleOf(b), 'zh')
    if (sortBy.value === 'created') return b.id.localeCompare(a.id)
    return (b.updatedAt || '').localeCompare(a.updatedAt || '')
  })
  return list
})

const selected = computed(() => wb.items.find(i => i.id === selectedId.value) || null)

watch(filtered, list => {
  if (!list.find(i => i.id === selectedId.value)) selectedId.value = list[0]?.id || ''
}, { immediate: true })

onMounted(() => {
  const id = route.query.id as string | undefined
  if (id && wb.items.find(i => i.id === id)) { selectedId.value = id; mobileDetail.value = true; wb.visit(id) }
  else if (!selectedId.value && filtered.value.length) selectedId.value = filtered.value[0].id
})

function selectItem(id: string) {
  selectedId.value = id
  mobileDetail.value = true
  wb.visit(id)
}
function backToList() { mobileDetail.value = false }

function fmtTime(s?: string) {
  if (!s) return '—'
  return s.length > 16 ? s.slice(5, 16) : s
}

async function doSave() {
  const r = await wb.save()
  if (r === 'ok') toast('已保存', 'success')
  else if (r === 'conflict') toast('检测到冲突，请在提示中选择版本', 'warning')
  else toast(wb.error || '保存失败', 'error')
}

function newItem() {
  if (!auth.canEdit) { toast('当前账号为只读权限', 'warning'); return }
  const it = wb.createItem(selCategory.value || undefined)
  it.translations[master.value] = { q: '新建问题', a: '', qImages: [], status: 'draft' }
  wb.addItem(it)
  selectedId.value = it.id
  q.value = ''
  selCategory.value = ''
  selTag.value = ''
  selStatus.value = ''
  toast('已新建，右侧可编辑内容，记得保存')
}

function duplicateItem(it: Item) {
  const copy = JSON.parse(JSON.stringify(it)) as Item
  copy.id = wb.createItem().id
  copy.updatedAt = nowStamp()
  Object.keys(copy.translations).forEach(l => { copy.translations[l].q = (copy.translations[l].q || '') + '（副本）' })
  wb.addItem(copy)
  selectedId.value = copy.id
  toast('已复制', 'success')
}

function deleteSelected() {
  if (!auth.canEdit) return
  wb.removeItem(selectedId.value)
  confirmDel.value = false
  doSave()
  toast('已移入回收站', 'success')
}

function toggleCheck(id: string, ev?: Event) {
  ev?.stopPropagation()
  const s = new Set(checked.value)
  if (s.has(id)) s.delete(id); else s.add(id)
  checked.value = s
}
function allChecked() { return filtered.value.length > 0 && filtered.value.every(i => checked.value.has(i.id)) }
function toggleAll() {
  const s = new Set(checked.value)
  if (allChecked()) filtered.value.forEach(i => s.delete(i.id))
  else filtered.value.forEach(i => s.add(i.id))
  checked.value = s
}

function clearBatch() { checked.value = new Set() }
async function batchDelete() {
  if (!auth.canEdit) return
  checked.value.forEach(id => wb.removeItem(id))
  const n = checked.value.size
  clearBatch()
  await doSave()
  toast(`已将 ${n} 条移入回收站`, 'success')
}
async function applyBatchCategory() {
  if (!batchCat.value) return
  let n = 0
  wb.items.forEach(it => { if (checked.value.has(it.id)) { it.category = batchCat.value; wb.touch(it); n++ } })
  batchCatOpen.value = false
  clearBatch()
  await doSave()
  toast(`已修改 ${n} 条分类`, 'success')
}
async function applyBatchTag() {
  if (!batchTag.value) return
  let n = 0
  wb.items.forEach(it => {
    if (checked.value.has(it.id)) {
      if (!it.tags) it.tags = []
      if (!it.tags.includes(batchTag.value)) { it.tags.push(batchTag.value); n++ }
      wb.touch(it)
    }
  })
  if (wb.data && !wb.data.tagLibrary.includes(batchTag.value)) wb.data.tagLibrary.push(batchTag.value)
  batchTagOpen.value = false
  clearBatch()
  await doSave()
  toast(`已为 ${n} 条添加标签`, 'success')
}
async function batchStatus(status: string) {
  let n = 0
  wb.items.forEach(it => { if (checked.value.has(it.id)) { it.translations[master.value].status = status; wb.touch(it); n++ } })
  clearBatch()
  await doSave()
  toast(`已修改 ${n} 条状态`, 'success')
}

function editFull() { if (selected.value) router.push({ path: '/content/editor', query: { id: selected.value.id } }) }

function addTagFromInput(e: Event) {
  const input = e.target as HTMLInputElement
  const v = input.value.trim()
  const it = selected.value
  if (v && it) {
    if (!it.tags) it.tags = []
    if (!it.tags.includes(v)) { it.tags.push(v); if (wb.data && !wb.data.tagLibrary.includes(v)) wb.data.tagLibrary.push(v) }
    wb.touch(it)
  }
  input.value = ''
}

function clearFilters() {
  q.value = ''; selCategory.value = ''; selTag.value = ''; selStatus.value = ''; selLang.value = ''
}
const hasFilter = computed(() => !!(q.value || selCategory.value || selTag.value || selStatus.value || selLang.value))
</script>

<template>
  <div class="kb-page" :class="{ 'mobile-detail': mobileDetail }">
    <!-- 左：知识导航 -->
    <aside class="kb-nav">
      <div class="kb-nav-head">
        <strong>知识导航</strong>
        <button v-if="auth.canEdit" class="icon-btn" title="新建问答" @click="newItem"><Plus :size="17" /></button>
      </div>
      <div class="kb-nav-scroll">
        <div class="nav-sec">
          <div class="nav-sec-title"><FolderTree :size="13" /> 分类</div>
          <button class="nav-row" :class="{ active: !selCategory }" @click="selCategory = ''">
            <span>全部分类</span><span class="nav-count">{{ wb.items.length }}</span>
          </button>
          <button v-for="c in wb.categories" :key="c" class="nav-row" :class="{ active: selCategory === c }" @click="selCategory = c">
            <span class="ellipsis">{{ c }}</span>
            <span class="nav-count">{{ wb.items.filter(i => i.category === c).length }}</span>
          </button>
        </div>
        <div class="nav-sec">
          <div class="nav-sec-title"><Tag :size="13" /> 标签</div>
          <button class="nav-row" :class="{ active: !selTag }" @click="selTag = ''"><span>全部标签</span></button>
          <button v-for="t in allTags" :key="t" class="nav-row" :class="{ active: selTag === t }" @click="selTag = t">
            <span class="ellipsis"># {{ t }}</span>
            <span class="nav-count">{{ wb.items.filter(i => (i.tags || []).includes(t)).length }}</span>
          </button>
          <div v-if="!allTags.length" class="nav-empty">暂无标签</div>
        </div>
        <div class="nav-sec">
          <div class="nav-sec-title"><Star :size="13" /> 快捷筛选</div>
          <button class="nav-row" :class="{ active: selStatus === 'draft' }" @click="selStatus = selStatus === 'draft' ? '' : 'draft'"><span>草稿</span></button>
          <button class="nav-row" :class="{ active: selStatus === 'review' }" @click="selStatus = selStatus === 'review' ? '' : 'review'"><span>待审核</span></button>
          <button class="nav-row" :class="{ active: selStatus === 'synced' }" @click="selStatus = selStatus === 'synced' ? '' : 'synced'"><span>已发布</span></button>
        </div>
      </div>
      <RouterLink to="/knowledge/categories" class="kb-nav-foot"><FolderTree :size="14" /> 管理分类与标签</RouterLink>
    </aside>

    <!-- 中：知识列表 -->
    <section class="kb-list">
      <div class="kb-list-head">
        <div class="kb-search">
          <Search :size="15" />
          <input v-model="q" placeholder="搜索标题、回答、标签…" />
          <button v-if="q" class="icon-btn sm" @click="q = ''"><X :size="14" /></button>
        </div>
        <div class="kb-tools">
          <button class="icon-btn" :class="{ on: showFilter }" title="筛选" @click="showFilter = !showFilter"><SlidersHorizontal :size="17" /></button>
          <button class="icon-btn" :class="{ on: viewMode === 'grid' }" title="卡片视图" @click="viewMode = viewMode === 'list' ? 'grid' : 'list'"><Grid2X2 :size="17" /></button>
          <button class="icon-btn" title="按更新时间排序" @click="sortBy = sortBy === 'updated' ? 'title' : 'updated'"><ArrowUpDown :size="16" /></button>
        </div>
      </div>
      <div v-if="showFilter" class="kb-filters">
        <select v-model="selLang" class="select"><option value="">全部语言完成度</option><option v-for="l in wb.languages" :key="l.code" :value="l.code">{{ l.name }}</option></select>
        <select v-model="selStatus" class="select"><option value="">全部状态</option><option value="draft">草稿</option><option value="review">待审核</option><option value="synced">已发布</option><option value="archived">已归档</option></select>
        <button v-if="hasFilter" class="btn btn-sm btn-ghost" @click="clearFilters">清除筛选</button>
      </div>

      <!-- 批量操作条 -->
      <div v-if="checked.size" class="batch-bar">
        <span class="batch-count">已选 {{ checked.size }} 条</span>
        <button class="btn btn-sm" @click="toggleAll">{{ allChecked() ? '取消全选' : '全选' }}</button>
        <button class="btn btn-sm" @click="batchCatOpen = true">改分类</button>
        <button class="btn btn-sm" @click="batchTagOpen = true">加标签</button>
        <button class="btn btn-sm" @click="batchStatus('synced')">发布</button>
        <button class="btn btn-sm" @click="batchStatus('review')">待审核</button>
        <button class="btn btn-sm btn-danger" @click="batchDelete"><Trash2 :size="13" /> 删除</button>
        <button class="icon-btn sm" @click="clearBatch"><X :size="14" /></button>
      </div>
      <div v-else class="kb-list-meta">
        <label class="check-wrap" @click.stop>
          <component :is="allChecked() ? CheckSquare : Square" :size="15" @click="toggleAll" />
        </label>
        <span>{{ filtered.length }} 条知识</span>
        <span v-if="hasFilter" class="muted">（已筛选）</span>
      </div>

      <div class="kb-list-scroll" :class="{ grid: viewMode === 'grid' }">
        <div v-for="it in filtered" :key="it.id" class="kb-item"
          :class="{ active: selectedId === it.id, checked: checked.has(it.id) }"
          @click="selectItem(it.id)">
          <div class="item-top">
            <label class="check-wrap" @click.stop><component :is="checked.has(it.id) ? CheckSquare : Square" :size="15" @click="toggleCheck(it.id, $event)" /></label>
            <div class="item-title-wrap">
              <div class="item-title">
                <router-link class="wiki-link" :to="`/wiki/${it.id}`" @click.stop>{{ titleOf(it) }}</router-link>
              </div>
              <div class="item-answer">{{ answerOf(it).replace(/[#*`>-]/g, '').slice(0, 60) || '暂无回答' }}</div>
            </div>
            <router-link class="open-wiki" :to="`/wiki/${it.id}`" title="在知识页打开" @click.stop><BookOpen :size="14" /></router-link>
            <button v-if="wb.isFav(it.id)" class="fav-on" title="已收藏"><Star :size="13" fill="currentColor" /></button>
          </div>
          <div class="item-meta">
            <span class="cat-chip">{{ it.category }}</span>
            <StatusTag :status="statusOf(it)" />
            <span v-for="t in (it.tags || []).slice(0, 2)" :key="t" class="tag">#{{ t }}</span>
            <span class="spacer"></span>
            <span class="lang-count" :title="`${langDone(it)}/${wb.languages.length} 种语言`"><Languages :size="12" />{{ langDone(it) }}/{{ wb.languages.length }}</span>
            <span v-if="wb.overdueDays(it)" class="overdue"><AlertTriangle :size="12" />超期{{ wb.overdueDays(it) }}天</span>
            <span class="item-time">{{ fmtTime(it.updatedAt) }}</span>
          </div>
        </div>
        <div v-if="!filtered.length" class="empty">
          <Inbox :size="34" :stroke-width="1.4" />
          <div class="empty-title">{{ hasFilter ? '没有匹配的知识' : '知识库还是空的' }}</div>
          <div class="empty-desc">{{ hasFilter ? '试试清除筛选条件' : '点击左上角 + 新建第一条问答' }}</div>
        </div>
      </div>
    </section>

    <!-- 右：内容详情 -->
    <section class="kb-detail">
      <template v-if="selected">
        <div class="detail-head">
          <button class="icon-btn mobile-back" title="返回列表" @click="backToList"><ArrowLeft :size="18" /></button>
          <div class="detail-head-actions">
            <button class="icon-btn" :title="wb.isFav(selected.id) ? '取消收藏' : '收藏'" @click="wb.toggleFav(selected.id)">
              <Star :size="17" :fill="wb.isFav(selected.id) ? 'currentColor' : 'none'" :class="{ 'fav-on': wb.isFav(selected.id) }" />
            </button>
            <button class="icon-btn" title="复制" @click="duplicateItem(selected)"><Copy :size="16" /></button>
            <button class="icon-btn" title="全屏编辑" @click="editFull"><Pencil :size="16" /></button>
            <button v-if="auth.canEdit" class="icon-btn danger-btn" title="删除" @click="confirmDel = true"><Trash2 :size="16" /></button>
            <span class="spacer"></span>
            <button v-if="auth.canEdit" class="btn btn-sm btn-primary" @click="doSave">保存</button>
          </div>
        </div>
        <div class="detail-scroll">
          <div class="detail-body">
            <input v-model="selected.translations[master].q" class="detail-q" placeholder="输入问题标题…" :readonly="!auth.canEdit" @input="wb.touch(selected)" />
            <div class="detail-props">
              <select v-model="selected.category" class="select sm" :disabled="!auth.canEdit" @change="wb.touch(selected)">
                <option v-for="c in wb.categories" :key="c" :value="c">{{ c }}</option>
              </select>
              <select v-model="selected.translations[master].status" class="select sm" :disabled="!auth.canEdit">
                <option value="draft">草稿</option><option value="review">待审核</option><option value="synced">已发布</option><option value="archived">已归档</option>
              </select>
              <div class="tag-editor">
                <span v-for="t in (selected.tags || [])" :key="t" class="tag tag-primary">{{ t }}
                  <button v-if="auth.canEdit" class="tag-x" @click="selected.tags = selected.tags.filter(x => x !== t)"><X :size="11" /></button>
                </span>
                <input v-if="auth.canEdit" placeholder="+ 标签" class="tag-input" @keydown.enter.prevent="addTagFromInput($event)" />
              </div>
            </div>
            <div class="answer-label"><span class="qa-chip answer-chip">答</span> 回答内容</div>
            <textarea v-model="selected.translations[master].a" class="detail-a" placeholder="在这里编写回答，支持 Markdown…" :readonly="!auth.canEdit" @input="wb.touch(selected)"></textarea>
            <div class="detail-foot-note">
              <Clock3 :size="13" /> 更新于 {{ selected.updatedAt || '—' }}
              <span class="spacer"></span>
              <RouterLink :to="{ path: '/content/editor', query: { id: selected.id } }" class="link-btn"><Eye :size="13" /> 打开展开编辑器</RouterLink>
            </div>
          </div>
        </div>
      </template>
      <div v-else class="empty detail-empty">
        <Eye :size="34" :stroke-width="1.4" />
        <div class="empty-title">选择一条知识查看详情</div>
        <div class="empty-desc">从中间列表点选，或新建一条问答</div>
      </div>
    </section>

    <!-- 弹窗 -->
    <Modal :open="confirmDel" title="删除问答" desc="该问答将移入回收站，7 天内可恢复" @close="confirmDel = false">
      <p class="confirm-text">确定删除「{{ selected ? titleOf(selected) : '' }}」吗？</p>
      <template #footer>
        <span class="spacer"></span>
        <button class="btn" @click="confirmDel = false">取消</button>
        <button class="btn btn-danger" @click="deleteSelected">删除</button>
      </template>
    </Modal>

    <Modal :open="batchCatOpen" title="批量修改分类" @close="batchCatOpen = false">
      <select v-model="batchCat" class="select"><option value="">请选择分类</option><option v-for="c in wb.categories" :key="c" :value="c">{{ c }}</option></select>
      <template #footer><span class="spacer"></span><button class="btn" @click="batchCatOpen = false">取消</button><button class="btn btn-primary" @click="applyBatchCategory">应用</button></template>
    </Modal>

    <Modal :open="batchTagOpen" title="批量添加标签" @close="batchTagOpen = false">
      <input v-model="batchTag" class="input" placeholder="输入标签名" />
      <template #footer><span class="spacer"></span><button class="btn" @click="batchTagOpen = false">取消</button><button class="btn btn-primary" @click="applyBatchTag">应用</button></template>
    </Modal>
  </div>
</template>

<style scoped>
.kb-page { display: grid; grid-template-columns: 190px minmax(320px, 1fr) minmax(360px, 1.05fr); height: 100%; overflow: hidden; }

/* 左导航 */
.kb-nav { border-right: 1px solid var(--border); background: var(--surface); display: flex; flex-direction: column; overflow: hidden; }
.kb-nav-head { height: 46px; flex: none; display: flex; align-items: center; justify-content: space-between; padding: 0 14px; border-bottom: 1px solid var(--border); font-size: var(--fs-md); }
.kb-nav-scroll { flex: 1; overflow-y: auto; padding: 8px; }
.nav-sec { margin-bottom: 16px; }
.nav-sec-title { display: flex; align-items: center; gap: 6px; padding: 6px 8px; font-size: var(--fs-xs); font-weight: 600; color: var(--text-tertiary); }
.nav-row { display: flex; align-items: center; justify-content: space-between; gap: 6px; width: 100%; height: 30px; padding: 0 9px; border: none; border-radius: var(--radius-sm); background: transparent; font-size: var(--fs-base); color: var(--text-secondary); cursor: pointer; text-align: left; }
.nav-row:hover { background: var(--surface-hover); }
.nav-row.active { background: var(--accent-soft); color: var(--accent); font-weight: 600; }
.nav-count { font-size: var(--fs-xs); color: var(--text-tertiary); }
.ellipsis { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.nav-empty { padding: 6px 9px; font-size: var(--fs-xs); color: var(--text-tertiary); }
.kb-nav-foot { display: flex; align-items: center; gap: 6px; padding: 12px 14px; border-top: 1px solid var(--border); font-size: var(--fs-sm); color: var(--text-secondary); }
.kb-nav-foot:hover { color: var(--accent); background: var(--surface-sub); }

/* 中列表 */
.kb-list { border-right: 1px solid var(--border); background: var(--surface); display: flex; flex-direction: column; overflow: hidden; }
.kb-list-head { display: flex; align-items: center; gap: 6px; padding: 10px 12px; border-bottom: 1px solid var(--border); }
.kb-search { flex: 1; display: flex; align-items: center; gap: 7px; height: var(--control-h); padding: 0 9px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); color: var(--text-tertiary); min-width: 0; }
.kb-search input { flex: 1; border: none; outline: none; background: transparent; min-width: 0; font-size: var(--fs-base); }
.kb-tools { display: flex; gap: 1px; }
.icon-btn.on { background: var(--accent-soft); color: var(--accent); }
.icon-btn.sm { width: 22px; height: 22px; }
.kb-filters { display: flex; gap: 6px; padding: 8px 12px; border-bottom: 1px solid var(--border); }
.kb-filters .select { width: auto; min-width: 130px; font-size: var(--fs-sm); }
.batch-bar { display: flex; align-items: center; gap: 5px; padding: 7px 10px; background: var(--accent-soft); border-bottom: 1px solid var(--accent-border); flex-wrap: wrap; }
.batch-count { font-size: var(--fs-sm); color: var(--accent); font-weight: 600; margin-right: 4px; }
.kb-list-meta { display: flex; align-items: center; gap: 7px; padding: 8px 14px; font-size: var(--fs-sm); color: var(--text-secondary); border-bottom: 1px solid var(--border); }
.check-wrap { display: inline-flex; cursor: pointer; color: var(--text-tertiary); }
.check-wrap:hover { color: var(--accent); }
.muted { color: var(--text-tertiary); }
.kb-list-scroll { flex: 1; overflow-y: auto; }
.kb-list-scroll.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 8px; padding: 10px; align-content: start; }
.kb-item { padding: 11px 13px; border-bottom: 1px solid var(--border); cursor: pointer; transition: background .1s; }
.kb-list-scroll.grid .kb-item { border: 1px solid var(--border); border-radius: var(--radius); border-bottom: 1px solid var(--border); }
.kb-item:hover { background: var(--surface-sub); }
.kb-item.active { background: var(--accent-soft); box-shadow: inset 3px 0 var(--accent); }
.kb-item.checked { background: var(--accent-soft); }
.item-top { display: flex; align-items: flex-start; gap: 8px; }
.item-title-wrap { flex: 1; min-width: 0; }
.item-title { font-size: var(--fs-md); font-weight: 600; line-height: 1.45; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
.item-answer { font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 3px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.wiki-link { color: inherit; text-decoration: none; }
.wiki-link:hover { color: var(--accent); text-decoration: underline; }
.open-wiki { flex: none; display: inline-flex; align-items: center; justify-content: center; width: 24px; height: 24px; border-radius: var(--radius-sm); color: var(--text-tertiary); }
.open-wiki:hover { background: var(--surface); color: var(--accent); }
.fav-on { color: var(--warning) !important; }
.item-meta { display: flex; align-items: center; gap: 5px; margin-top: 8px; flex-wrap: wrap; font-size: var(--fs-xs); color: var(--text-tertiary); }
.cat-chip { padding: 1px 6px; background: var(--surface-hover); border-radius: 4px; color: var(--text-secondary); }
.lang-count, .overdue { display: inline-flex; align-items: center; gap: 3px; }
.overdue { color: var(--warning); }
.item-time { white-space: nowrap; }

/* 右详情 */
.kb-detail { background: var(--surface); display: flex; flex-direction: column; overflow: hidden; }
.detail-head { height: 46px; flex: none; border-bottom: 1px solid var(--border); display: flex; align-items: center; padding: 0 12px; }
.detail-head-actions { display: flex; align-items: center; gap: 3px; width: 100%; }
.danger-btn:hover { color: var(--danger); background: var(--danger-soft); }
.detail-scroll { flex: 1; overflow-y: auto; }
.detail-body { padding: 20px 24px; }
.detail-q { width: 100%; border: none; outline: none; font-size: var(--fs-xl); font-weight: 600; line-height: 1.5; padding: 0 0 12px; background: transparent; color: var(--text); }
.detail-q::placeholder { color: var(--text-tertiary); }
.detail-props { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; padding-bottom: 16px; border-bottom: 1px solid var(--border); }
.select.sm { width: auto; min-width: 110px; height: 30px; font-size: var(--fs-sm); }
.tag-editor { display: flex; align-items: center; gap: 4px; flex-wrap: wrap; flex: 1; min-width: 120px; }
.tag-x { border: none; background: transparent; color: inherit; cursor: pointer; padding: 0; display: inline-flex; }
.tag-input { border: none; outline: none; background: transparent; width: 60px; font-size: var(--fs-xs); }
.answer-label { display: flex; align-items: center; gap: 7px; margin: 18px 0 8px; font-size: var(--fs-sm); font-weight: 600; color: var(--text-secondary); }
.qa-chip { display: inline-flex; align-items: center; justify-content: center; width: 20px; height: 20px; border-radius: 5px; font-size: 11px; font-weight: 700; }
.answer-chip { background: var(--success-soft); color: var(--success); }
.detail-a { width: 100%; min-height: 320px; border: 1px solid var(--border); border-radius: var(--radius); padding: 14px; outline: none; resize: vertical; font-family: var(--font-mono); font-size: var(--fs-base); line-height: 1.7; }
.detail-a:focus { border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-soft); }
.detail-foot-note { display: flex; align-items: center; gap: 6px; margin-top: 12px; font-size: var(--fs-xs); color: var(--text-tertiary); }
.link-btn { display: inline-flex; align-items: center; gap: 4px; color: var(--accent); }
.detail-empty { height: 100%; }
.confirm-text { font-size: var(--fs-base); line-height: 1.7; }

.mobile-back { display: none; }

/* 响应式：必须放在基础样式之后，否则被 .kb-nav{display:flex} 等同优先级规则覆盖 */
@media (max-width: 1100px) { .kb-page { grid-template-columns: minmax(280px, 1fr) minmax(320px, 1fr); } .kb-nav { display: none; } }
@media (max-width: 760px) {
  .kb-page { grid-template-columns: 1fr; }
  .kb-page .kb-list { display: flex; height: 100%; }
  .kb-page .kb-detail { display: none; height: 100%; }
  .kb-page.mobile-detail .kb-list { display: none; }
  .kb-page.mobile-detail .kb-detail { display: flex; }
  .mobile-back { display: inline-flex; }
}
</style>
