import { defineStore } from 'pinia'
import { ref } from 'vue'

export const useUiStore = defineStore('ui', () => {
  const cmdkOpen = ref(false)
  function openCmdk() { cmdkOpen.value = true }
  function closeCmdk() { cmdkOpen.value = false }
  function toggleCmdk() { cmdkOpen.value = !cmdkOpen.value }
  return { cmdkOpen, openCmdk, closeCmdk, toggleCmdk }
})
