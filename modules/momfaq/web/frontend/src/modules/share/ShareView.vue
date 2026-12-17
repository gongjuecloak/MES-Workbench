<script setup lang="ts">
// 在线分享（发布中心）：发布后到这里拿链接看内容。
// 阅读页 /share 只展示「已发布（synced）」的内容，草稿与待审核不会外泄。
import { computed, onMounted, ref } from 'vue'
import {
  Share2, Link2, Copy, ExternalLink, Send, ShieldCheck, Eye, TrendingUp,
  Globe2, CheckCircle2, Clock3, FileEdit, AlertTriangle, RefreshCw, KeyRound,
  FileDown, Package, FileArchive, FileType, Download,
} from 'lucide-vue-next'
import { api } from '@/services/api/client'
import { useWorkbenchStore, type Item } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import { toast } from '@/components/ui/toast'
import Modal from '@/components/ui/Modal.vue'

interface LinkResp { local: string; lan: string[]; port: string; scheme: string; path: string }
interface ShareCfg { pin: boolean; expiresAt: string; expired: boolean }
interface ShareStats {
  zeroKw: { kw: string; n: number; similar: number }[]
  topKw: { kw: string; n: number }[]
  views: { id: string; title: string; n: number }[]
  feedback: { id: string; title: string; n: number }[]
  total: number
  generatedAt: string
}

const wb = useWorkbenchStore()
const auth = useAuthStore()

const links = ref<LinkResp | null>(null)
const cfg = ref<ShareCfg>({ pin: false, expiresAt: '', expired: false })
const stats = ref<ShareStats | null>(null)
const loading = ref(false)

const readLang = ref('')
const pinInput = ref('')
const days = ref(0)
const savingCfg = ref(false)
const publishOpen = ref(false)
const publishing = ref(false)
const copied = ref('')

// ---- 发布概览：按主语言统计（阅读页默认展示主语言） ----
const statusCount = computed(() => {
  const c = { synced: 0, review: 0, draft: 0, archived: 0, empty: 0 }
  for (const it of wb.items) {
    const tr = wb.trOf(it)
    if (!tr.q.trim()) { c.empty++; continue }
    const s = (tr.status || 'draft') as keyof typeof c
    if (s in c) c[s]++; else c.draft++
  }
  return c
})

const pending = computed(() => wb.items.filter(it => {
  const tr = wb.trOf(it)
  if (!tr.q.trim()) return false
  return tr.status !== 'synced' && tr.status !== 'archived'
}))

const readable = computed(() => wb.items.filter(it => wb.trOf(it).q.trim() && wb.trOf(it).status === 'synced'))

const localLink = computed(() => links.value?.local || `${location.origin}/share`)
const lanLinks = computed(() => links.value?.lan || [])
const langLink = computed(() => {
  const base = localLink.value
  return readLang.value ? `${base}?lang=${readLang.value}` : base
})

async function loadAll() {
  loading.value = true
  try {
    const [l, c] = await Promise.all([
      api.get<LinkResp>('/api/share/link'),
      api.get<ShareCfg>('/api/share/config'),
    ])
    links.value = l
    cfg.value = c
    pinInput.value = ''
    days.value = 0
  } catch (e) {
    toast('读取分享配置失败：' + (e as Error).message, 'error')
  }
  try {
    stats.value = await api.get<ShareStats>('/api/share/stats')
  } catch { /* 统计失败不影响主流程 */ }
  loading.value = false
}

onMounted(async () => {
  if (!readLang.value) readLang.value = wb.master
  await loadAll()
})

async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    copied.value = text
    toast('链接已复制，发给同事即可打开', 'success')
    setTimeout(() => { copied.value = '' }, 2000)
  } catch {
    toast('复制失败，请手动选中复制', 'warning')
  }
}

function openReader(url: string) {
  window.open(url, '_blank')
}

async function saveCfg() {
  if (!auth.isAdmin) { toast('只有管理员能改访问口令与有效期', 'warning'); return }
  savingCfg.value = true
  try {
    const body: Record<string, unknown> = { days: days.value }
    if (pinInput.value.trim()) body.pin = pinInput.value.trim()
    await api.post('/api/share/config', body)
    toast('访问设置已保存', 'success')
    await loadAll()
  } catch (e) {
    toast('保存失败：' + (e as Error).message, 'error')
  }
  savingCfg.value = false
}

