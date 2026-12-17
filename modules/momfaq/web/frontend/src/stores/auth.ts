import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { authApi, type MeInfo } from '@/services/api/auth'

export const useAuthStore = defineStore('auth', () => {
  const me = ref<MeInfo | null>(null)
  const loading = ref(true)
  const error = ref('')

  const isAdmin = computed(() => me.value?.role === 'admin')
  const canEdit = computed(() => isAdmin.value)
  const displayName = computed(() => me.value?.name || '')

  async function load() {
    loading.value = true
    error.value = ''
    try {
      me.value = await authApi.me()
    } catch {
      me.value = null
    } finally {
      loading.value = false
    }
  }

  return { me, loading, error, isAdmin, canEdit, displayName, load }
})
