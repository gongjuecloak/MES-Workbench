<script setup lang="ts">
import { computed, ref } from 'vue'
import { Link2, Search, Plus, X, ArrowRight, Info } from 'lucide-vue-next'
import { useWorkbenchStore, type Item } from '@/stores/workbench'
import Modal from '@/components/ui/Modal.vue'
import { toast } from '@/components/ui/toast'

// 关联知识：基于标签/分类相似度给出「相关推荐」，纯本地计算，不改数据模型。
const wb = useWorkbenchStore()
const q = ref('')
const selectedId = ref('')
const linkModal = ref(false)
const linkQ = ref('')
const manualLinks = ref<Record<string, string[]>>(loadLinks())

function loadLinks(): Record<string, string[]> {
  try { return JSON.parse(localStorage.getItem('mom-links-v1') || '{}') } catch { return {} }
}
function persist() { try { localStorage.setItem('mom-links-v1', JSON.stringify(manualLinks.value)) } catch { /* ignore */ } }

const selected = computed(() => wb.items.find(i => i.id === selectedId.value) || wb.items[0])

function relatedOf(it: Item): { item: Item; score: number }[] {
  if (!it) return []
  return wb.items.filter(o => o.id !== it.id).map(o => {
    let score = 0
    if (o.category === it.category) score += 3
    const shared = (it.tags || []).filter(t => (o.tags || []).includes(t)).length
    score += shared * 2
    const a = wb.titleOf(it), b = wb.titleOf(o)
    if (a && b && (a.includes(b.slice(0, 4)) || b.includes(a.slice(0, 4)))) score += 2
    return { item: o, score }
  }).filter(x => x.score > 0).sort((a, b) => b.score - a.score).slice(0, 8)
}

const autoRelated = computed(() => selected.value ? relatedOf(selected.value) : [])
const manualRelated = computed(() => {
  if (!selected.value) return []
  return (manualLinks.value[selected.value.id] || []).map(id => wb.items.find(i => i.id === id)).filter(Boolean) as Item[]
})

const searchResults = computed(() => {
  const kw = linkQ.value.trim().toLowerCase()
  if (!kw || !selected.value) return []
  return wb.items.filter(i => i.id !== selected.value.id &&
    (wb.titleOf(i).toLowerCase().includes(kw) || (i.tags || []).some(t => t.toLowerCase().includes(kw)))).slice(0, 20)
})

function addLink(id: string) {
  if (!selected.value) return
  const arr = manualLinks.value[selected.value.id] || []
  if (!arr.includes(id)) arr.push(id)
  manualLinks.value[selected.value.id] = arr
  persist()
  linkQ.value = ''
  toast('已添加关联', 'success')
}
function removeLink(id: string) {
  if (!selected.value) return
  manualLinks.value[selected.value.id] = (manualLinks.value[selected.value.id] || []).filter(x => x !== id)
  persist()
}
function openItem(id: string) { selectedId.value = id }
</script>

<template>
  <div class="links-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><Link2 :size="22" /> 关联知识</h1>
        <p class="page-sub">基于分类与标签自动推荐相关知识，也可手动建立关联。</p>
      </div>
    </div>
    <div class="links-grid">
      <div class="card pick-col">
        <div class="col-head"><strong>选择知识</strong></div>
        <div class="search-box"><Search :size="14" /><input v-model="q" placeholder="搜索…" /></div>
        <div class="pick-list">
          <button v-for="it in wb.items.filter(i => !q || wb.titleOf(i).toLowerCase().includes(q.toLowerCase())).slice(0, 100)" :key="it.id"
            class="pick-item" :class="{ active: selected?.id === it.id }" @click="openItem(it.id)">
            {{ wb.titleOf(it) }}
          </button>
          <div v-if="!wb.items.length" class="nav-empty">暂无知识</div>
        </div>
      </div>
      <div class="card detail-col" v-if="selected">
        <div class="col-head"><strong>{{ wb.titleOf(selected) }}</strong><span class="cat-chip">{{ selected.category }}</span></div>
        <div class="rel-sec">
          <div class="rel-title"><Info :size="14" /> 智能推荐 <span class="muted">（按分类/标签相似度）</span></div>
          <div v-for="r in autoRelated" :key="r.item.id" class="rel-row" @click="openItem(r.item.id)">
            <span class="rel-score">{{ r.score }}</span>
            <span class="ellipsis">{{ wb.titleOf(r.item) }}</span>
            <span class="muted">{{ r.item.category }}</span>
          </div>
          <div v-if="!autoRelated.length" class="rel-empty">暂无相似知识，可手动添加关联</div>
        </div>
        <div class="rel-sec">
          <div class="rel-title"><Link2 :size="14" /> 手动关联 <button class="btn btn-sm" @click="linkModal = true"><Plus :size="13" /> 添加</button></div>
          <div v-for="it in manualRelated" :key="it.id" class="rel-row">
            <span class="ellipsis">{{ wb.titleOf(it) }}</span>
            <button class="icon-btn sm" @click="removeLink(it.id)"><X :size="13" /></button>
          </div>
          <div v-if="!manualRelated.length" class="rel-empty">尚未手动关联</div>
        </div>
      </div>
      <div class="card detail-col empty" v-else><div class="empty-title">请选择一条知识</div></div>
    </div>

    <Modal :open="linkModal" title="添加关联知识" @close="linkModal = false">
      <input v-model="linkQ" class="input" placeholder="搜索要关联的知识…" />
      <div class="result-list">
        <button v-for="it in searchResults" :key="it.id" class="result-item" @click="addLink(it.id)">
          <span>{{ wb.titleOf(it) }}</span><ArrowRight :size="14" />
        </button>
        <div v-if="linkQ && !searchResults.length" class="rel-empty">没有匹配的知识</div>
      </div>
      <template #footer><span class="spacer"></span><button class="btn" @click="linkModal = false">完成</button></template>
    </Modal>
  </div>
