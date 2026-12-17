<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import {
  Settings2, ShieldCheck, HeartPulse, Link2, Download, Upload, Printer, QrCode,
  FileText, KeyRound, Info, RefreshCw, ExternalLink, Check, AlertTriangle,
  FileArchive, FileCode2, Table2, Globe2, Copy, Package, Database,
} from 'lucide-vue-next'
import { api } from '@/services/api/client'
import { useAuthStore } from '@/stores/auth'
import { useWorkbenchStore } from '@/stores/workbench'
import { toast } from '@/components/ui/toast'

const router = useRouter()
const auth = useAuthStore()
const wb = useWorkbenchStore()

const health = ref<{ name: string; status: string; detail: string }[]>([])
const healthLoading = ref(false)
const shareCfg = ref<{ pin: boolean; expiresAt: string; expired: boolean }>({ pin: false, expiresAt: '', expired: false })
const shareDays = ref(0)
const sharePin = ref('')
const version = ref('')

const baseUrl = computed(() => location.origin)

async function refreshHealth() {
  if (!auth.isAdmin) return
  healthLoading.value = true
  try {
    const r = await api.get<{ checks: { name: string; status: string; detail: string }[] }>('/api/health/check')
    health.value = r.checks || []
  } catch { toast('体检失败（需要管理员权限）', 'warning') }
  healthLoading.value = false
}
async function loadShareCfg() {
  if (!auth.isAdmin) return
  try { shareCfg.value = await api.get<typeof shareCfg.value>('/api/share/config', true) } catch { /* ignore */ }
}
async function saveShareCfg() {
  try {
    await api.post('/api/share/config', { days: shareDays.value, pin: sharePin.value })
    toast('分享链接治理已更新', 'success')
    await loadShareCfg()
    sharePin.value = ''
  } catch { toast('保存失败（需要管理员权限）', 'error') }
}
onMounted(async () => {
  await refreshHealth()
  await loadShareCfg()
  try {
    const v = await api.get<{ version: string }>('/api/version', true)
    version.value = v.version
  } catch { /* ignore */ }
})


function download(path: string, name: string) {
  const url = `${path}${path.includes('?') ? '&' : '?'}`
  // 直接打开导出接口（浏览器会因 Content-Disposition 下载）
  const a = document.createElement('a'); a.href = path; a.download = name; a.click()
  toast(`开始下载 ${name}`)
}
function copyUrl(path: string) {
  const url = baseUrl.value + path
  navigator.clipboard?.writeText(url).then(() => toast('链接已复制', 'success')).catch(() => toast('复制失败', 'error'))
}
async function exportFile(kind: string) {
  const map: Record<string, { url: string; name: string }> = {
    md: { url: '/api/export/md', name: '知识库.md' },
    zip: { url: '/api/export/zip', name: '知识库.zip' },
    html: { url: '/api/export/html', name: '知识库.html' },
    docx: { url: '/api/export/docx', name: '知识库.docx' },
    site: { url: '/api/export/site', name: '静态站点.zip' },
    config: { url: '/api/export/config', name: 'mom_faq_config.json' },
    bundle: { url: '/api/export/share-bundle', name: '分享包.zip' },
  }
  const e = map[kind]
  if (e) download(e.url, e.name)
}

const exportOpts = [
  { k: 'md', label: 'Markdown', desc: '全部语种合并的 MD 文档', icon: FileText },
  { k: 'zip', label: 'ZIP 打包', desc: 'MD + 图片 + 配置', icon: FileArchive },
  { k: 'html', label: '单文件 HTML', desc: '图片内嵌，可离线分享', icon: FileCode2 },
  { k: 'docx', label: 'Word 文档', desc: 'A4 排版的 DOCX', icon: FileText },
  { k: 'site', label: '静态站点', desc: '可部署的完整站点', icon: Globe2 },
  { k: 'config', label: '配置 JSON', desc: '完整工作台状态', icon: Package },
  { k: 'bundle', label: '分享包', desc: '给客户的一键分享包', icon: Link2 },
]
const importOpts = [
  { label: 'Word 文档', desc: '从 .docx 导入条目', icon: FileText, action: 'docx' },
  { label: '表格', desc: '从 Excel/CSV 批量导入', icon: Table2, action: 'rows' },
  { label: 'Markdown', desc: '从 MD 文件导入', icon: FileCode2, action: 'md' },
]
const healthTone = (s: string) => s === 'ok' ? 'var(--success)' : s === 'warn' ? 'var(--warning)' : 'var(--danger)'
</script>

