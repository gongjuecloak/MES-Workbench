<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Search, Plus, Bell, ChevronDown, UserCog } from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'
import { useUiStore } from '@/stores/ui'
import { useWorkbenchStore } from '@/stores/workbench'
import { toast } from '@/components/ui/toast'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const ui = useUiStore()
const wb = useWorkbenchStore()

const crumb = computed(() => [route.meta.group as string, route.meta.title as string].filter(Boolean))
const userOpen = ref(false)
const notifOpen = ref(false)

// 顶栏通知＝真实待办：待审核 / 复核超期 / 未发布草稿
const notify = computed(() => {
  let review = 0, overdue = 0, draft = 0
  for (const it of wb.items) {
    const tr = wb.trOf(it)
    if (!tr.q.trim()) continue
    if (tr.status === 'review') review++
    if (tr.status !== 'synced' && tr.status !== 'archived') draft++
    if (wb.overdueDays(it) > 0) overdue++
  }
  return { review, overdue, draft, total: review + overdue + draft }
})

const roleLabel = computed(() => ({ admin: '管理员', editor: '编辑', viewer: '只读' } as Record<string, string>)[auth.me?.role || ''] || '只读')


function quickNew() {
  if (!auth.canEdit) return toast('当前账号为只读权限', 'warning')
  router.push('/faq/new')
}
</script>

<template>
  <header class="topbar">
    <div class="crumbs">
      <span v-for="(c, i) in crumb" :key="i" class="crumb" :class="{ last: i === crumb.length - 1 }">
        {{ c }}<span v-if="i < crumb.length - 1" class="crumb-sep">/</span>
      </span>
    </div>

    <div class="top-actions">
      <button class="tb-search" @click="ui.openCmdk()" title="搜索问题（Ctrl K）">
        <Search :size="15" /><span class="tb-ph">搜索问题、错误提示…</span><kbd>Ctrl K</kbd>
      </button>

      <button class="btn btn-sm btn-accent tb-new" @click="quickNew">
        <Plus :size="15" /> 新建问题
      </button>

      <div class="notif-wrap">
        <button class="icon-btn notif-btn" :title="notify.total ? `${notify.total} 项待处理` : '暂无待处理'"
          @click="notifOpen = !notifOpen">
          <Bell :size="17" />
          <span v-if="notify.total" class="notif-dot num">{{ notify.total > 99 ? '99+' : notify.total }}</span>
        </button>
        <div v-if="notifOpen" class="pop" @mouseleave="notifOpen = false">
          <div class="pop-head">
            <span class="eyebrow">待处理</span>
            <span class="num">{{ notify.total }}</span>
          </div>
          <button v-if="notify.review" class="pop-row" @click="notifOpen = false; router.push('/content/review')">
            <span class="dot wait"></span> 待审核 <span class="num">{{ notify.review }}</span> 条
          </button>
          <button v-if="notify.overdue" class="pop-row" @click="notifOpen = false; router.push('/content/recycle')">
            <span class="dot danger"></span> 复核超期 <span class="num">{{ notify.overdue }}</span> 条
          </button>
          <button v-if="notify.draft" class="pop-row" @click="notifOpen = false; router.push('/content/review')">
            <span class="dot"></span> 未发布草稿 <span class="num">{{ notify.draft }}</span> 条
          </button>
          <div v-if="!notify.total" class="pop-empty">没有待处理事项，一切都在正轨</div>
        </div>
      </div>

      <div class="top-sep"></div>

      <div class="user-wrap">
        <button class="user-btn" @click="userOpen = !userOpen">
          <span class="avatar">{{ auth.displayName.slice(0, 1).toUpperCase() || 'U' }}</span>
          <span class="user-meta">
            <span class="user-name">{{ auth.displayName || '用户' }}</span>
            <span class="user-role">{{ roleLabel }}</span>
          </span>
          <ChevronDown :size="14" class="user-caret" />
        </button>
        <div v-if="userOpen" class="pop pop-user" @mouseleave="userOpen = false">
          <button class="pop-row" @click="userOpen = false; router.push('/system/config')">
            <UserCog :size="15" /> 账号设置
          </button>
        </div>
      </div>
    </div>
  </header>
</template>