</template>

<style scoped>
.links-page { padding: 26px 32px; max-width: 1200px; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; }
.page-title svg { color: var(--accent); }
.page-sub { color: var(--text-secondary); margin-top: 5px; }
.page-head { margin-bottom: 20px; }
.links-grid { display: grid; grid-template-columns: 320px 1fr; gap: 14px; height: calc(100vh - 250px); min-height: 460px; }
.col-head { display: flex; align-items: center; justify-content: space-between; padding: 14px 16px; border-bottom: 1px solid var(--border); }
.pick-col, .detail-col { overflow: hidden; display: flex; flex-direction: column; }
.search-box { display: flex; align-items: center; gap: 7px; margin: 10px 12px; padding: 0 9px; height: var(--control-h); border: 1px solid var(--border-strong); border-radius: var(--radius-sm); color: var(--text-tertiary); }
.search-box input { flex: 1; border: none; outline: none; background: transparent; min-width: 0; }
.pick-list { flex: 1; overflow-y: auto; padding: 0 8px 10px; }
.pick-item { display: block; width: 100%; padding: 9px 10px; border: none; border-radius: var(--radius-sm); background: transparent; text-align: left; font-size: var(--fs-base); cursor: pointer; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pick-item:hover { background: var(--surface-hover); }
.pick-item.active { background: var(--accent-soft); color: var(--accent); font-weight: 600; }
.detail-col { padding-bottom: 10px; }
.cat-chip { padding: 2px 7px; background: var(--surface-hover); border-radius: 4px; font-size: var(--fs-xs); color: var(--text-secondary); }
.rel-sec { padding: 14px 16px; border-bottom: 1px solid var(--border); }
.rel-title { display: flex; align-items: center; gap: 6px; font-size: var(--fs-sm); font-weight: 600; margin-bottom: 8px; }
.rel-title .btn { margin-left: auto; }
.muted { color: var(--text-tertiary); font-weight: 400; }
.rel-row { display: flex; align-items: center; gap: 10px; padding: 7px 8px; border-radius: var(--radius-sm); cursor: pointer; font-size: var(--fs-base); }
.rel-row:hover { background: var(--surface-sub); }
.rel-score { width: 20px; height: 20px; border-radius: 5px; background: var(--accent-soft); color: var(--accent); font-size: var(--fs-xs); display: flex; align-items: center; justify-content: center; flex: none; }
.ellipsis { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.icon-btn.sm { width: 22px; height: 22px; }
.rel-empty { padding: 12px 8px; font-size: var(--fs-sm); color: var(--text-tertiary); }
.result-list { margin-top: 10px; max-height: 260px; overflow-y: auto; }
.result-item { display: flex; align-items: center; justify-content: space-between; width: 100%; padding: 9px 10px; border: none; border-radius: var(--radius-sm); background: transparent; cursor: pointer; font-size: var(--fs-base); text-align: left; }
.result-item:hover { background: var(--surface-hover); }
.nav-empty { padding: 12px; color: var(--text-tertiary); font-size: var(--fs-sm); }
@media (max-width: 860px) { .links-page { padding: 18px 14px; } .links-grid { grid-template-columns: 1fr; height: auto; } }
</style>
