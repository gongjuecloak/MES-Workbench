<script setup lang="ts">
// 知识维护枢纽：把审核、翻译、质检、导入等低频动作收在一页，
// 侧栏不再为它们各占一行。上半部分是「需要你动手的事」，下半部分是工具箱。
import { computed } from 'vue'
import {
  Plus, UploadCloud, Share2, Trash2, FolderTree, Link2, Image, Paperclip,
  LayoutTemplate, BarChart3, Search, Lightbulb, MessageSquareText, History,
  ShieldCheck, Languages, ClipboardCheck, CalendarClock, ArrowRight, ChevronRight, ListChecks,
} from 'lucide-vue-next'
import { useWorkbenchStore } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'

const wb = useWorkbenchStore()
const auth = useAuthStore()

const stats = computed(() => {
  let review = 0, draft = 0, missingLang = 0, overdue = 0
  const others = wb.languages.filter(l => l.code !== wb.master)
  for (const it of wb.items) {
    const tr = wb.trOf(it)
    if (!tr.q.trim()) continue
    if (tr.status === 'review') review++
    if (tr.status === 'draft') draft++
    if (others.some(l => !(it.translations?.[l.code]?.q || '').trim())) missingLang++
    if (wb.overdueDays(it) > 0) overdue++
  }
  return { review, draft, missingLang, overdue }
})

const todos = computed(() => [
  { label: '待审核的问题', value: stats.value.review, unit: '条', to: '/content/review', icon: ClipboardCheck, tone: 'wait', hint: '已提交，等确认可用' },
  { label: '完善中的问题', value: stats.value.draft, unit: '条', to: '/faq?status=draft', icon: Plus, tone: 'calm', hint: '答案还没写完' },
  { label: '缺其它语言', value: stats.value.missingLang, unit: '条', to: '/content/languages', icon: Languages, tone: 'calm', hint: '中 / 英 / 越 未齐' },
  { label: '复核超期', value: stats.value.overdue, unit: '条', to: '/content/recycle', icon: CalendarClock, tone: 'danger', hint: '超过设定复核周期' },
])

const writing = [
  { label: '新建问题', hint: '记录一个新问题与解决办法', to: '/faq/new', icon: Plus, accent: true },
  { label: '批量导入', hint: '从 Markdown / 表格 / Word 导入', to: '/content/import', icon: UploadCloud },
  { label: '分类与标签', hint: '维护问题分类树与标签库', to: '/knowledge/categories', icon: FolderTree },
  { label: '关联问题', hint: '把相关的问题串起来', to: '/knowledge/links', icon: Link2 },
  { label: '在线分享', hint: '链接分享、整库导出 HTML / Word / Markdown', to: '/content/share', icon: Share2 },
  { label: '回收站', hint: '恢复误删的问题', to: '/knowledge/trash', icon: Trash2 },
]

const tools = [
  { label: '质量待办', hint: '差评、超期、待审核合一张清单', to: '/content/queue', icon: ListChecks },
  { label: '内容质检', hint: '空标题、失效图片、缺步骤', to: '/content/quality', icon: ShieldCheck },
  { label: '多语言管理', hint: '各语种的翻译状态', to: '/content/languages', icon: Languages },
  { label: '历史快照', hint: '按保存批次回看与恢复', to: '/system/history', icon: History },
  { label: '内容统计', hint: '问题量、状态分布', to: '/analytics/overview', icon: BarChart3 },
  { label: '搜索分析', hint: '大家实际在搜什么', to: '/analytics/search', icon: Search },
  { label: '知识缺口', hint: '搜不到的问题＝待补选题', to: '/analytics/gaps', icon: Lightbulb },
  { label: '用户反馈', hint: '有帮助 / 没帮助的原始记录', to: '/analytics/feedback', icon: MessageSquareText },
  { label: '图片与附件', hint: '截图、HTML 附件、交互页面', to: '/resources/images', icon: Image },
  { label: '附件库', hint: '上传的 HTML / 交互页面', to: '/resources/attachments', icon: Paperclip },
  { label: '交互页面库', hint: '嵌入答案里的操作演示', to: '/resources/pages', icon: LayoutTemplate },
]
</script>

