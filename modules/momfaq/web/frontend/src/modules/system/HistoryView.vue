<script setup lang="ts">
import { computed, ref, onMounted, watch } from 'vue'
import {
  History, RefreshCw, RotateCcw, Eye, GitCompare, FileText, Plus, Minus,
  AlertTriangle, Check, User, Clock3, X,
} from 'lucide-vue-next'
import { api } from '@/services/api/client'
import { toast } from '@/components/ui/toast'
import Modal from '@/components/ui/Modal.vue'

interface Snapshot { name: string; createdAt: string; files: number; bytes: number; user?: string; role?: string }
interface HFile { file: string; status: string; before?: string; after?: string }
const snapshots = ref<Snapshot[]>([])
const selected = ref<Snapshot | null>(null)
const previewFiles = ref<HFile[]>([])
const loading = ref(false)
const previewLoading = ref(false)
const cmpMode = ref('batch')
const restoreOpen = ref(false)
const restoring = ref(false)
const activeFile = ref('')

async function refresh() {
  loading.value = true
  try {
    const r = await api.get<{ items: Snapshot[] }>('/api/history')
    snapshots.value = r.items || []
    if (snapshots.value.length && !selected.value) selectSnap(snapshots.value[0])
  } catch { toast('加载历史失败', 'error') }
  loading.value = false
}
onMounted(refresh)

async function selectSnap(s: Snapshot) {
  selected.value = s
  activeFile.value = ''
  await loadPreview()
}
async function loadPreview() {
  if (!selected.value) return
  previewLoading.value = true
  try {
    const extra = cmpMode.value === 'batch' ? '&mode=batch' : `&mode=current`
    const r = await api.get<{ files: HFile[] }>(`/api/history/preview?at=${encodeURIComponent(selected.value.name)}${extra}`)
    previewFiles.value = r.files || []
    const changed = previewFiles.value.find(f => f.status !== 'same')
    if (changed && !activeFile.value) activeFile.value = changed.file
  } catch { toast('预览加载失败', 'warning') }
  previewLoading.value = false
}
watch(cmpMode, () => { activeIdx = 0; loadPreview() })

const changedFiles = computed(() => previewFiles.value.filter(f => f.status !== 'same'))
const currentFile = computed(() => previewFiles.value.find(f => f.file === activeFile.value) || null)
const confirmText = ref('')
const restoreMode = ref<'patch' | 'strict'>('patch')
const grouped = computed(() => {
  const m = new Map<string, Snapshot[]>()
  for (const s of snapshots.value) {
    const day = s.createdAt.slice(0, 10) || '未知日期'
    m.set(day, [...(m.get(day) || []), s])
  }
  return [...m.entries()]
})
let activeIdx = 0

async function doRestore() {
  if (!selected.value) return
  if (restoreMode.value === 'strict' && confirmText.value !== 'DELETE') return toast('请输入 DELETE 确认整库回滚', 'warning')
  restoring.value = true
  try {
    await api.post('/api/history/restore', {
      at: selected.value.name, mode: restoreMode.value, confirm: restoreMode.value === 'strict' ? 'DELETE' : '',
    })
    toast('已恢复，刷新数据后生效', 'success')
    restoreOpen.value = false
    confirmText.value = ''
    await api.post('/api/md/reload', {}).catch(() => {})
    window.location.reload()
  } catch { toast('恢复失败', 'error') }
  restoring.value = false
}
function statusText(s: string) { return { changed: '已修改', added: '新增', removed: '删除', same: '无变化' }[s] || s }
function fmtBytes(n: number) { return n < 1024 ? n + ' B' : (n / 1024).toFixed(1) + ' KB' }
function simpleDiff(before: string, after: string) {
  // 行级 LCS 简化版：标记增删行
  const a = (before || '').split('\n'), b = (after || '').split('\n')
  const n = a.length, m = b.length
  const dp: number[][] = Array.from({ length: n + 1 }, () => new Array(m + 1).fill(0))
  for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--)
    dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1])
  const out: { type: string; text: string }[] = []
  let i = 0, j = 0
  while (i < n && j < m) {
    if (a[i] === b[j]) { out.push({ type: 'same', text: a[i] }); i++; j++ }
    else if (dp[i + 1][j] >= dp[i][j + 1]) { out.push({ type: 'del', text: a[i] }); i++ }
    else { out.push({ type: 'add', text: b[j] }); j++ }
  }
  while (i < n) { out.push({ type: 'del', text: a[i++] }); }
  while (j < m) { out.push({ type: 'add', text: b[j++] }); }
  return out
}
const currentDiff = computed(() => {
  const f = currentFile.value
  return f ? simpleDiff(f.before || '', f.after || '') : []
})
</script>

