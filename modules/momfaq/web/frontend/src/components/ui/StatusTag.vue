<script setup lang="ts">
import { computed } from 'vue'
// FAQ 语境下的状态文案：草稿叫「完善中」，发布叫「已解决」。
const props = defineProps<{ status?: string }>()
const map: Record<string, { label: string; cls: string }> = {
  draft: { label: '完善中', cls: 'tag' },
  review: { label: '待审核', cls: 'tag tag-warning' },
  synced: { label: '已解决', cls: 'tag tag-success' },
  published: { label: '已解决', cls: 'tag tag-success' },
  archived: { label: '已归档', cls: 'tag' },
}
const cur = computed(() => map[props.status || ''] || { label: props.status || '完善中', cls: 'tag' })
</script>
<template>
  <span :class="cur.cls"><span class="dot" :style="{ background: 'currentColor' }"></span>{{ cur.label }}</span>
</template>