async function clearPin() {
  if (!auth.isAdmin) return
  savingCfg.value = true
  try {
    await api.post('/api/share/config', { days: days.value, pin: '' })
    toast('已清除访问口令，任何人拿到链接即可阅读', 'warning')
    await loadAll()
  } catch { toast('操作失败', 'error') }
  savingCfg.value = false
}

async function publishAll() {
  publishing.value = true
  const list = pending.value
  for (const it of list) {
    const tr = wb.trOf(it)
    if (tr.status !== 'synced' && tr.status !== 'archived') {
      tr.status = 'synced'
      wb.touch(it)
    }
  }
  const r = await wb.save()
  publishing.value = false
  publishOpen.value = false
  if (r === 'ok') toast(`已发布 ${list.length} 条，阅读页立即可见`, 'success')
  else toast('发布失败：' + (wb.error || '请重试'), 'error')
}

function itemTitle(it: Item) { return wb.titleOf(it) }

// ---- 整库导出：后端已实现的四个导出口，这里按「发给谁 / 干什么用」组织 ----
interface ExportOption {
  key: string
  icon: unknown
  title: string
  desc: string
  tip: string
  accent?: boolean
  href: string
}
const exportOptions = computed<ExportOption[]>(() => {
  const lang = readLang.value || wb.master
  return [
    {
      key: 'html',
      icon: FileDown,
      title: '单文件分享页（推荐）',
      desc: '一个 HTML 文件，图片全部内嵌，可搜索、分类筛选、打印',
      tip: '微信 / 邮件发给同事，双击就能看，无需装任何软件',
      accent: true,
      href: `/api/export/html?lang=${lang}`,
    },
    {
      key: 'bundle',
      icon: Package,
      title: '分享站点包（ZIP）',
      desc: 'index.html + images/，解压就是一个可浏览的静态小站',
      tip: '适合放共享盘、内网静态托管或 U 盘分发',
      href: `/api/export/share-bundle?lang=${lang}`,
    },
    {
      key: 'zip',
      icon: FileArchive,
      title: 'Markdown 整库包（ZIP）',
      desc: '全部问答 Markdown + 图片 + mom_faq_config.json',
      tip: '对方也用 MOM FAQ 时选这个，导入页可直接整套还原',
      href: `/api/export/zip?langs=${lang}`,
    },
    {
      key: 'docx',
      icon: FileType,
      title: 'Word 文档（DOCX）',
      desc: '按分类排版的整库 Word 文档',
      tip: '打印存档、给不用电脑的现场人员',
      href: `/api/export/docx?lang=${lang}`,
    },
  ]
})
</script>

