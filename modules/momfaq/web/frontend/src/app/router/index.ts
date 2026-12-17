import { createRouter, createWebHistory } from 'vue-router'
import { setUnauthorizedHandler } from '@/services/api/client'

// 布局
const AppShell = () => import('@/app/layouts/AppShell.vue')

// FAQ 核心四页
const FaqHome = () => import('@/modules/faq/FaqHomeView.vue')
const FaqList = () => import('@/modules/faq/FaqListView.vue')
const FaqDetail = () => import('@/modules/faq/FaqDetailView.vue')
const FaqEdit = () => import('@/modules/faq/FaqEditView.vue')

const Shortcut = () => import('@/modules/work/ShortcutView.vue')

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/login', name: 'login', component: () => import('@/modules/auth/LoginView.vue'), meta: { public: true } },
    {
      path: '/',
      component: AppShell,
      children: [
        // ---- FAQ 主流程 ----
        { path: '', name: 'home', component: FaqHome, meta: { title: '首页', group: 'MOM FAQ' } },
        { path: 'faq', name: 'faq-list', component: FaqList, meta: { title: '问题库', group: 'MOM FAQ' } },
        { path: 'faq/new', name: 'faq-new', component: FaqEdit, meta: { title: '新建问题', group: '知识维护' } },
        { path: 'faq/:id/edit', name: 'faq-edit', component: FaqEdit, meta: { title: '编辑问题', group: '知识维护' } },
        { path: 'faq/:id', name: 'faq-detail', component: FaqDetail, meta: { title: '问题详情', group: 'MOM FAQ' } },

        // 旧链接兼容：Wiki 时期的地址继续可用
        { path: 'knowledge', redirect: { name: 'faq-list' } },
        { path: 'wiki/new', redirect: { name: 'faq-new' } },
        { path: 'wiki/:id', redirect: to => ({ name: 'faq-detail', params: { id: to.params.id }, query: to.query }) },

        // ---- 最近更新 ----
        { path: 'recent-changes', name: 'recent-changes', component: () => import('@/modules/wiki/RecentChangesView.vue'), meta: { title: '最近更新', group: '内容动态' } },
        { path: 'discussions', name: 'discussions', component: () => import('@/modules/wiki/DiscussionsView.vue'), meta: { title: '内容讨论', group: '内容动态' } },
        { path: 'contributions', name: 'contributions', component: () => import('@/modules/wiki/ContributionsView.vue'), meta: { title: '用户贡献', group: '内容动态' } },

        // ---- 知识维护（枢纽页 + 二级页面）----
        { path: 'maintain', name: 'maintain', component: () => import('@/modules/maintain/MaintainView.vue'), meta: { title: '知识维护', group: '知识维护' } },
        { path: 'knowledge/random', name: 'random', component: () => import('@/modules/wiki/RandomView.vue'), meta: { title: '随机问题', group: '知识维护' } },
        { path: 'knowledge/categories', name: 'categories', component: () => import('@/modules/taxonomy/TaxonomyView.vue'), meta: { title: '分类目录', group: '知识维护' } },
        { path: 'knowledge/tags', name: 'tags', component: () => import('@/modules/taxonomy/TaxonomyView.vue'), meta: { title: '标签目录', group: '知识维护' } },
        { path: 'knowledge/trash', name: 'trash', component: () => import('@/modules/knowledge/TrashView.vue'), meta: { title: '回收站', group: '知识维护' } },
        { path: 'knowledge/links', name: 'links', component: () => import('@/modules/knowledge/LinksView.vue'), meta: { title: '关联问题', group: '知识维护' } },
        { path: 'content/editor', name: 'editor', component: () => import('@/modules/editor/EditorView.vue'), meta: { title: '内容编辑', group: '知识维护' } },
        { path: 'content/languages', name: 'languages', component: () => import('@/modules/translation/LanguagesView.vue'), meta: { title: '多语言管理', group: '知识维护' } },
        { path: 'content/review', name: 'review', component: () => import('@/modules/quality/ReviewView.vue'), meta: { title: '待审核问题', group: '知识维护' } },
        { path: 'content/quality', name: 'quality', component: () => import('@/modules/quality/QualityView.vue'), meta: { title: '内容质检', group: '知识维护' } },
        { path: 'content/queue', name: 'quality-queue', component: () => import('@/modules/quality/QualityQueueView.vue'), meta: { title: '质量待办', group: '知识维护' } },
        { path: 'content/recycle', name: 'recycle', component: () => import('@/modules/quality/ReviewView.vue'), meta: { title: '复核计划', group: '知识维护' } },
        { path: 'content/share', name: 'share', component: () => import('@/modules/share/ShareView.vue'), meta: { title: '在线分享', group: '知识维护' } },
        { path: 'content/import', name: 'import', component: () => import('@/modules/exchange/ImportView.vue'), meta: { title: '批量导入', group: '知识维护' } },
        { path: 'resources/images', name: 'images', component: () => import('@/modules/resources/ResourcesView.vue'), meta: { title: '图片库', group: '知识维护' } },
        { path: 'resources/attachments', name: 'attachments', component: () => import('@/modules/resources/ResourcesView.vue'), meta: { title: '附件库', group: '知识维护' } },
        { path: 'resources/pages', name: 'pages', component: () => import('@/modules/resources/ResourcesView.vue'), meta: { title: '交互页面库', group: '知识维护' } },
        { path: 'analytics/overview', name: 'analytics', component: () => import('@/modules/analytics/AnalyticsView.vue'), meta: { title: '内容统计', group: '知识维护' } },
        { path: 'analytics/search', name: 'search-analytics', component: () => import('@/modules/analytics/AnalyticsView.vue'), meta: { title: '搜索分析', group: '知识维护' } },
        { path: 'analytics/gaps', name: 'gaps', component: () => import('@/modules/analytics/AnalyticsView.vue'), meta: { title: '知识缺口', group: '知识维护' } },
        { path: 'analytics/feedback', name: 'feedback', component: () => import('@/modules/analytics/AnalyticsView.vue'), meta: { title: '用户反馈', group: '知识维护' } },

        // ---- 系统管理（枢纽页 + 二级页面）----
        { path: 'system', name: 'system', component: () => import('@/modules/system/SystemHubView.vue'), meta: { title: '系统管理', group: '系统管理' } },
        { path: 'system/users', name: 'users', component: () => import('@/modules/system/UsersView.vue'), meta: { title: '用户与权限', group: '系统管理', admin: true } },
        { path: 'system/audit', name: 'audit', component: () => import('@/modules/system/AuditView.vue'), meta: { title: '操作审计', group: '系统管理', admin: true } },
        { path: 'system/history', name: 'history', component: () => import('@/modules/system/HistoryView.vue'), meta: { title: '历史快照', group: '系统管理' } },
        { path: 'system/config', name: 'config', component: () => import('@/modules/system/ConfigView.vue'), meta: { title: '系统配置', group: '系统管理' } },
        { path: 'system/logs', name: 'logs', component: () => import('@/modules/system/LogsView.vue'), meta: { title: '系统日志', group: '系统管理', admin: true } },

        // 工作台快捷项
        { path: 'work/recent', name: 'recent', component: Shortcut, meta: { title: '最近访问', group: '我的' } },
        { path: 'work/favorites', name: 'favorites', component: Shortcut, meta: { title: '我的收藏', group: '我的' } },
        { path: 'work/todo', name: 'todo', component: Shortcut, meta: { title: '我的待办', group: '我的' } },
      ],
    },
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
})

setUnauthorizedHandler(() => {
  if (router.currentRoute.value.name !== 'login') router.push('/login')
})
