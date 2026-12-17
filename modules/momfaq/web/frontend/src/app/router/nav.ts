// 主导航：只有 5 个入口。
//
// 产品定位是「制造业问题知识库」——FAQ first、knowledge enhanced。
// 历史版本、讨论、关联问题都收在问题详情里；审核 / 翻译 / 质检 / 导入等
// 低频维护动作收进「知识维护」；账号 / 审计 / 配置 / 日志收进「系统管理」。
// 侧栏只出现这 5 项，二级入口在对应枢纽页里以卡片列出，避免导航膨胀。
export interface NavItem {
  label: string
  to: string
  hint: string
  admin?: boolean
}

export const navItems: NavItem[] = [
  { label: '首页', to: '/', hint: '搜索问题、按分类查找' },
  { label: '问题库', to: '/faq', hint: '全部问题、筛选与浏览' },
  { label: '最近更新', to: '/recent-changes', hint: '新增、修改、解决的问题' },
  { label: '知识维护', to: '/maintain', hint: '新建、审核、翻译、质检' },
  { label: '系统管理', to: '/system', hint: '用户、权限、配置、日志' },
]

// 兼容旧引用：部分组件仍按「分组」消费导航配置。
export const navGroups = [{ label: '', items: navItems }]
export type NavGroup = { label: string; items: NavItem[] }