<template>
  <div class="share-page">
    <header class="page-head">
      <div>
        <h1 class="page-title"><Share2 :size="20" /> 在线分享</h1>
        <p class="page-sub">本机链接仅供预览。对外分享可使用「整库导出」，请先检查草稿和待审核内容。</p>
      </div>
      <button class="btn" @click="loadAll" :disabled="loading"><RefreshCw :size="15" :class="{ spin: loading }" /> 刷新</button>
    </header>

    <!-- 发布概览 -->
    <section class="card">
      <div class="card-head"><Send :size="17" /> 发布状态 <span class="head-tip">主语言 {{ wb.langName(wb.master) }}</span></div>
      <div class="card-body">
        <div class="pub-grid">
          <div class="pub-stat ok"><CheckCircle2 :size="16" /><div><b>{{ statusCount.synced }}</b><span>已发布（读者可见）</span></div></div>
          <div class="pub-stat wait"><Clock3 :size="16" /><div><b>{{ statusCount.review }}</b><span>待审核</span></div></div>
          <div class="pub-stat draft"><FileEdit :size="16" /><div><b>{{ statusCount.draft }}</b><span>草稿</span></div></div>
          <div class="pub-stat muted"><Globe2 :size="16" /><div><b>{{ statusCount.empty }}</b><span>未填写</span></div></div>
        </div>

        <div v-if="statusCount.synced === 0" class="pub-warn">
          <AlertTriangle :size="14" /> 目前还没有「已发布」内容，读者打开链接会看到空页面。先点下面的按钮发布，或去「内容审核」逐条发布。
        </div>

        <div class="pub-actions">
          <button class="btn btn-primary" :disabled="!auth.canEdit || !pending.length" @click="publishOpen = true">
            <Send :size="15" /> 一键发布待审核 / 草稿（{{ pending.length }}）
          </button>
          <span class="hint">
            <AlertTriangle :size="13" />
            需要逐条挑选时，到「内容管理 → 内容审核」按条目发布；<b>草稿不会出现在阅读页</b>。
          </span>
        </div>
      </div>
    </section>

    <!-- 阅读链接 -->
    <section class="card">
      <div class="card-head"><Link2 :size="17" /> 阅读链接 <span class="head-tip">仅供本机登录后预览</span></div>
      <div class="card-body">
        <div class="link-row">
          <label class="lb">本机预览</label>
          <code class="link-text">{{ localLink }}</code>
          <button class="btn btn-sm" @click="copy(localLink)"><Copy :size="14" /> 复制</button>
          <button class="btn btn-sm" @click="openReader(localLink)"><ExternalLink :size="14" /> 打开</button>
        </div>

        <div v-if="lanLinks.length" class="lan-list">
          <div v-for="u in lanLinks" :key="u" class="link-row">
            <label class="lb">局域网</label>
            <code class="link-text">{{ u }}</code>
            <button class="btn btn-sm" @click="copy(u)"><Copy :size="14" /> 复制</button>
            <button class="btn btn-sm" @click="openReader(u)"><ExternalLink :size="14" /> 打开</button>
          </div>
        </div>
        <div v-else class="link-empty">其他电脑无法访问本机链接。要分享文件，请使用<code>整库导出</code>。</div>

        <div class="link-row lang-row">
          <label class="lb">阅读语种</label>
          <select v-model="readLang" class="select">
            <option v-for="l in wb.languages" :key="l.code" :value="l.code">{{ l.name }}</option>
          </select>
          <code class="link-text">{{ langLink }}</code>
          <button class="btn btn-sm" @click="openReader(langLink)"><ExternalLink :size="14" /> 打开该语种</button>
        </div>

        <div class="pub-tip">
          <Eye :size="14" /> 阅读页包含搜索、分类筛选与「有用 / 没用」反馈，访问会记入右侧统计。
          读者看到的是 {{ statusCount.synced }} 条已发布问答{{ statusCount.review + statusCount.draft ? `，另有 ${statusCount.review + statusCount.draft} 条未发布不会显示` : '' }}。
        </div>
      </div>
    </section>

    <!-- 整库导出 -->
    <section class="card">
      <div class="card-head"><Download :size="17" /> 整库导出 <span class="head-tip">把整个问题库打包发给别人</span></div>
      <div class="card-body">
        <div class="exp-lang">
          <label class="lb">导出语种</label>
          <select v-model="readLang" class="select">
            <option v-for="l in wb.languages" :key="l.code" :value="l.code">{{ l.name }}</option>
          </select>
          <span class="exp-warn"><AlertTriangle :size="13" /> 导出为全量内容（含草稿与待审核），对外分发前请先确认没有不该外流的条目</span>
        </div>
        <div class="exp-grid">
          <div v-for="o in exportOptions" :key="o.key" class="exp-item" :class="{ accent: o.accent }">
            <span class="exp-icon"><component :is="o.icon" :size="18" /></span>
            <div class="exp-main">
              <div class="exp-title">{{ o.title }}</div>
              <div class="exp-desc">{{ o.desc }}</div>
              <div class="exp-tip">{{ o.tip }}</div>
            </div>
            <a class="btn btn-primary btn-sm exp-dl" :href="o.href" :download="true">
              <Download :size="14" /> 下载
            </a>
          </div>
        </div>
      </div>
    </section>

    <div class="two-col">
      <!-- 访问治理 -->
      <section class="card">
        <div class="card-head"><ShieldCheck :size="17" /> 访问口令与有效期</div>
        <div class="card-body">
          <div class="cfg-row">
            <span class="lb">当前状态</span>
            <span class="badge" :class="cfg.pin ? 'on' : 'off'"><KeyRound :size="12" /> {{ cfg.pin ? '已设访问口令' : '无口令' }}</span>
            <span class="badge" :class="cfg.expired ? 'danger' : (cfg.expiresAt ? 'on' : 'off')">
              {{ cfg.expiresAt ? (cfg.expired ? `已过期（${cfg.expiresAt}）` : `${cfg.expiresAt} 到期`) : '永久有效' }}
            </span>
          </div>

          <div class="cfg-form">
            <label class="field"><span>有效期</span>
              <select v-model.number="days" class="select">
                <option :value="0">永久有效</option>
                <option :value="7">7 天</option>
                <option :value="30">30 天</option>
                <option :value="90">90 天</option>
                <option :value="180">180 天</option>
              </select>
            </label>
            <label class="field"><span>访问口令（留空表示不改）</span>
              <input v-model="pinInput" class="input" placeholder="例如 2024（读者需输入才能打开）" />
            </label>
          </div>

          <div class="cfg-actions">
            <button class="btn btn-primary btn-sm" :disabled="!auth.isAdmin || savingCfg" @click="saveCfg"><ShieldCheck :size="14" /> 保存设置</button>
            <button v-if="cfg.pin" class="btn btn-sm" :disabled="!auth.isAdmin || savingCfg" @click="clearPin">清除口令</button>
            <span v-if="!auth.isAdmin" class="hint">仅管理员可修改</span>
          </div>
        </div>
      </section>

      <!-- 访问统计 -->
      <section class="card">
        <div class="card-head"><TrendingUp :size="17" /> 阅读情况 <span class="head-tip">{{ stats?.generatedAt || '' }}</span></div>
        <div class="card-body">
          <div class="stat-line">
            <div><b>{{ stats?.total ?? 0 }}</b><span>累计阅读动作</span></div>
            <div><b>{{ stats?.views?.length ?? 0 }}</b><span>被读条目</span></div>
            <div><b>{{ stats?.topKw?.length ?? 0 }}</b><span>搜索词</span></div>
          </div>
          <div class="rank-title">阅读最多</div>
          <ol class="rank">
            <li v-for="v in (stats?.views || []).slice(0, 5)" :key="v.id">
              <span class="rk-t">{{ v.title || v.id }}</span><span class="rk-n">{{ v.n }}</span>
            </li>
            <li v-if="!stats?.views?.length" class="rank-empty">还没有人打开过阅读页</li>
          </ol>
        </div>
      </section>
    </div>

    <!-- 一键发布确认 -->
    <Modal :open="publishOpen" title="一键发布" :desc="`将把 ${pending.length} 条待审核 / 草稿改为「已发布」，阅读页立即对读者可见`" @close="publishOpen = false">
      <ul class="pub-list">
        <li v-for="it in pending.slice(0, 8)" :key="it.id">{{ itemTitle(it) }}</li>
        <li v-if="pending.length > 8" class="more">… 还有 {{ pending.length - 8 }} 条</li>
      </ul>
      <div class="pub-tip"><AlertTriangle :size="13" /> 发布不等于校对完成，建议先过一遍「内容质检」。</div>
      <template #footer>
        <span class="spacer"></span>
        <button class="btn" @click="publishOpen = false">取消</button>
        <button class="btn btn-primary" :disabled="publishing" @click="publishAll"><Send :size="15" /> 确认发布</button>
      </template>
    </Modal>
  </div>
