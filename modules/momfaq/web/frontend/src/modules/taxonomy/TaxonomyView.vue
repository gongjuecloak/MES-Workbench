<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import { FolderTree, Tags, Plus, Pencil, Trash2, Search, X, Merge, AlertTriangle } from 'lucide-vue-next'
import { useWorkbenchStore } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import Modal from '@/components/ui/Modal.vue'
import { toast } from '@/components/ui/toast'

const route = useRoute()
const wb = useWorkbenchStore()
const auth = useAuthStore()
const isTag = computed(() => route.path.includes('/tags'))

const q = ref('')
const editOpen = ref(false)
const editValue = ref('')
const editOrig = ref('')
const confirmDel = ref('')
const mergeOpen = ref(false)
const mergeFrom = ref('')
const mergeTo = ref('')

const palette = ['#4169E1', '#16845B', '#C58A24', '#D94A4A', '#8B5CF6', '#0891B2', '#DB2777', '#65A30D']
function colorOf(name: string) {
  let h = 0
  for (let i = 0; i < name.length; i++) h = (h * 31 + name.charCodeAt(i)) >>> 0
  return palette[h % palette.length]
}

interface Row { name: string; count: number }
const rows = computed<Row[]>(() => {
  const source = isTag.value ? (wb.data?.tagLibrary || []) : wb.categories
  return source
    .filter(n => !q.value || n.toLowerCase().includes(q.value.toLowerCase()))
    .map(n => ({
      name: n,
      count: isTag.value
        ? wb.items.filter(i => (i.tags || []).includes(n)).length
        : wb.items.filter(i => i.category === n).length,
    }))
    .sort((a, b) => b.count - a.count || a.name.localeCompare(b.name, 'zh'))
})

function openAdd() { editOrig.value = ''; editValue.value = ''; editOpen.value = true }
function openEdit(name: string) { editOrig.value = name; editValue.value = name; editOpen.value = true }

async function saveEdit() {
  const v = editValue.value.trim()
  if (!v) { toast('名称不能为空', 'warning'); return }
  const list = isTag.value ? (wb.data?.tagLibrary || []) : (wb.data?.categories || [])
  if (list.includes(v) && v !== editOrig.value) { toast('名称已存在', 'warning'); return }
  if (!wb.data) return
  if (isTag.value) {
    if (editOrig.value) {
      wb.data.tagLibrary = wb.data.tagLibrary.map(t => t === editOrig.value ? v : t)
      wb.items.forEach(i => { if (i.tags) i.tags = i.tags.map(t => t === editOrig.value ? v : t) })
    } else wb.data.tagLibrary.push(v)
  } else {
    if (editOrig.value) {
      wb.data.categories = wb.data.categories.map(c => c === editOrig.value ? v : c)
      wb.items.forEach(i => { if (i.category === editOrig.value) i.category = v })
    } else wb.data.categories.push(v)
  }
  editOpen.value = false
  await wb.save()
  toast('已保存', 'success')
}

async function doDelete(name: string) {
  if (!wb.data) return
  if (isTag.value) {
    wb.data.tagLibrary = wb.data.tagLibrary.filter(t => t !== name)
    wb.items.forEach(i => { if (i.tags) i.tags = i.tags.filter(t => t !== name) })
  } else {
    // 分类删除：把该分类下的知识移到「未分类」，不丢数据
    wb.data.categories = wb.data.categories.filter(c => c !== name)
    let moved = 0
    wb.items.forEach(i => { if (i.category === name) { i.category = '未分类'; moved++ } })
    if (!wb.data.categories.includes('未分类')) wb.data.categories.push('未分类')
    toast(`已将 ${moved} 条知识移至「未分类」`, 'warning')
  }
  confirmDel.value = ''
  await wb.save()
  toast('已删除', 'success')
}

async function doMerge() {
  if (!mergeFrom.value || !mergeTo.value || mergeFrom.value === mergeTo.value || !wb.data) return
  wb.data.tagLibrary = wb.data.tagLibrary.filter(t => t !== mergeFrom.value)
  let n = 0
  wb.items.forEach(i => {
    if (i.tags?.includes(mergeFrom.value)) {
      i.tags = i.tags.filter(t => t !== mergeFrom.value)
      if (!i.tags.includes(mergeTo.value)) { i.tags.push(mergeTo.value); n++ }
    }
  })
  mergeOpen.value = false
  await wb.save()
  toast(`已合并 ${n} 条知识的标签`, 'success')
}
</script>

