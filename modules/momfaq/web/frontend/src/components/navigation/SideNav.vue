<script setup lang="ts">
// 侧栏：墨黑底、5 个入口、一列到底。
// 不做分组折叠——产品只有一条主线：找问题 → 看答案 → 维护答案。
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import {
  Home, BookOpenText, History, Wrench, Settings2,
  PanelLeftClose, PanelLeftOpen, type LucideIcon,
} from 'lucide-vue-next'
import { navItems } from '@/app/router/nav'
import { useAuthStore } from '@/stores/auth'
import { useWorkbenchStore } from '@/stores/workbench'

const props = defineProps<{ collapsed: boolean }>()
const emit = defineEmits<{ 'update:collapsed': [v: boolean] }>()

const route = useRoute()
const auth = useAuthStore()
const wb = useWorkbenchStore()

const iconMap: Record<string, LucideIcon> = {
  '/': Home,
  '/faq': BookOpenText,
  '/recent-changes': History,
  '/maintain': Wrench,
  '/system': Settings2,
}

// 维护待办：待审核 + 未发布草稿。侧栏只提示数量，不展开成菜单。
const pending = computed(() => {
  let n = 0
  for (const it of wb.items) {
    const tr = wb.trOf(it)
    if (!tr.q.trim()) continue
    if (tr.status === 'review' || tr.status === 'draft') n++
  }
  return n
})

const items = computed(() => navItems.filter(it => !it.admin || auth.isAdmin))

function isActive(to: string) {
  if (to === '/') return route.path === '/'
  if (to === '/faq') return route.path.startsWith('/faq')
  return route.path === to || route.path.startsWith(to + '/')
}
</script>

<template>
  <aside class="sidebar" :class="{ collapsed }">
    <RouterLink to="/" class="side-brand" :title="collapsed ? 'MOM FAQ' : undefined">
      <span class="brand-mark">M</span>
      <span v-if="!collapsed" class="brand-text">
        <span class="brand-name">MOM FAQ</span>
        <span class="brand-sub">问题知识库</span>
      </span>
    </RouterLink>

    <nav class="side-nav" aria-label="主导航">
      <RouterLink
        v-for="it in items" :key="it.to" :to="it.to"
        class="nav-item" :class="{ active: isActive(it.to) }"
        :title="collapsed ? it.label : it.hint"
      >
        <component :is="iconMap[it.to]" :size="17" :stroke-width="1.8" class="nav-icon" />
        <span v-if="!collapsed" class="nav-label">{{ it.label }}</span>
        <span v-if="!collapsed && it.to === '/maintain' && pending" class="nav-badge num">{{ pending > 99 ? '99+' : pending }}</span>
      </RouterLink>
    </nav>

    <div class="side-foot">
      <div v-if="!collapsed" class="foot-note">
        <span class="eyebrow">FAQ-first</span>
        <span class="foot-hint">遇到问题，先搜一下</span>
      </div>
      <button class="side-collapse" :title="collapsed ? '展开侧栏' : '收起侧栏'"
        @click="emit('update:collapsed', !collapsed)">
        <PanelLeftOpen v-if="collapsed" :size="16" />
        <PanelLeftClose v-else :size="16" />
      </button>
    </div>
  </aside>
</template>

<style scoped>
.sidebar {
  width: var(--sidebar-w); flex: none; height: 100%;
  background: var(--surface);
  border-right: 1px solid var(--border);
  display: flex; flex-direction: column;
  transition: width 180ms var(--ease);
  overflow: hidden;
}
.sidebar.collapsed { width: var(--sidebar-w-collapsed); }

.side-brand {
  height: var(--topbar-h); flex: none;
  display: flex; align-items: center; gap: 10px;
  padding: 0 16px;
  border-bottom: 1px solid var(--border);
}
.brand-mark {
  width: 28px; height: 28px; flex: none;
  display: flex; align-items: center; justify-content: center;
  background: var(--accent); color: #fff;
  font-family: var(--font-mono); font-size: 14px; font-weight: 700;
  border-radius: 6px;
  box-shadow: 0 2px 6px rgba(30, 95, 216, .28);
}
.brand-text { display: flex; flex-direction: column; min-width: 0; line-height: 1.3; }
.brand-name { font-size: 13.5px; font-weight: 700; letter-spacing: .01em; color: var(--text); }
.brand-sub { font-size: 10.5px; color: var(--text-tertiary); letter-spacing: .04em; }

.side-nav { flex: 1; padding: 14px 10px; display: flex; flex-direction: column; gap: 3px; }
.nav-item {
  position: relative;
  display: flex; align-items: center; gap: 11px;
  height: 40px; padding: 0 12px;
  border-radius: var(--radius-sm);
  color: var(--text-secondary); font-size: 13.5px; white-space: nowrap;
  transition: background 140ms var(--ease), color 140ms var(--ease);
}
.nav-item:hover { background: var(--surface-hover); color: var(--text); }
.nav-item.active { background: var(--accent-soft); color: var(--accent); font-weight: 600; }
.nav-icon { flex: none; }
.nav-label { flex: 1; overflow: hidden; text-overflow: ellipsis; }
.nav-badge {
  min-width: 18px; height: 17px; padding: 0 5px;
  display: inline-flex; align-items: center; justify-content: center;
  border-radius: 9px; background: var(--accent); color: #fff;
  font-size: 10px; font-weight: 600;
}

.side-foot {
  flex: none; padding: 12px 10px;
  border-top: 1px solid var(--border);
  display: flex; flex-direction: column; gap: 10px;
}
.foot-note { padding: 0 12px; display: flex; flex-direction: column; gap: 2px; }
.foot-note .eyebrow { color: var(--text-tertiary); }
.foot-hint { font-size: 11px; color: var(--text-tertiary); }
.side-collapse {
  height: 30px; border: 0; border-radius: var(--radius-sm);
  background: transparent; color: var(--text-tertiary); cursor: pointer;
  display: flex; align-items: center; justify-content: center;
}
.side-collapse:hover { background: var(--surface-hover); color: var(--text); }
</style>
