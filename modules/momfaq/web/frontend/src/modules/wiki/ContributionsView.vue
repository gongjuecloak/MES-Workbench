<script setup lang="ts">
// 用户贡献：按人查看真实操作记录（来自 activity_events，不做推断）。
import { computed, onMounted, ref, watch } from 'vue'
import { Users, Pencil, Plus, Languages, RefreshCw } from 'lucide-vue-next'
import { api } from '@/services/api/client'
import { toast } from '@/components/ui/toast'

interface Activity {
  id: number; type: string; itemId: string; lang: string; actor: string
  summary?: string; minor: boolean; q: string; category: string; createdAt: string
}

const items = ref<Activity[]>([])
const actors = ref<string[]>([])
const loading = ref(false)
const days = ref(30)
const actor = ref('')

async function load() {
  loading.value = true
  try {
    const qs = new URLSearchParams({ days: String(days.value), limit: '250' })
    if (actor.value) qs.set('actor', actor.value)
    const r = await api.get<{ items: Activity[]; actors: string[] }>(`/api/recent-changes?${qs}`, true)
    items.value = r.items || []
    actors.value = r.actors || []
  } catch (e) {
    toast('贡献记录加载失败：' + (e as Error).message, 'error')
  } finally {
    loading.value = false
  }
}
watch([days, actor], load)
onMounted(load)

const stats = computed(() => {
  const m: Record<string, number> = {}
  for (const a of items.value) {
    if (!a.actor) continue
    m[a.actor] = (m[a.actor] || 0) + 1
  }
  return Object.entries(m).sort((a, b) => b[1] - a[1])
})

const byType = computed(() => {
  const m: Record<string, number> = { create: 0, edit: 0, translate: 0, review: 0, publish: 0 }
  for (const a of items.value) if (a.type in m) m[a.type]++
  return m
})

const TYPE_TEXT: Record<string, string> = {
  create: '新建', edit: '修改', translate: '翻译', review: '提交审核',
  publish: '发布', delete: '删除', restore: '恢复', category: '分类调整', tag: '标签调整',
}
function fmt(s: string) { return (s || '').replace('T', ' ').slice(0, 16) }
</script>

<template>
  <div class="ct">
    <header class="ct-head">
      <div>
        <h1>用户贡献</h1>
        <p class="ct-sub">基于真实操作事件统计，不做「按更新时间推断」。</p>
      </div>
      <button class="btn btn-sm" :disabled="loading" @click="load"><RefreshCw :size="14" /> 刷新</button>
    </header>

    <div class="ct-bar card">
      <span class="lb">时间</span>
      <div class="seg">
        <button v-for="d in [7, 14, 30, 90]" :key="d" :class="{ on: days === d }" @click="days = d">{{ d }} 天</button>
      </div>
      <span class="lb">用户</span>
      <select v-model="actor" class="select">
        <option value="">全部</option>
        <option v-for="a in actors" :key="a" :value="a">{{ a }}</option>
      </select>
    </div>

    <div class="ct-stats">
      <div class="card stat"><Users :size="16" /><div><b>{{ stats.length }}</b><span>活跃用户</span></div></div>
      <div class="card stat"><Plus :size="16" /><div><b>{{ byType.create }}</b><span>新建</span></div></div>
      <div class="card stat"><Pencil :size="16" /><div><b>{{ byType.edit }}</b><span>修改</span></div></div>
      <div class="card stat"><Languages :size="16" /><div><b>{{ byType.translate }}</b><span>翻译</span></div></div>
    </div>

    <div class="ct-actors" v-if="stats.length">
      <button v-for="[name, n] in stats" :key="name" class="actor" :class="{ on: actor === name }"
        @click="actor = actor === name ? '' : name">
        <span class="avatar">{{ name.slice(0, 1).toUpperCase() }}</span>
        <span class="aname">{{ name }}</span>
        <span class="acount">{{ n }}</span>
      </button>
    </div>

    <div v-if="loading && !items.length" class="muted" style="padding:30px">加载中…</div>
    <div v-else-if="!items.length" class="empty" style="padding:40px 0">
      <div class="empty-title">这个时间范围内没有贡献记录</div>
    </div>

    <div class="ct-list">
      <div v-for="a in items" :key="a.id" class="ct-row">
        <span class="ct-type" :class="a.type">{{ TYPE_TEXT[a.type] || a.type }}</span>
        <router-link class="ct-title" :to="`/faq/${a.itemId}`">{{ a.q || a.itemId }}</router-link>
        <span class="ct-meta">{{ a.category }} · {{ a.summary || '—' }}</span>
        <span class="ct-by">{{ a.actor }}</span>
        <span class="ct-time">{{ fmt(a.createdAt) }}</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.ct { max-width: 1100px; margin: 0 auto; padding: 20px 32px 48px; }