<template>
  <div class="hist-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><History :size="22" /> 历史版本</h1>
        <p class="page-sub">每次保存前的快照。查看行级差异、恢复单个文件或整批撤销。恢复会产生新版本记录。</p>
      </div>
      <div class="head-actions">
        <select v-model="cmpMode" class="select" @change="loadPreview">
          <option value="batch">本次保存变更</option>
          <option value="current">对比当前内容</option>
          <option value="prev">对比上一版本</option>
        </select>
        <button class="btn" :disabled="loading" @click="refresh"><RefreshCw :size="15" /> 刷新</button>
      </div>
    </div>

    <div class="hist-grid">
      <!-- 左：时间轴 -->
      <div class="card timeline">
        <div class="tl-head">版本时间轴 <span>{{ snapshots.length }}</span></div>
        <div class="tl-scroll">
          <template v-for="(group, gi) in grouped" :key="gi">
            <div class="tl-day">{{ group[0] }}</div>
            <button v-for="s in group[1]" :key="s.name" class="tl-item" :class="{ active: selected?.name === s.name }" @click="selectSnap(s)">
              <div class="tl-dot"></div>
              <div class="tl-info">
                <div class="tl-time">{{ s.createdAt.slice(11) }}</div>
                <div class="tl-meta"><User :size="11" /> {{ s.user || '外部修改' }} · {{ s.files }} 文件</div>
              </div>
            </button>
          </template>
          <div v-if="!snapshots.length" class="tl-empty">暂无历史快照</div>
        </div>
      </div>

      <!-- 右：文件 + 差异 -->
      <div class="card diff-pane">
        <template v-if="selected">
          <div class="diff-head">
            <div><strong>{{ selected.createdAt }}</strong><span class="muted"> · {{ selected.user || '外部修改' }}（{{ selected.role || 'external' }}）</span></div>
            <button class="btn btn-sm btn-primary" :disabled="restoring" @click="restoreOpen = true"><RotateCcw :size="14" /> 恢复</button>
          </div>
          <div class="diff-body">
            <div class="file-list">
              <button v-for="f in changedFiles" :key="f.file" class="file-item" :class="{ active: currentFile?.file === f.file }" @click="activeFile = f.file">
                <component :is="f.status === 'added' ? Plus : f.status === 'removed' ? Minus : FileText" :size="13" :class="`st-${f.status}`" />
                <span class="file-name">{{ f.file }}</span>
                <span class="file-status" :class="`st-${f.status}`">{{ statusText(f.status) }}</span>
              </button>
              <div v-if="!changedFiles.length" class="file-empty">该快照没有检测到变更</div>
            </div>
            <div class="diff-content">
              <template v-if="currentFile">
                <div class="diff-file-head">{{ currentFile.file }} <span class="file-status" :class="`st-${currentFile.status}`">{{ statusText(currentFile.status) }}</span></div>
                <div class="diff-lines">
                  <div v-for="(ln, idx) in currentDiff" :key="idx" class="diff-line" :class="`dl-${ln.type}`">
                    <span class="dl-mark">{{ ln.type === 'add' ? '+' : ln.type === 'del' ? '-' : ' ' }}</span><code>{{ ln.text || ' ' }}</code>
                  </div>
                </div>
              </template>
              <div v-else class="diff-placeholder"><GitCompare :size="30" :stroke-width="1.4" /><span>选择左侧文件查看行级差异</span></div>
            </div>
          </div>
        </template>
        <div v-else class="empty"><History :size="34" :stroke-width="1.4" /><div class="empty-title">选择左侧版本查看差异</div></div>
      </div>
    </div>

    <!-- 恢复对话框 -->
    <Modal :open="restoreOpen" title="恢复历史版本" desc="patch 模式安全：只覆盖快照记录的文件，不删除其他内容" @close="restoreOpen = false">
      <div class="restore-opts">
        <label class="restore-opt" :class="{ on: restoreMode === 'patch' }"><input type="radio" v-model="restoreMode" value="patch" /><div><strong>安全恢复（推荐）</strong><p>只覆盖这次快照里记录的改动文件，其他内容不动。可恢复单个文件。</p></div></label>
        <label class="restore-opt" :class="{ on: restoreMode === 'strict' }"><input type="radio" v-model="restoreMode" value="strict" /><div><strong>整库回滚（危险）</strong><p>会把快照里没有的文件也删除。快照是增量记录，此操作可能删除大量内容。</p></div></label>
      </div>
      <label v-if="restoreMode === 'strict'" class="field" style="margin-top:14px"><span>输入 <b>DELETE</b> 以确认</span><input v-model="confirmText" class="input" placeholder="DELETE" /></label>
      <div class="warn-inline"><AlertTriangle :size="15" /> 恢复前系统会自动完整备份当前内容。</div>
      <template #footer><span class="spacer"></span><button class="btn" @click="restoreOpen = false">取消</button><button class="btn btn-primary" :disabled="restoring" @click="doRestore"><Check :size="15" /> 确认恢复</button></template>
    </Modal>
  </div>