<template>
  <div class="config-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><Settings2 :size="22" /> 系统配置</h1>
        <p class="page-sub">分享治理、导入导出、健康体检、账号安全与系统信息。</p>
      </div>
    </div>

    <div class="cfg-grid">
      <!-- 分享治理 -->
      <section v-if="auth.isAdmin" class="card cfg-card">
        <div class="cfg-head"><Link2 :size="17" /> 分享链接治理</div>
        <div class="cfg-body">
          <p class="cfg-desc">控制在线分享链接的有效期与访问口令。从保存时刻起算。</p>
          <div class="form-row">
            <label class="field"><span>有效期</span>
              <select v-model.number="shareDays" class="select">
                <option :value="0">永久有效</option><option :value="7">7 天</option><option :value="30">30 天</option><option :value="90">90 天</option>
              </select>
            </label>
            <label class="field"><span>访问口令（留空=清除）</span><input v-model="sharePin" class="input" placeholder="设置后访客需输入" /></label>
          </div>
          <div class="share-status">
            <span>当前：{{ shareCfg.expired ? '已过期' : '生效中' }} · {{ shareCfg.pin ? '需口令' : '无需口令' }} · {{ shareCfg.expiresAt || '永久' }}</span>
            <button class="btn btn-sm" @click="copyUrl('/share')"><Copy :size="12" /> 复制链接</button>
            <a class="btn btn-sm" :href="'/share'" target="_blank"><ExternalLink :size="12" /> 打开</a>
          </div>
          <button class="btn btn-primary" style="margin-top:12px" @click="saveShareCfg"><Check :size="15" /> 保存治理设置</button>
        </div>
      </section>

      <!-- 导出 -->
      <section class="card cfg-card">
        <div class="cfg-head"><Download :size="17" /> 导出内容</div>
        <div class="cfg-body">
          <p class="cfg-desc">下载可直接交付的内容包，格式与原工作台完全一致。</p>
          <div class="opt-grid">
            <button v-for="o in exportOpts" :key="o.k" class="opt-item" @click="exportFile(o.k)">
              <component :is="o.icon" :size="17" /><div><strong>{{ o.label }}</strong><small>{{ o.desc }}</small></div>
            </button>
          </div>
        </div>
      </section>

      <!-- 导入 -->
      <section class="card cfg-card">
        <div class="cfg-head"><Upload :size="17" /> 导入内容</div>
        <div class="cfg-body">
          <p class="cfg-desc">从外部文档批量导入。导入前建议先备份。</p>
          <div class="opt-grid">
            <button v-for="o in importOpts" :key="o.action" class="opt-item" @click="router.push('/content/import')">
              <component :is="o.icon" :size="17" /><div><strong>{{ o.label }}</strong><small>{{ o.desc }}</small></div>
            </button>
          </div>
        </div>
      </section>

      <!-- 健康体检 -->
      <section v-if="auth.isAdmin" class="card cfg-card">
        <div class="cfg-head"><HeartPulse :size="17" /> 健康体检 <button class="icon-btn sm" @click="refreshHealth"><RefreshCw :size="14" :class="{ spin: healthLoading }" /></button></div>
        <div class="cfg-body">
          <div v-for="c in health" :key="c.name" class="health-row">
            <span class="health-dot" :style="{ background: healthTone(c.status) }"></span>
            <div><strong>{{ c.name }}</strong><small>{{ c.detail }}</small></div>
          </div>
          <div v-if="!health.length" class="muted">暂无体检数据</div>
        </div>
      </section>

      <!-- 打印与二维码 -->
      <section class="card cfg-card">
        <div class="cfg-head"><Printer :size="17" /> 打印与二维码</div>
        <div class="cfg-body">
          <div class="inline-actions">
            <a class="btn" :href="'/print'" target="_blank"><Printer :size="15" /> A4 打印文档</a>
            <a class="btn" :href="'/qr'" target="_blank"><QrCode :size="15" /> 分享二维码</a>
          </div>
        </div>
      </section>

      <!-- 账号安全 -->
      <section class="card cfg-card">
        <div class="cfg-head"><KeyRound :size="17" /> 账号安全</div>
        <div class="cfg-body">
          <p class="cfg-desc">当前账号：{{ auth.displayName }}（{{ auth.me?.role }}）</p>
          <p class="cfg-desc">使用 SMOM 工作台登录，退出或切换账号请在工作台操作。</p>
        </div>
      </section>

      <!-- 关于 -->
      <section class="card cfg-card">
        <div class="cfg-head"><Info :size="17" /> 关于</div>
        <div class="cfg-body">
          <div class="about-row"><span>产品</span><strong>MOM Knowledge Workbench</strong></div>
          <div class="about-row"><span>版本</span><strong>{{ version || '—' }}</strong></div>
          <div class="about-row"><span>数据条数</span><strong>{{ wb.items.length }} 条 · {{ wb.languages.length }} 语种</strong></div>
          <div class="about-row"><span>事实源</span><strong>Markdown + Frontmatter</strong></div>
          <div class="about-row"><span>架构</span><strong>单 Go 二进制 · 无需 Node/CDN</strong></div>
          <div class="about-row"><span>运行日志</span><RouterLink to="/system/logs" class="link">打开系统日志 →</RouterLink></div>
        </div>
      </section>
    </div>

    
  </div>