</template>

<style scoped>
.share-page { padding: 22px 28px; max-width: 1180px; display: flex; flex-direction: column; gap: 14px; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }
.page-title { font-size: var(--fs-xl); font-weight: 600; display: flex; align-items: center; gap: 8px; }
.page-title svg { color: var(--accent); }
.page-sub { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 4px; }

.card { padding: 0; overflow: hidden; }
.card-head { display: flex; align-items: center; gap: 8px; padding: 11px 16px; border-bottom: 1px solid var(--border); background: var(--surface-sub); font-weight: 600; font-size: var(--fs-md); }
.card-head svg { color: var(--accent); }
.head-tip { margin-left: auto; font-size: var(--fs-xs); font-weight: 400; color: var(--text-tertiary); }
.card-body { padding: 16px; display: flex; flex-direction: column; gap: 12px; }

.pub-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 10px; }
.pub-stat { display: flex; align-items: center; gap: 10px; padding: 10px 12px; border: 1px solid var(--border); border-radius: var(--radius); background: var(--surface-sub); }
.pub-stat b { display: block; font-size: 18px; line-height: 1.2; }
.pub-stat span { font-size: var(--fs-xs); color: var(--text-tertiary); }
.pub-stat.ok { border-color: var(--success); background: var(--success-soft); color: var(--success); }
.pub-stat.wait { border-color: #EBD3A2; background: var(--warning-soft); color: var(--warning); }
.pub-stat.draft { color: var(--text-secondary); }
.pub-stat.muted { opacity: .8; }

.pub-actions { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.hint { font-size: var(--fs-xs); color: var(--text-tertiary); display: inline-flex; align-items: center; gap: 4px; }
.hint b { color: var(--text-secondary); }

.link-row { display: grid; grid-template-columns: 68px 1fr auto auto; gap: 8px; align-items: center; }
.link-row .lb { font-size: var(--fs-xs); color: var(--text-tertiary); }
.link-text { font-family: var(--font-mono); font-size: var(--fs-sm); background: var(--surface-sub); border: 1px solid var(--border); border-radius: var(--radius-sm); padding: 6px 10px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.lang-row { grid-template-columns: 68px auto 1fr auto; }
.lan-list { display: flex; flex-direction: column; gap: 8px; }
.link-empty { font-size: var(--fs-xs); color: var(--text-tertiary); }
.pub-warn { display: flex; align-items: center; gap: 6px; font-size: var(--fs-xs); color: var(--danger); background: var(--danger-soft); padding: 8px 10px; border-radius: var(--radius-sm); }
.pub-tip { display: flex; align-items: center; gap: 6px; font-size: var(--fs-xs); color: var(--text-tertiary); background: var(--accent-soft); padding: 8px 10px; border-radius: var(--radius-sm); }
.pub-tip svg { color: var(--accent); flex: none; }

.two-col { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; align-items: start; }

.exp-lang { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.exp-lang .lb { font-size: var(--fs-xs); color: var(--text-tertiary); }
.exp-warn { font-size: var(--fs-xs); color: var(--warning); display: inline-flex; align-items: center; gap: 4px; margin-left: auto; }
.exp-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 10px; }
.exp-item {
  display: flex; align-items: flex-start; gap: 10px;
  padding: 12px 14px; border: 1px solid var(--border); border-radius: var(--radius);
  background: var(--surface-sub); transition: border-color .15s, background .15s;
}
.exp-item:hover { border-color: var(--accent); background: var(--accent-soft); }
.exp-item.accent { border-color: var(--accent); background: var(--accent-soft); }
.exp-icon { flex: none; width: 34px; height: 34px; border-radius: var(--radius-sm); background: #fff; border: 1px solid var(--border); display: flex; align-items: center; justify-content: center; color: var(--accent); margin-top: 2px; }
.exp-main { flex: 1; min-width: 0; }
.exp-title { font-size: var(--fs-sm); font-weight: 600; color: var(--text); }
.exp-desc { font-size: var(--fs-xs); color: var(--text-secondary); margin-top: 3px; }
.exp-tip { font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 3px; }
.exp-dl { flex: none; margin-top: 2px; white-space: nowrap; }

.cfg-row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.badge { display: inline-flex; align-items: center; gap: 4px; font-size: var(--fs-xs); padding: 2px 8px; border-radius: 999px; background: var(--surface-hover); color: var(--text-secondary); }
.badge.on { background: var(--success-soft); color: var(--success); }
.badge.off { background: var(--surface-hover); color: var(--text-tertiary); }
.badge.danger { background: var(--danger-soft); color: var(--danger); }
.cfg-form { display: grid; grid-template-columns: 1fr 1.4fr; gap: 10px; }
.field { display: flex; flex-direction: column; gap: 5px; }
.field > span { font-size: var(--fs-xs); color: var(--text-secondary); }
.cfg-actions { display: flex; align-items: center; gap: 8px; }

.stat-line { display: grid; grid-template-columns: repeat(3, 1fr); gap: 10px; }
.stat-line b { display: block; font-size: 18px; }
.stat-line span { font-size: var(--fs-xs); color: var(--text-tertiary); }
.rank-title { font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 4px; }
.rank { list-style: none; padding: 0; margin: 0; display: flex; flex-direction: column; gap: 6px; }
.rank li { display: flex; align-items: center; gap: 8px; font-size: var(--fs-sm); }
.rk-t { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.rk-n { color: var(--accent); font-weight: 600; }
.rank-empty { color: var(--text-tertiary); font-size: var(--fs-xs); }

.pub-list { list-style: none; padding: 0; margin: 0 0 10px; display: flex; flex-direction: column; gap: 6px; max-height: 240px; overflow: auto; }
.pub-list li { font-size: var(--fs-sm); padding: 6px 10px; background: var(--surface-sub); border-radius: var(--radius-sm); }
.pub-list li.more { color: var(--text-tertiary); background: none; }

.spin { animation: spin 1s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }

@media (max-width: 980px) {
  .pub-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .two-col { grid-template-columns: 1fr; }
  .cfg-form { grid-template-columns: 1fr; }
  .exp-grid { grid-template-columns: 1fr; }
  .exp-warn { margin-left: 0; }
}
@media (max-width: 760px) {
  .share-page { padding: 14px 16px; }
  .link-row, .lang-row { grid-template-columns: 1fr; }
  .link-row .lb { order: -1; }
  .stat-line { grid-template-columns: repeat(3, 1fr); }
}
</style>