</template>

<style scoped>
.hist-page { padding: 26px 32px; height: 100%; display: flex; flex-direction: column; box-sizing: border-box; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 18px; flex: none; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; }
.page-title svg { color: var(--accent); }
.page-sub { color: var(--text-secondary); margin-top: 5px; }
.head-actions { display: flex; gap: 8px; }
.select { width: auto; min-width: 140px; }
.hist-grid { display: grid; grid-template-columns: 280px 1fr; gap: 14px; flex: 1; min-height: 0; }
.timeline, .diff-pane { overflow: hidden; display: flex; flex-direction: column; }
.tl-head { padding: 12px 14px; border-bottom: 1px solid var(--border); font-weight: 600; font-size: var(--fs-base); }
.tl-head span { color: var(--text-tertiary); font-weight: 400; }
.tl-scroll { flex: 1; overflow-y: auto; padding: 6px; }
.tl-day { padding: 8px 10px 4px; font-size: var(--fs-xs); color: var(--text-tertiary); font-weight: 600; }
.tl-item { display: flex; gap: 9px; width: 100%; padding: 8px 10px; border: none; border-radius: var(--radius-sm); background: transparent; cursor: pointer; text-align: left; }
.tl-item:hover { background: var(--surface-hover); }
.tl-item.active { background: var(--accent-soft); }
.tl-dot { width: 8px; height: 8px; border-radius: 50%; background: var(--border-strong); margin-top: 4px; flex: none; }
.tl-item.active .tl-dot { background: var(--accent); }
.tl-info { min-width: 0; }
.tl-time { font-size: var(--fs-sm); font-weight: 600; }
.tl-meta { display: flex; align-items: center; gap: 4px; font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 2px; }
.tl-empty { padding: 30px 10px; text-align: center; color: var(--text-tertiary); }
.diff-head { display: flex; align-items: center; justify-content: space-between; padding: 11px 16px; border-bottom: 1px solid var(--border); background: var(--surface-sub); }
.muted { color: var(--text-tertiary); font-weight: 400; font-size: var(--fs-sm); }
.diff-body { flex: 1; display: grid; grid-template-columns: 200px 1fr; min-height: 0; }
.file-list { border-right: 1px solid var(--border); overflow-y: auto; padding: 6px; }
.file-item { display: flex; align-items: center; gap: 6px; width: 100%; padding: 7px 8px; border: none; border-radius: var(--radius-sm); background: transparent; cursor: pointer; font-size: var(--fs-sm); text-align: left; }
.file-item:hover { background: var(--surface-hover); }
.file-item.active { background: var(--accent-soft); }
.file-name { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.file-status { font-size: var(--fs-xs); padding: 1px 5px; border-radius: 4px; background: var(--surface-hover); color: var(--text-secondary); white-space: nowrap; }
.st-changed, .st-added { color: var(--success); }
.st-removed { color: var(--danger); }
.file-empty { padding: 20px 10px; text-align: center; color: var(--text-tertiary); font-size: var(--fs-sm); }
.diff-content { overflow: auto; display: flex; flex-direction: column; }
.diff-file-head { padding: 10px 14px; border-bottom: 1px solid var(--border); font-size: var(--fs-sm); font-weight: 600; position: sticky; top: 0; background: var(--surface); }
.diff-lines { font-family: var(--font-mono); font-size: var(--fs-sm); line-height: 1.6; }
.diff-line { display: flex; }
.dl-mark { width: 22px; flex: none; text-align: center; color: var(--text-tertiary); user-select: none; }
.diff-line code { flex: 1; white-space: pre-wrap; word-break: break-all; padding-right: 12px; }
.dl-add { background: var(--success-soft); }
.dl-add .dl-mark { color: var(--success); }
.dl-del { background: var(--danger-soft); }
.dl-del .dl-mark { color: var(--danger); }
.diff-placeholder { flex: 1; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; color: var(--text-tertiary); }
.restore-opts { display: flex; flex-direction: column; gap: 10px; }
.restore-opt { display: flex; gap: 10px; padding: 12px; border: 1px solid var(--border); border-radius: var(--radius); cursor: pointer; }
.restore-opt.on { border-color: var(--accent-border); background: var(--accent-soft); }
.restore-opt p { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 3px; line-height: 1.5; }
.field { display: flex; flex-direction: column; gap: 6px; }
.field > span { font-size: var(--fs-sm); color: var(--text-secondary); }
.warn-inline { display: flex; align-items: center; gap: 7px; margin-top: 12px; color: var(--warning); font-size: var(--fs-sm); }
@media (max-width: 860px) { .hist-page { padding: 18px 14px; } .hist-grid { grid-template-columns: 1fr; } .diff-body { grid-template-columns: 1fr; } }
</style>
