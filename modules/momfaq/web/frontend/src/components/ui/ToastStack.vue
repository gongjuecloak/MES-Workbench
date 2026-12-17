<script setup lang="ts">
import { toasts } from './toast'
</script>
<template>
  <div class="toast-stack">
    <div v-for="t in toasts.items" :key="t.id" class="toast" :class="`toast-${t.kind}`">{{ t.msg }}</div>
  </div>
</template>
