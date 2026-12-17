<script setup lang="ts">
import { ref, onMounted, onUnmounted, watch } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { Menu, X } from 'lucide-vue-next'
import SideNav from '@/components/navigation/SideNav.vue'
import TopBar from '@/components/navigation/TopBar.vue'
import { useAuthStore } from '@/stores/auth'
import { useWorkbenchStore } from '@/stores/workbench'

const router = useRouter()
const route = useRoute()
const auth = useAuthStore()
const wb = useWorkbenchStore()
const embedded = window.parent !== window
const destinations = ['/', '/faq', '/recent-changes', '/maintain', '/resources/attachments', '/system']
function navigate(e: MessageEvent) {
  if (embedded && e.source === window.parent && e.data?.type === 'faq-navigate' && destinations.includes(e.data.path)) {
    void router.push(e.data.path)
  }
}
function syncMenu() {
  const path = destinations.find(p => route.path === p || route.path.startsWith(p + '/')) || '/maintain'
  if (embedded) window.parent.postMessage({ type: 'faq-active', path }, '*')
}
onMounted(() => { window.addEventListener('message', navigate); syncMenu() })
onUnmounted(() => window.removeEventListener('message', navigate))
watch(() => route.path, syncMenu)
const collapsed = ref(false)
const mobileNavOpen = ref(false)

function isMobile() { return window.innerWidth <= 768 }
onMounted(async () => {
  // 手机端侧栏靠 transform 滑出抽屉，内部保持展开显示完整菜单。
  const onResize = () => { if (!isMobile()) mobileNavOpen.value = false }
  window.addEventListener('resize', onResize)
  if (auth.loading) await auth.load()
  if (!auth.me) { router.push('/login'); return }
  if (!wb.data && !wb.loading) await wb.load()
})

// 权限守卫：admin 页面对非管理员关闭。
// 注意必须等登录信息加载完再判断——直接刷新/收藏夹进入管理员页面时，
// 守卫若在 me 还是空的时候执行，会把管理员本人都弹回首页。
watch(() => route.meta, async (meta) => {
  if (!meta.admin) return
  if (auth.loading) await auth.load()
  if (!auth.me) return // 未登录由 onMounted 统一送登录页
  if (!auth.isAdmin) router.push('/')
}, { immediate: true })

// 路由变化时关闭手机端抽屉
watch(() => route.fullPath, () => { mobileNavOpen.value = false })
</script>
<template>
  <div class="shell" :class="{ embedded }">
    <div v-if="!embedded" class="side-fixed" :class="{ 'mobile-open': mobileNavOpen }">
      <SideNav v-model:collapsed="collapsed" />
    </div>
    <div v-if="mobileNavOpen" class="mobile-backdrop" @click="mobileNavOpen = false"></div>
    <div class="main-col">
      <div v-if="!embedded" class="mobile-topbar">
        <button class="icon-btn" @click="mobileNavOpen = true"><Menu :size="20" /></button>
        <span class="mobile-brand">MOM FAQ</span>
      </div>
      <TopBar />
      <main class="content">
        <div v-if="wb.loading && !wb.data" class="loading-state">
          <div class="spinner"></div><span>正在加载工作台数据…</span>
        </div>
        <div v-else-if="wb.error" class="error-state">
          <span>数据加载失败：{{ wb.error }}</span>
          <button class="btn btn-sm" @click="wb.load()">重试</button>
        </div>
        <RouterView v-else />
      </main>
    </div>
  </div>
</template>
<style scoped>
.shell { display: flex; height: 100vh; overflow: hidden; }
.side-fixed { flex: none; height: 100%; }
.main-col { flex: 1; display: flex; flex-direction: column; min-width: 0; }
.content { flex: 1; overflow: auto; background: var(--bg); }
.content > * { min-height: 100%; }
.mobile-topbar, .mobile-backdrop { display: none; }
.loading-state, .error-state {
  display: flex; align-items: center; justify-content: center; gap: 12px;
  height: 100%; color: var(--text-secondary); font-size: 13px;
}
@media (max-width: 768px) {
  .side-fixed {
    position: fixed; left: 0; top: 0; bottom: 0; z-index: 60;
    transform: translateX(-100%); transition: transform .2s ease;
    box-shadow: var(--shadow-pop);
  }
  .side-fixed.mobile-open { transform: translateX(0); }
  .mobile-backdrop { display: block; position: fixed; inset: 0; z-index: 55; background: rgba(32,36,44,.4); }
  .mobile-topbar {
    display: flex; align-items: center; gap: 10px; height: 48px; flex: none;
    padding: 0 12px; background: var(--surface); border-bottom: 1px solid var(--border);
  }
  .mobile-brand { font-size: 14px; font-weight: 600; }
}
</style>
