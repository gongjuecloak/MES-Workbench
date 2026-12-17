<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { Construction } from 'lucide-vue-next'

const route = useRoute()
const title = computed(() => (route.meta.title as string) || '该模块')
const phase = computed(() => route.meta.phase as number | undefined)
const group = computed(() => route.meta.group as string | undefined)
</script>
<template>
  <div class="ph-page">
    <div class="ph-crumb">{{ group }} / {{ title }}</div>
    <div class="card ph-card">
      <div class="ph-icon"><Construction :size="30" :stroke-width="1.5" /></div>
      <h2 class="ph-title">{{ title }}</h2>
      <p class="ph-desc">
        该页面已在信息架构中规划，将在
        <strong>Phase {{ phase || '后续' }}</strong>
        迁移。底层 API 与数据均已就绪，本轮交付的是 Phase 1 可运行骨架。
      </p>
      <div class="ph-note">所有现有功能仍在旧版工作台中完整可用，数据零丢失。</div>
    </div>
  </div>
</template>
<style scoped>
.ph-page { padding: 28px 32px; }
.ph-crumb { font-size: var(--fs-sm); color: var(--text-tertiary); margin-bottom: 18px; }
.ph-card { padding: 64px 32px; text-align: center; }
.ph-icon { color: var(--accent); display: flex; justify-content: center; }
.ph-title { font-size: var(--fs-xl); font-weight: 600; margin-top: 14px; }
.ph-desc { color: var(--text-secondary); margin-top: 10px; font-size: var(--fs-base); }
.ph-desc strong { color: var(--accent); }
.ph-note {
  display: inline-block; margin-top: 22px; padding: 7px 14px;
  background: var(--surface-sub); border: 1px solid var(--border);
  border-radius: var(--radius-sm); font-size: var(--fs-sm); color: var(--text-secondary);
}
</style>
