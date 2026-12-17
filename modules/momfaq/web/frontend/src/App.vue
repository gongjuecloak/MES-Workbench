<script setup lang="ts">
import ToastStack from '@/components/ui/ToastStack.vue'
import CommandPalette from '@/components/common/CommandPalette.vue'
</script>
<template>
  <RouterView />
  <ToastStack />
  <CommandPalette />
</template>
