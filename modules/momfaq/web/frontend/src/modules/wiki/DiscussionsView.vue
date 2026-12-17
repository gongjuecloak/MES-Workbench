<script setup lang="ts">
// 内容讨论总览：把散在各条知识下的讨论聚到一处，便于维护者巡查。
import { computed, onMounted, ref } from 'vue'
import { MessageSquare, CheckCircle2, ArrowRight, RefreshCw } from 'lucide-vue-next'
import { api } from '@/services/api/client'
import { useWorkbenchStore } from '@/stores/workbench'
import { toast } from '@/components/ui/toast'

interface Reply { id: number; content: string; createdBy: string; createdAt: string }
interface Talk {
  id: number; itemId: string; lang: string; title: string; content: string
  status: string; createdBy: string; createdAt: string; updatedAt: string
  replies?: Reply[]
}

const wb = useWorkbenchStore()
const talks = ref<Talk[]>([])
const loading = ref(false)
const filter = ref<'all' | 'open' | 'resolved'>('open')

async function load() {
  loading.value = true
  try {
    const r = await api.get<{ items: Talk[] }>('/api/discussions?limit=200', true)
    talks.value = r.items || []
  } catch (e) {
    toast('讨论加载失败：' + (e as Error).message, 'error')
  } finally {
    loading.value = false
  }
}

const list = computed(() => filter.value === 'all'
  ? talks.value
  : talks.value.filter(t => t.status === (filter.value === 'open' ? 'open' : 'resolved')))

const openCount = computed(() => talks.value.filter(t => t.status !== 'resolved').length)

function itemTitle(id: string) {
  const it = wb.items.find(i => i.id === id)
  return it ? wb.titleOf(it) : id
}
function fmt(s: string) { return (s || '').replace('T', ' ').slice(0, 16) }

onMounted(load)
</script>

<template>
  <div class="dp">
    <header class="dp-head">
      <div>
        <h1>内容讨论</h1>
        <p class="dp-sub">共 {{ talks.length }} 个讨论，{{ openCount }} 个待处理。讨论不会改动知识正文。</p>
      </div>
      <button class="btn btn-sm" :disabled="loading" @click="load"><RefreshCw :size="14" /> 刷新</button>
    </header>

    <div class="dp-filter">
      <button :class="{ on: filter === 'open' }" @click="filter = 'open'">待处理 {{ openCount }}</button>
      <button :class="{ on: filter === 'resolved' }" @click="filter = 'resolved'">已解决</button>
      <button :class="{ on: filter === 'all' }" @click="filter = 'all'">全部</button>
    </div>

    <div v-if="loading && !talks.length" class="muted" style="padding:30px">加载中…</div>
    <div v-else-if="!list.length" class="empty" style="padding:44px 0">
      <MessageSquare :size="24" />
      <div class="empty-title">没有{{ filter === 'resolved' ? '已解决' : '待处理' }}的讨论</div>
      <div class="empty-desc">在任意问题详情页底部的「讨论」区可以发起讨论。</div>
    </div>

    <div v-for="t in list" :key="t.id" class="dp-card card">
      <div class="dp-line">
        <span class="dp-status" :class="t.status">
          <CheckCircle2 v-if="t.status === 'resolved'" :size="12" />
          {{ t.status === 'resolved' ? '已解决' : '讨论中' }}
        </span>
        <b>{{ t.title }}</b>
        <span class="dp-meta">{{ t.createdBy }} · {{ fmt(t.createdAt) }} · {{ t.replies?.length || 0 }} 条回复</span>
        <router-link class="dp-go" :to="`/faq/${t.itemId}`">
          {{ itemTitle(t.itemId) }} <ArrowRight :size="12" />
        </router-link>
      </div>
      <p v-if="t.content" class="dp-content">{{ t.content }}</p>
    </div>
  </div>
</template>

<style scoped>
.dp { max-width: 1000px; margin: 0 auto; padding: 20px 32px 48px; }
.dp-head { display: flex; align-items: flex-start; gap: 16px; margin-bottom: 12px; }
.dp-head h1 { font-size: 24px; margin: 0 0 4px; font-weight: 600; }
.dp-sub { margin: 0; color: var(--text-tertiary); font-size: var(--fs-sm); }
.dp-head .btn { margin-left: auto; }
.dp-filter { display: flex; gap: 6px; margin-bottom: 14px; }
.dp-filter button { height: 30px; padding: 0 12px; border: 1px solid var(--border); background: var(--surface); border-radius: 99px; font-size: 12.5px; color: var(--text-secondary); cursor: pointer; }
.dp-filter button.on { background: var(--accent); border-color: var(--accent); color: #fff; }
.dp-card { padding: 12px 14px; margin-bottom: 10px; }
.dp-line { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.dp-status { display: inline-flex; align-items: center; gap: 4px; font-size: 11px; padding: 1px 8px; border-radius: 99px; background: var(--accent-soft); color: var(--accent); }
.dp-status.resolved { background: var(--success-soft); color: var(--success); }
.dp-meta { font-size: var(--fs-xs); color: var(--text-tertiary); }
.dp-go { margin-left: auto; font-size: 12px; color: var(--accent); text-decoration: none; display: inline-flex; align-items: center; gap: 4px; max-width: 340px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.dp-go:hover { text-decoration: underline; }
.dp-content { margin: 8px 0 0; font-size: var(--fs-sm); color: var(--text-secondary); white-space: pre-wrap; }
</style>