<template>
  <div class="page">
    <header class="page-head">
      <div>
        <div class="kicker"><span class="eyebrow">知识维护</span></div>
        <h1 class="page-title">把答案补齐</h1>
        <p class="page-sub">这里只放维护动作。日常查问题走「问题库」，不需要进这里。</p>
      </div>
      <RouterLink v-if="auth.canEdit" class="btn btn-accent" to="/faq/new"><Plus :size="15" /> 新建问题</RouterLink>
    </header>

    <!-- 待办 -->
    <section class="block">
      <div class="section-head">
        <h2 class="section-title">需要动手</h2>
        <span class="section-count">按数量排序</span>
      </div>
      <div class="todo-grid">
        <RouterLink v-for="t in todos" :key="t.label" class="todo" :class="`tone-${t.tone}`" :to="t.to">
          <span class="todo-icon"><component :is="t.icon" :size="17" :stroke-width="1.8" /></span>
          <span class="todo-num num">{{ t.value }}</span>
          <span class="todo-label">{{ t.label }}</span>
          <span class="todo-hint">{{ t.hint }}</span>
          <ChevronRight :size="14" class="todo-go" />
        </RouterLink>
      </div>
    </section>

    <div class="cols">
      <section>
        <div class="section-head">
          <h2 class="section-title">写内容</h2>
          <span class="spacer"></span>
          <span class="section-count">编辑者</span>
        </div>
        <div class="idx">
          <RouterLink v-for="w in writing" :key="w.to" class="idx-row" :to="w.to">
            <span class="idx-icon"><component :is="w.icon" :size="15" /></span>
            <span class="idx-text">
              <span class="idx-label">{{ w.label }}<span v-if="w.accent" class="idx-flag">推荐</span></span>
              <span class="idx-hint">{{ w.hint }}</span>
            </span>
            <ArrowRight :size="14" class="idx-go" />
          </RouterLink>
        </div>
      </section>

      <section>
        <div class="section-head">
          <h2 class="section-title">检查与分析</h2>
          <span class="spacer"></span>
          <span class="section-count">维护者</span>
        </div>
        <div class="idx">
          <RouterLink v-for="t in tools" :key="t.to + t.label" class="idx-row" :to="t.to">
            <span class="idx-icon"><component :is="t.icon" :size="15" /></span>
            <span class="idx-text">
              <span class="idx-label">{{ t.label }}</span>
              <span class="idx-hint">{{ t.hint }}</span>
            </span>
            <ArrowRight :size="14" class="idx-go" />
          </RouterLink>
        </div>
      </section>
    </div>

    <p class="foot-note">
      审核、翻译、质检、导入这些动作频率低，所以不占主导航；从这一页进入即可。
    </p>
  </div>
</template>

<style scoped>
.kicker { margin-bottom: 10px; }
.block { margin-top: 26px; }

.todo-grid {
  display: grid; grid-template-columns: repeat(4, 1fr);
  border-top: 1px solid var(--border-strong);
}
.todo {
  position: relative;
  display: grid; grid-template-columns: 1fr auto; grid-template-areas: "icon go" "num num" "label label" "hint hint";
  gap: 2px; padding: 16px 18px 18px 0;
  border-bottom: 1px solid var(--border);
  color: var(--text);
  transition: background var(--dur) var(--ease);
}
.todo + .todo { padding-left: 18px; border-left: 1px solid var(--border); }
.todo:hover { background: var(--surface-sub); }
.todo-icon { grid-area: icon; color: var(--text-tertiary); }
.todo-go { grid-area: go; color: var(--text-tertiary); opacity: 0; }
.todo:hover .todo-go { opacity: 1; color: var(--accent); }
.todo-num { grid-area: num; font-size: 30px; font-weight: 600; line-height: 1.1; letter-spacing: -.03em; margin-top: 6px; }
.todo-label { grid-area: label; font-size: var(--fs-base); font-weight: 600; margin-top: 4px; }
.todo-hint { grid-area: hint; font-size: var(--fs-xs); color: var(--text-tertiary); }
.tone-wait .todo-num { color: var(--warning); }
.tone-danger .todo-num { color: var(--danger); }

.cols { display: grid; grid-template-columns: 1fr 1fr; gap: 48px; margin-top: 44px; }

.idx { border-top: 1px solid var(--border); }
.idx-row {
  display: flex; align-items: center; gap: 12px;
  padding: 12px 6px 12px 0;
  border-bottom: 1px solid var(--border);
  color: var(--text);
  transition: background var(--dur) var(--ease);
}
.idx-row:hover { background: var(--surface-sub); }
.idx-icon { color: var(--text-tertiary); flex: none; width: 18px; display: flex; }
.idx-row:hover .idx-icon { color: var(--accent); }
.idx-text { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
.idx-label { font-size: var(--fs-base); font-weight: 500; display: inline-flex; align-items: center; gap: 7px; }
.idx-flag {
  font-size: 9.5px; padding: 1px 5px; border-radius: 2px;
  background: var(--accent-soft); color: var(--accent);
}
.idx-hint { font-size: var(--fs-xs); color: var(--text-tertiary); }
.idx-go { color: var(--text-tertiary); opacity: 0; flex: none; }
.idx-row:hover .idx-go { opacity: 1; color: var(--accent); }

.foot-note { margin-top: 44px; padding-top: 16px; border-top: 1px solid var(--border); font-size: var(--fs-sm); color: var(--text-tertiary); }

@media (max-width: 1000px) {
  .todo-grid { grid-template-columns: repeat(2, 1fr); }
  .todo:nth-child(3) { padding-left: 0; border-left: 0; }
  .todo:nth-child(-n+2) { border-bottom: 1px solid var(--border); }
  .cols { grid-template-columns: 1fr; gap: 36px; }
}
</style>