<style scoped>
.topbar {
  height: var(--topbar-h); flex: none;
  background: var(--surface); border-bottom: 1px solid var(--border);
  display: flex; align-items: center; justify-content: space-between;
  padding: 0 24px; gap: 16px;
}
.crumbs { display: flex; align-items: center; gap: 7px; min-width: 0; }
.crumb {
  font-size: 11px; font-family: var(--font-mono); letter-spacing: .1em; text-transform: uppercase;
  color: var(--text-tertiary); white-space: nowrap;
}
.crumb.last { color: var(--text); font-weight: 600; }
.crumb-sep { margin-left: 7px; color: var(--border-strong); }

.top-actions { display: flex; align-items: center; gap: 10px; }
.tb-search {
  display: flex; align-items: center; gap: 8px;
  width: 268px; height: var(--control-h); padding: 0 11px;
  border: 1px solid var(--border); border-radius: var(--radius-sm);
  background: var(--surface-sub); color: var(--text-tertiary);
  font-size: var(--fs-sm); cursor: pointer; text-align: left;
  transition: border-color var(--dur) var(--ease), background var(--dur) var(--ease);
}
.tb-search:hover { border-color: var(--accent-border); background: var(--surface); color: var(--text-secondary); }
.tb-ph { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tb-search kbd {
  padding: 1px 5px; border: 1px solid var(--border-strong); border-radius: 2px;
  font-size: 9.5px; font-family: var(--font-mono); color: var(--text-tertiary);
  background: var(--surface);
}
.top-sep { width: 1px; height: 22px; background: var(--border); }

.notif-wrap, .user-wrap { position: relative; }
.notif-btn { position: relative; }
.notif-dot {
  position: absolute; top: 1px; right: 0; min-width: 16px; height: 16px; padding: 0 4px;
  display: flex; align-items: center; justify-content: center;
  border-radius: 8px; background: var(--accent); color: #fff;
  font-size: 9.5px; font-weight: 700; line-height: 1;
  border: 2px solid var(--surface);
}

.pop {
  position: absolute; right: 0; top: calc(100% + 8px); z-index: 40;
  min-width: 232px; padding: 6px;
  background: var(--surface); border: 1px solid var(--border-strong);
  border-radius: var(--radius); box-shadow: var(--shadow-pop);
}
.pop-head {
  display: flex; align-items: center; justify-content: space-between;
  padding: 8px 10px 6px; color: var(--text-secondary); font-size: var(--fs-sm);
}
.pop-row {
  display: flex; align-items: center; gap: 8px; width: 100%;
  height: 34px; padding: 0 10px; border: 0; border-radius: var(--radius-sm);
  background: transparent; color: var(--text); font-size: var(--fs-base);
  cursor: pointer; text-align: left; white-space: nowrap;
}
.pop-row:hover { background: var(--surface-hover); }
.pop-user { min-width: 168px; }
.pop-empty { padding: 14px 10px; color: var(--text-tertiary); font-size: var(--fs-sm); }
.dot.wait { background: var(--warning); }
.dot.danger { background: var(--danger); }
.dot { background: var(--text-tertiary); }

.user-btn {
  display: flex; align-items: center; gap: 9px; height: 38px;
  padding: 0 8px; border: 0; border-radius: var(--radius-sm);
  background: transparent; cursor: pointer;
}
.user-btn:hover { background: var(--surface-hover); }
.avatar {
  width: 28px; height: 28px; border-radius: 6px; background: var(--accent);
  color: #fff; font-size: 12px; font-weight: 700; font-family: var(--font-mono);
  display: flex; align-items: center; justify-content: center;
}
.user-meta { display: flex; flex-direction: column; align-items: flex-start; line-height: 1.25; }
.user-name { font-size: 12.5px; font-weight: 600; }
.user-role { font-size: 10px; color: var(--text-tertiary); }
.user-caret { color: var(--text-tertiary); }

@media (max-width: 1100px) {
  .tb-search { width: 180px; }
  .tb-search kbd { display: none; }
}
@media (max-width: 860px) {
  .topbar { padding: 0 12px; }
  .tb-new { display: none; }
  .tb-search { width: 44px; padding: 0; justify-content: center; }
  .tb-ph, .user-meta { display: none; }
}
</style>