.ct-head { display: flex; align-items: flex-start; gap: 16px; margin-bottom: 14px; }
.ct-head h1 { font-size: 24px; margin: 0 0 4px; font-weight: 600; }
.ct-sub { margin: 0; color: var(--text-tertiary); font-size: var(--fs-sm); }
.ct-head .btn { margin-left: auto; }
.ct-bar { display: flex; align-items: center; gap: 10px; padding: 10px 12px; flex-wrap: wrap; margin-bottom: 12px; }
.ct-bar .select { width: auto; min-width: 140px; }
.lb { font-size: var(--fs-xs); color: var(--text-tertiary); }
.seg { display: inline-flex; border: 1px solid var(--border); border-radius: var(--radius); overflow: hidden; }
.seg button { height: 28px; padding: 0 10px; border: 0; border-right: 1px solid var(--border); background: var(--surface); font-size: 12px; color: var(--text-secondary); cursor: pointer; }
.seg button:last-child { border-right: 0; }
.seg button.on { background: var(--accent-soft); color: var(--accent); }
.ct-stats { display: grid; grid-template-columns: repeat(4, 1fr); gap: 10px; margin-bottom: 12px; }
.stat { display: flex; align-items: center; gap: 10px; padding: 12px; color: var(--text-tertiary); }
.stat b { display: block; font-size: 19px; color: var(--text); line-height: 1.2; }
.stat span { font-size: var(--fs-xs); }
.ct-actors { display: flex; gap: 8px; flex-wrap: wrap; margin-bottom: 12px; }
.actor { display: inline-flex; align-items: center; gap: 8px; padding: 5px 12px 5px 5px; border: 1px solid var(--border); background: var(--surface); border-radius: 99px; cursor: pointer; }
.actor.on { border-color: var(--accent); background: var(--accent-soft); }
.avatar { width: 24px; height: 24px; border-radius: 50%; background: var(--accent-soft); color: var(--accent); display: inline-flex; align-items: center; justify-content: center; font-size: 12px; font-weight: 600; }
.aname { font-size: 12.5px; color: var(--text); }
.acount { font-size: 11px; color: var(--text-tertiary); }
.ct-list { border: 1px solid var(--border); border-radius: var(--radius); overflow: hidden; }
.ct-row { display: flex; align-items: center; gap: 10px; padding: 8px 12px; border-bottom: 1px solid var(--border); font-size: var(--fs-sm); }
.ct-row:last-child { border-bottom: 0; }
.ct-row:hover { background: var(--surface-sub); }
.ct-type { flex: none; font-size: 11px; padding: 1px 7px; border-radius: 99px; background: var(--surface-hover); color: var(--text-secondary); }
.ct-type.create { background: var(--success-soft); color: var(--success); }
.ct-type.edit { background: var(--accent-soft); color: var(--accent); }
.ct-type.translate { background: #F1EDFD; color: #6D4AC7; }
.ct-title { color: var(--accent); text-decoration: none; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ct-meta { color: var(--text-tertiary); font-size: var(--fs-xs); flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ct-by { color: var(--text-secondary); font-size: var(--fs-xs); }
.ct-time { color: var(--text-tertiary); font-size: var(--fs-xs); font-variant-numeric: tabular-nums; }
@media (max-width: 720px) {
  .ct-stats { grid-template-columns: repeat(2, 1fr); }
  .ct-meta, .ct-by { display: none; }
}
</style>