<template>
  <div class="tax-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><component :is="isTag ? Tags : FolderTree" :size="22" /> {{ isTag ? '标签管理' : '分类目录' }}</h1>
        <p class="page-sub">{{ isTag ? '标签用于多维度标记知识，一条知识可有多个标签。' : '分类用于组织知识结构，一条知识只属于一个分类。' }}</p>
      </div>
      <div class="head-actions">
        <div class="search-box"><Search :size="15" /><input v-model="q" placeholder="筛选…" /><button v-if="q" class="icon-btn sm" @click="q = ''"><X :size="13" /></button></div>
        <button v-if="isTag" class="btn" :disabled="(wb.data?.tagLibrary.length || 0) < 2" @click="mergeOpen = true"><Merge :size="15" /> 合并重复</button>
        <button v-if="auth.canEdit" class="btn btn-primary" @click="openAdd"><Plus :size="16" /> 新建{{ isTag ? '标签' : '分类' }}</button>
      </div>
    </div>

    <div class="tax-grid">
      <div v-for="r in rows" :key="r.name" class="card tax-card">
        <div class="tax-color" :style="{ background: colorOf(r.name) }"></div>
        <div class="tax-body">
          <div class="tax-name">{{ r.name }}</div>
          <div class="tax-count">{{ r.count }} 条知识</div>
        </div>
        <div v-if="auth.canEdit" class="tax-actions">
          <button class="icon-btn" title="重命名" @click="openEdit(r.name)"><Pencil :size="15" /></button>
          <button class="icon-btn danger" title="删除" @click="confirmDel = r.name"><Trash2 :size="15" /></button>
        </div>
      </div>
      <div v-if="!rows.length" class="empty tax-empty">
        <component :is="isTag ? Tags : FolderTree" :size="34" :stroke-width="1.4" />
        <div class="empty-title">暂无{{ isTag ? '标签' : '分类' }}</div>
      </div>
    </div>

    <Modal :open="editOpen" :title="(editOrig ? '重命名' : '新建') + (isTag ? '标签' : '分类')" @close="editOpen = false">
      <label class="field"><span>名称</span><input v-model="editValue" class="input" placeholder="输入名称" @keydown.enter="saveEdit" /></label>
      <template #footer><span class="spacer"></span><button class="btn" @click="editOpen = false">取消</button><button class="btn btn-primary" @click="saveEdit">保存</button></template>
    </Modal>

    <Modal :open="!!confirmDel" title="删除确认" @close="confirmDel = ''">
      <p class="confirm-text">
        <template v-if="isTag">确定删除标签「{{ confirmDel }}」吗？该标签会从所有知识上移除，知识本身不受影响。</template>
        <template v-else>确定删除分类「{{ confirmDel }}」吗？<br><span class="warn-inline"><AlertTriangle :size="14" /> 该分类下的知识将被移至「未分类」，不会丢失。</span></template>
      </p>
      <template #footer><span class="spacer"></span><button class="btn" @click="confirmDel = ''">取消</button><button class="btn btn-danger" @click="doDelete(confirmDel)">删除</button></template>
    </Modal>

    <Modal :open="mergeOpen" title="合并重复标签" desc="把来源标签合并到目标标签，来源标签将被删除" @close="mergeOpen = false">
      <div class="merge-fields">
        <label class="field"><span>来源标签（将被删除）</span><select v-model="mergeFrom" class="select"><option value="">选择</option><option v-for="t in wb.data?.tagLibrary || []" :key="t" :value="t">{{ t }}</option></select></label>
        <label class="field"><span>目标标签（保留）</span><select v-model="mergeTo" class="select"><option value="">选择</option><option v-for="t in wb.data?.tagLibrary || []" :key="t" :value="t">{{ t }}</option></select></label>
      </div>
      <template #footer><span class="spacer"></span><button class="btn" @click="mergeOpen = false">取消</button><button class="btn btn-primary" @click="doMerge">合并</button></template>
    </Modal>
  </div>
</template>

<style scoped>
.tax-page { padding: 26px 32px; max-width: 1200px; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 22px; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; letter-spacing: -.02em; }
.page-title svg { color: var(--accent); }
.page-sub { color: var(--text-secondary); margin-top: 5px; font-size: var(--fs-base); }
.head-actions { display: flex; align-items: center; gap: 8px; }
.search-box { display: flex; align-items: center; gap: 7px; height: var(--control-h); padding: 0 9px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); color: var(--text-tertiary); background: var(--surface); }
.search-box input { border: none; outline: none; background: transparent; width: 140px; font-size: var(--fs-base); }
.icon-btn.sm { width: 22px; height: 22px; }
.tax-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(260px, 1fr)); gap: 12px; }
.tax-card { display: flex; align-items: center; gap: 12px; padding: 14px 16px; overflow: hidden; }
.tax-color { width: 4px; height: 36px; border-radius: 3px; flex: none; }
.tax-body { flex: 1; min-width: 0; }
.tax-name { font-size: var(--fs-md); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tax-count { font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 2px; }
.tax-actions { display: flex; gap: 2px; }
.icon-btn.danger:hover { color: var(--danger); background: var(--danger-soft); }
.tax-empty { grid-column: 1 / -1; }
.confirm-text { line-height: 1.8; }
.warn-inline { display: inline-flex; align-items: center; gap: 5px; color: var(--warning); margin-top: 8px; }
.merge-fields { display: flex; flex-direction: column; gap: 14px; }
.field { display: flex; flex-direction: column; gap: 6px; }
.field > span { font-size: var(--fs-sm); color: var(--text-secondary); }
@media (max-width: 720px) { .tax-page { padding: 18px 14px; } .page-head { flex-direction: column; } .head-actions { flex-wrap: wrap; } }
</style>
