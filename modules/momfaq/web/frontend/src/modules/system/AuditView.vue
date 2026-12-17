<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { ScrollText, Search, Download, RefreshCw, Shield, User, Clock3 } from 'lucide-vue-next'
import { api } from '@/services/api/client'
import { toast } from '@/components/ui/toast'

interface AuditEntry { time: string; user: string; role: string; act: string; path: string }
const entries = ref<AuditEntry[]>([])
const q = ref('')
const actFilter = ref('')
const loading = ref(false)

const filtered = computed(() => entries.value.filter(e =>
  (!q.value || (e.user + e.act + e.path).toLowerCase().includes(q.value.toLowerCase())) &&
  (!actFilter.value || e.act.includes(actFilter.value))))

const actKinds = computed(() => {
  const m = new Map<string, number>()
  for (const e of entries.value) {
    const k = e.act.split(' ')[0].replace(/[^a-zA-Z]/g, '') || e.act.slice(0, 8)
    m.set(k, (m.get(k) || 0) + 1)
  }
  return [...m.entries()].sort((a, b) => b[1] - a[1]).slice(0, 10)
})

async function refresh() {
  loading.value = true
  try {
    const r = await api.get<{ entries: AuditEntry[] }>('/api/audit')
    entries.value = r.entries || []
  } catch { toast('加载审计记录失败', 'error') }
  loading.value = false
}
onMounted(refresh)

async function exportCsv() {
  try {
    // 后端返回带 BOM 的 CSV 文本
    const csv = await api.get<string>('/api/audit/export')
    const blob = new Blob([csv.startsWith('\uFEFF') ? csv : '\uFEFF' + csv], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a'); a.href = url; a.download = '操作审计.csv'; a.click()
    URL.revokeObjectURL(url)
    toast('审计 CSV 已导出', 'success')
  } catch { toast('导出失败', 'error') }
}
</script>

<template>
  <div class="audit-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><ScrollText :size="22" /> 操作审计</h1>
        <p class="page-sub">记录所有写操作（保存/删除/用户管理/恢复等），仅管理员可见。最近 400 条。</p>
      </div>
      <div class="head-actions">
        <div class="search-box"><Search :size="15" /><input v-model="q" placeholder="搜索操作人/动作…" /></div>
        <button class="btn" :disabled="loading" @click="refresh"><RefreshCw :size="15" /> 刷新</button>
        <button class="btn btn-primary" @click="exportCsv"><Download :size="15" /> 导出 CSV</button>
      </div>
    </div>

    <div v-if="actKinds.length" class="kind-chips">
      <button :class="{ on: !actFilter }" @click="actFilter = ''">全部 {{ entries.length }}</button>
      <button v-for="[k, n] in actKinds" :key="k" :class="{ on: actFilter === k }" @click="actFilter = k">{{ k }} {{ n }}</button>
    </div>

    <div class="card audit-list">
      <div v-for="(e, idx) in filtered" :key="idx" class="audit-row">
        <div class="audit-time"><Clock3 :size="13" /> {{ e.time }}</div>
        <div class="audit-user"><User :size="13" /> {{ e.user }} <span class="role-tag">{{ e.role }}</span></div>
        <div class="audit-act"><Shield :size="13" /> {{ e.act }}</div>
        <div class="audit-path" :title="e.path">{{ e.path }}</div>
      </div>
      <div v-if="!filtered.length" class="empty"><ScrollText :size="34" :stroke-width="1.4" /><div class="empty-title">暂无审计记录</div></div>
    </div>
  </div>
</template>

<style scoped>
.audit-page { padding: 26px 32px; max-width: 1200px; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 18px; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; }
.page-title svg { color: var(--accent); }
.page-sub { color: var(--text-secondary); margin-top: 5px; }
.head-actions { display: flex; gap: 8px; }
.search-box { display: flex; align-items: center; gap: 7px; height: var(--control-h); padding: 0 10px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); color: var(--text-tertiary); }
.search-box input { border: none; outline: none; background: transparent; width: 170px; }
.kind-chips { display: flex; gap: 6px; flex-wrap: wrap; margin-bottom: 12px; }
.kind-chips button { height: 28px; padding: 0 10px; border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--surface); color: var(--text-secondary); font-size: var(--fs-sm); cursor: pointer; }
.kind-chips button.on { background: var(--accent-soft); border-color: var(--accent-border); color: var(--accent); font-weight: 600; }
.audit-list { overflow: hidden; }
.audit-row { display: grid; grid-template-columns: 160px 140px 180px 1fr; gap: 12px; align-items: center; padding: 10px 16px; border-bottom: 1px solid var(--border); font-size: var(--fs-sm); }
.audit-row:hover { background: var(--surface-sub); }
.audit-row:last-child { border-bottom: none; }
.audit-time, .audit-user, .audit-act { display: flex; align-items: center; gap: 5px; }
.audit-time, .audit-path { color: var(--text-tertiary); }
.audit-path { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--font-mono); font-size: var(--fs-xs); }
.role-tag { padding: 0 5px; border-radius: 4px; background: var(--surface-hover); font-size: var(--fs-xs); }
@media (max-width: 900px) { .audit-page { padding: 18px 14px; } .page-head { flex-direction: column; } .audit-row { grid-template-columns: 1fr; gap: 4px; } }
</style>
