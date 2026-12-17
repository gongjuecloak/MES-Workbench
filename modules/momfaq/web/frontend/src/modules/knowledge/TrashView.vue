<script setup lang="ts">
import { computed, ref } from 'vue'
import { Trash2, RotateCcw, Search, RotateCcwSquare, AlertTriangle } from 'lucide-vue-next'
import { useWorkbenchStore, type TrashEntry } from '@/stores/workbench'
import { toast } from '@/components/ui/toast'

const wb = useWorkbenchStore()
const q = ref('')
const confirmPurge = ref('')
const entries = computed(() => (wb.data?.trash || []).filter(t =>
  !q.value || (wb.titleOf(t.item)).toLowerCase().includes(q.value.toLowerCase())))

async function restore(id: string) {
  wb.restoreItem(id)
  await wb.save()
  toast('已恢复到知识列表', 'success')
}
async function purge(id: string) {
  wb.purgeItem(id)
  confirmPurge.value = ''
  await wb.save()
  toast('已彻底删除', 'success')
}
async function emptyTrash() {
  if (!wb.data) return
  const n = wb.data.trash?.length || 0
  wb.data.trash = []
  await wb.save()
  toast(`已清空回收站（${n} 条）`, 'success')
}
function daysLeft(s: string) {
  const ts = new Date(s.replace(' ', 'T')).getTime()
  if (isNaN(ts)) return '—'
  const left = 7 - Math.floor((Date.now() - ts) / 86400000)
  return left > 0 ? `剩余 ${left} 天` : '即将清理'
}
</script>

<template>
  <div class="trash-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><Trash2 :size="22" /> 回收站</h1>
        <p class="page-sub">删除的问答暂存 7 天，期间可恢复。过期后自动清理。</p>
      </div>
      <div class="head-actions">
        <div class="search-box"><Search :size="15" /><input v-model="q" placeholder="搜索已删除内容…" /></div>
        <button v-if="entries.length" class="btn btn-danger" @click="emptyTrash">清空回收站</button>
      </div>
    </div>

    <div class="notice"><AlertTriangle :size="16" /> 回收站中的条目不会占用知识列表，恢复后会回到列表顶部。</div>

    <div class="card trash-list">
      <div v-for="t in entries" :key="t.item.id" class="trash-row">
        <div class="trash-info">
          <div class="trash-title">{{ wb.titleOf(t.item) }}</div>
          <div class="trash-meta">
            <span class="cat-chip">{{ t.item.category }}</span>
            <span>删除于 {{ t.deletedAt }}</span>
            <span v-if="t.deletedBy">· {{ t.deletedBy }}</span>
            <span class="days-left">{{ daysLeft(t.deletedAt) }}</span>
          </div>
        </div>
        <div class="trash-actions">
          <button class="btn btn-sm" @click="restore(t.item.id)"><RotateCcw :size="14" /> 恢复</button>
          <button class="btn btn-sm btn-danger" @click="confirmPurge = t.item.id">彻底删除</button>
        </div>
      </div>
      <div v-if="!entries.length" class="empty">
        <Trash2 :size="34" :stroke-width="1.4" />
        <div class="empty-title">回收站是空的</div>
        <div class="empty-desc">删除的问答会出现在这里</div>
      </div>
    </div>

    <Teleport to="body">
      <div v-if="confirmPurge" class="overlay" @mousedown.self="confirmPurge = ''">
        <div class="modal" style="width:min(420px,100%)">
          <div class="modal-head"><div class="modal-title">彻底删除</div></div>
          <div class="modal-body"><p class="confirm-text">此操作不可恢复，确定彻底删除这条问答吗？</p></div>
          <div class="modal-foot"><span class="spacer"></span><button class="btn" @click="confirmPurge = ''">取消</button><button class="btn btn-danger" @click="purge(confirmPurge)">彻底删除</button></div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.trash-page { padding: 26px 32px; max-width: 1100px; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 18px; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; }
.page-title svg { color: var(--danger); }
.page-sub { color: var(--text-secondary); margin-top: 5px; }
.head-actions { display: flex; gap: 8px; }
.search-box { display: flex; align-items: center; gap: 7px; height: var(--control-h); padding: 0 10px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); color: var(--text-tertiary); }
.search-box input { border: none; outline: none; background: transparent; width: 180px; }
.notice { display: flex; align-items: center; gap: 8px; padding: 10px 14px; margin-bottom: 14px; background: var(--warning-soft); color: var(--warning); border-radius: var(--radius-sm); font-size: var(--fs-sm); }
.trash-list { overflow: hidden; }
.trash-row { display: flex; align-items: center; justify-content: space-between; gap: 16px; padding: 14px 18px; border-bottom: 1px solid var(--border); }
.trash-row:last-child { border-bottom: none; }
.trash-info { min-width: 0; flex: 1; }
.trash-title { font-size: var(--fs-md); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.trash-meta { display: flex; align-items: center; gap: 8px; margin-top: 5px; font-size: var(--fs-xs); color: var(--text-tertiary); flex-wrap: wrap; }
.cat-chip { padding: 1px 6px; background: var(--surface-hover); border-radius: 4px; }
.days-left { color: var(--warning); }
.trash-actions { display: flex; gap: 6px; flex: none; }
.confirm-text { line-height: 1.8; }
@media (max-width: 720px) { .trash-page { padding: 18px 14px; } .page-head { flex-direction: column; } .trash-row { flex-direction: column; align-items: stretch; } }
</style>
