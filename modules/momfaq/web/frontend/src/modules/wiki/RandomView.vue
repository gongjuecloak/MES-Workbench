<script setup lang="ts">
// 随机知识：从当前知识库随机打开一条，用于日常巡检与温习。
import { onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { useWorkbenchStore } from '@/stores/workbench'

const router = useRouter()
const wb = useWorkbenchStore()

onMounted(() => {
  const pool = wb.items
  if (!pool.length) { router.replace('/faq'); return }
  const pick = pool[Math.floor(Math.random() * pool.length)]
  router.replace(`/faq/${pick.id}`)
})
</script>

<template>
  <div class="empty" style="padding:60px 0">
    <div class="empty-title">正在为你挑一条知识…</div>
  </div>
</template>
