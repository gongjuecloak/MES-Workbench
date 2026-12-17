<script setup lang="ts">
import { onMounted, onUnmounted } from 'vue'
import { X } from 'lucide-vue-next'

const props = withDefaults(defineProps<{
  open: boolean
  title?: string
  desc?: string
  wide?: boolean
  footer?: boolean
}>(), { title: '', desc: '', wide: false, footer: false })

const emit = defineEmits<{ close: [] }>()

function onKey(e: KeyboardEvent) { if (e.key === 'Escape' && props.open) emit('close') }
onMounted(() => window.addEventListener('keydown', onKey))
onUnmounted(() => window.removeEventListener('keydown', onKey))
</script>
<template>
  <Teleport to="body">
    <div v-if="open" class="overlay" @mousedown.self="emit('close')">
      <div class="modal" :class="{ 'modal-wide': wide }" role="dialog" aria-modal="true">
        <div class="modal-head">
          <div>
            <div class="modal-title">{{ title }}</div>
            <div v-if="desc" class="modal-desc">{{ desc }}</div>
          </div>
          <button class="icon-btn" title="关闭" @click="emit('close')"><X :size="18" /></button>
        </div>
        <div class="modal-body"><slot /></div>
        <div v-if="footer || $slots.footer" class="modal-foot"><slot name="footer" /></div>
      </div>
    </div>
  </Teleport>
</template>