</template>

<style scoped>
.config-page { padding: 26px 32px; max-width: 1200px; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; }
.page-title svg { color: var(--accent); }
.page-head { margin-bottom: 20px; }
.cfg-grid { display: grid; grid-template-columns: repeat(2, 1fr); gap: 14px; align-items: start; }
.cfg-card { overflow: hidden; }
.cfg-head { display: flex; align-items: center; gap: 8px; padding: 12px 16px; border-bottom: 1px solid var(--border); background: var(--surface-sub); font-weight: 600; font-size: var(--fs-md); }
.cfg-head svg { color: var(--accent); }
.cfg-head .icon-btn { margin-left: auto; }
.cfg-body { padding: 16px; }
.cfg-desc { font-size: var(--fs-sm); color: var(--text-secondary); margin-bottom: 12px; line-height: 1.6; }
.form-row { display: grid; grid-template-columns: 1fr 1fr; gap: 10px; }
.field { display: flex; flex-direction: column; gap: 6px; }
.field > span { font-size: var(--fs-sm); color: var(--text-secondary); }
.share-status { display: flex; align-items: center; gap: 6px; margin-top: 12px; font-size: var(--fs-sm); color: var(--text-secondary); flex-wrap: wrap; }
.share-status span { flex: 1; min-width: 140px; }
.opt-grid { display: grid; grid-template-columns: repeat(2, 1fr); gap: 8px; }
.opt-item { display: flex; align-items: flex-start; gap: 9px; padding: 10px 11px; border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--surface); cursor: pointer; text-align: left; }
.opt-item:hover { border-color: var(--accent-border); background: var(--accent-soft); }
.opt-item svg { color: var(--accent); flex: none; margin-top: 2px; }
.opt-item strong { display: block; font-size: var(--fs-base); font-weight: 600; }
.opt-item small { display: block; font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 2px; }
.health-row { display: flex; align-items: flex-start; gap: 9px; padding: 8px 0; border-bottom: 1px solid var(--border); }
.health-row:last-child { border-bottom: none; }
.health-dot { width: 8px; height: 8px; border-radius: 50%; margin-top: 5px; flex: none; }
.health-row strong { display: block; font-size: var(--fs-base); }
.health-row small { display: block; font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 2px; line-height: 1.5; }
.inline-actions { display: flex; gap: 8px; flex-wrap: wrap; }
.about-row { display: flex; justify-content: space-between; padding: 8px 0; border-bottom: 1px solid var(--border); font-size: var(--fs-sm); }
.about-row:last-child { border-bottom: none; }
.about-row span { color: var(--text-secondary); }
.about-row strong { font-weight: 600; }
.about-row .link { color: var(--accent); font-weight: 600; text-decoration: none; }
.about-row .link:hover { text-decoration: underline; }
.spin { animation: spin .8s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.form { display: flex; flex-direction: column; gap: 14px; }
.warn-inline { display: flex; align-items: center; gap: 7px; margin-top: 12px; color: var(--warning); font-size: var(--fs-sm); }
.muted { color: var(--text-tertiary); font-size: var(--fs-sm); }
.icon-btn.sm { width: 22px; height: 22px; }
@media (max-width: 860px) { .config-page { padding: 18px 14px; } .cfg-grid { grid-template-columns: 1fr; } .form-row, .opt-grid { grid-template-columns: 1fr; } }
</style>
