<script setup lang="ts">
// 系统管理枢纽：账号、审计、配置、日志都在这里进入。
// 与「知识维护」分开，是为了让内容维护者看不到也用不到系统设置。
import { computed } from 'vue'
import {
  Users, ScrollText, Settings2, FileText, History, ShieldCheck,
  ChevronRight, ArrowRight, Database,
} from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()

const items = computed(() => [
  { label: '用户与权限', hint: '添加或移除知识库管理员', to: '/system/users', icon: Users, admin: true, meta: auth.isAdmin ? '管理员' : '仅管理员' },
  { label: '操作审计', hint: '谁在什么时候改了什么', to: '/system/audit', icon: ScrollText, admin: true, meta: '管理员' },
  { label: '系统配置', hint: '站点信息、登录策略、通知', to: '/system/config', icon: Settings2, meta: '可用' },
  { label: '系统日志', hint: '运行日志与错误排查', to: '/system/logs', icon: FileText, admin: true, meta: '管理员' },
  { label: '历史快照', hint: '按保存批次恢复正文', to: '/system/history', icon: History, meta: '可用' },
  { label: '存储一致性', hint: '数据库登记与 Markdown 正文核对', to: '/content/quality', icon: Database, meta: '质检页' },
  { label: '内容质检', hint: '结构、图片、步骤完整性', to: '/content/quality', icon: ShieldCheck, meta: '可用' },
])

const visible = computed(() => items.value.filter(i => !i.admin || auth.isAdmin))
</script>

<template>
  <div class="page">
    <header class="page-head">
      <div>
        <div class="kicker"><span class="eyebrow">系统管理</span></div>
        <h1 class="page-title">系统与账号</h1>
        <p class="page-sub">运维与治理入口。这里改动会影响所有人，操作前确认对象。</p>
      </div>
      <div class="who">
        <span class="who-avatar">{{ auth.displayName.slice(0, 1).toUpperCase() || 'U' }}</span>
        <span class="who-text">
          <span class="who-name">{{ auth.displayName || '未登录' }}</span>
          <span class="who-role">{{ auth.isAdmin ? '管理员' : auth.canEdit ? '编辑' : '只读' }}</span>
        </span>
      </div>
    </header>

    <div class="grid">
      <RouterLink v-for="i in visible" :key="i.to + i.label" class="cell" :to="i.to">
        <span class="cell-icon"><component :is="i.icon" :size="18" :stroke-width="1.7" /></span>
        <span class="cell-body">
          <span class="cell-label">{{ i.label }}</span>
          <span class="cell-hint">{{ i.hint }}</span>
        </span>
        <span class="cell-meta">{{ i.meta }}</span>
        <ChevronRight :size="14" class="cell-go" />
      </RouterLink>
    </div>

    <section class="dataline">
      <div class="dataline-item">
        <span class="eyebrow">存储架构</span>
        <p>Markdown 存正文，SQLite 存结构化数据；两边由统一的内容保存服务写入。</p>
        <RouterLink class="dataline-link" to="/content/quality">去核对一致性 <ArrowRight :size="12" /></RouterLink>
      </div>
    </section>
  </div>
</template>

<style scoped>
.kicker { margin-bottom: 10px; }
.who { display: flex; align-items: center; gap: 9px; flex: none; }
.who-avatar {
  width: 34px; height: 34px; display: flex; align-items: center; justify-content: center;
  background: var(--accent); color: #fff; border-radius: 6px;
  font-family: var(--font-mono); font-weight: 700; font-size: 13px;
}
.who-text { display: flex; flex-direction: column; line-height: 1.3; }
.who-name { font-size: var(--fs-base); font-weight: 600; }
.who-role { font-size: var(--fs-xs); color: var(--text-tertiary); }

.grid {
  display: grid; grid-template-columns: repeat(2, 1fr);
  margin-top: 26px;
  border-top: 1px solid var(--border-strong);
}
.cell {
  display: flex; align-items: center; gap: 13px;
  padding: 18px 18px 18px 0;
  border-bottom: 1px solid var(--border);
  color: var(--text);
  transition: background var(--dur) var(--ease);
}
.cell:nth-child(even) { padding-left: 20px; border-left: 1px solid var(--border); }
.cell:hover { background: var(--surface-sub); }
.cell-icon { color: var(--text-tertiary); flex: none; width: 22px; display: flex; }
.cell:hover .cell-icon { color: var(--accent); }
.cell-body { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 3px; }
.cell-label { font-size: var(--fs-md); font-weight: 600; }
.cell-hint { font-size: var(--fs-sm); color: var(--text-tertiary); }
.cell-meta { font-size: var(--fs-xs); color: var(--text-tertiary); flex: none; }
.cell-go { color: var(--text-tertiary); opacity: 0; flex: none; }
.cell:hover .cell-go { opacity: 1; color: var(--accent); }

.dataline { margin-top: 44px; padding: 20px 22px; border: 1px solid var(--border-strong); border-left: 3px solid var(--accent); background: var(--surface); }
.dataline-item p { margin-top: 8px; font-size: var(--fs-base); color: var(--text-secondary); max-width: 620px; }
.dataline-link { display: inline-flex; align-items: center; gap: 4px; margin-top: 10px; font-size: var(--fs-sm); }

@media (max-width: 900px) {
  .grid { grid-template-columns: 1fr; }
  .cell:nth-child(even) { padding-left: 0; border-left: 0; }
}
</style>
