<script setup lang="ts">
import { computed, ref, onMounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import {
  Image, Paperclip, LayoutTemplate, Search, Upload, Trash2, ExternalLink,
  RefreshCw, AlertTriangle, CheckCircle2, Copy, FileCode2, Eye, ImageOff, HardDrive,
} from 'lucide-vue-next'
import { useWorkbenchStore } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import { api } from '@/services/api/client'
import { toast } from '@/components/ui/toast'

const route = useRoute()
const wb = useWorkbenchStore()
const auth = useAuthStore()
const pickerProps = defineProps<{pick?: 'images'|'attachments'}>()
const chooseResource = defineEmits<{(event:'insert',name:string,title:string):void}>()
const kind = computed(() => pickerProps.pick || (route.path.includes('attachments') ? 'attachments' : route.path.includes('pages') ? 'pages' : 'images'))

const meta = computed(() => ({
  images: { title: '图片库', icon: Image, sub: '查看所有图片资源、引用次数与断链情况。' },
  attachments: { title: '附件库', icon: Paperclip, sub: '更新 HTML 附件后，所有引用原链接的问答会显示新内容。' },
  pages: { title: '交互页面库', icon: LayoutTemplate, sub: '嵌入问答的交互式 HTML 页面，带引用计数保护。' },
}[kind.value]))

const q = ref('')
const imgItems = ref<{ name: string; src: string; refs: number; referencedBy: string[] }[]>([])
const libItems = ref<{ name: string; title: string; size: number; mtime: number; version: number; refs: number }[]>([])
const report = ref<{ broken: { itemId: string; lang: string; src: string }[]; orphans: string[]; brokenHtml: { itemId: string; lang: string; src: string }[]; htmlFiles: number; referenced: number; files: number } | null>(null)
const loading = ref(false)
const preview = ref('')

const filteredImages = computed(() => imgItems.value.filter(i => !q.value || i.name.toLowerCase().includes(q.value.toLowerCase())))
const filteredLib = computed(() => libItems.value.filter(i => !q.value || (i.title + i.name).toLowerCase().includes(q.value.toLowerCase())))

async function refresh() {
  loading.value = true
  try {
    report.value = await api.get<typeof report.value>('/api/assets/check', true)
    // 图片库 = 所有被引用的图片 + 孤儿（从 report 取名字）
    const refMap = new Map<string, { src: string; refs: number; by: string[] }>()
    for (const it of wb.items) {
      for (const lang of Object.keys(it.translations || {})) {
        const tr = it.translations[lang]
        const add = (src: string) => {
          const name = src.split('/').pop()?.split('?')[0] || src
          const cur = refMap.get(name) || { src, refs: 0, by: [] }
          cur.refs++
          if (!cur.by.includes(wb.titleOf(it))) cur.by.push(wb.titleOf(it))
          refMap.set(name, cur)
        }
        for (const im of tr.qImages || []) if (im.src) add(im.src)
        const md = tr.a || ''
        for (const m of md.matchAll(/!\[[^\]]*\]\(([^)]+)\)/g)) add(m[1])
      }
    }
    const items: { name: string; src: string; refs: number; referencedBy: string[] }[] = []
    for (const [name, v] of refMap) items.push({ name, src: v.src, refs: v.refs, referencedBy: v.by })
    for (const name of report.value?.orphans || []) if (!refMap.has(name)) items.push({ name, src: './images/' + name, refs: 0, referencedBy: [] })
    imgItems.value = items.sort((a, b) => b.refs - a.refs)

    if (kind.value !== 'images') {
      const r = await api.get<{ items: typeof libItems.value }>('/api/html/lib', true)
      libItems.value = r.items || []
    }
  } catch { toast('资源数据加载失败', 'warning') }
  loading.value = false
}
onMounted(refresh)
watch(kind, refresh)
type Version = { number: number; hash: string; author: string; size: number; time: number; source: number }
type Attachment = typeof libItems.value[number]
const active = ref<Attachment>()
const versions = ref<Version[]>([])
const saving = ref(false)
const url = (f: Attachment) => '/api/html/versions/' + encodeURIComponent(f.name)
async function manage(f: Attachment) {
  try {
    const list = await api.get<Version[]>(url(f))
    versions.value = list.reverse()
    active.value = f
  } catch { toast('无法读取附件历史，请刷新或检查版本目录', 'warning') }
}
async function publish(file?: File, restore?: number) {
  const f = active.value
  const head = versions.value[0]
  if (!f || !head || saving.value || (!file && !restore)) return
  if (file && (!/\.html?$/i.test(file.name) || !file.size || file.size > 8388608)) return toast('请选择不超过 8 MB 的非空 HTML 文件', 'warning')
  const action = file ? '上传 ' + file.name : '恢复 v' + restore
  if (!confirm(action + ' 将生成新版本，影响 ' + f.refs + ' 条引用此附件的问答。继续吗？')) return
  const form = new FormData()
  form.set('base', String(head.number))
  form.set('hash', head.hash)
  if (file) form.set('file', file)
  else form.set('restore', String(restore))
  saving.value = true
  try {
    const result = await api.post<{changed: boolean}>(url(f), form)
    toast(result.changed ? '已发布新版本，原链接保持不变' : '内容相同，已跳过', 'success')
    await refresh()
    await manage(libItems.value.find(x => x.name === f.name) || f)
  } catch (e) {
    toast((e as {status?: number}).status === 409 ? '版本冲突或文件异常，请刷新后核对' : '更新失败，请刷新后核对附件', 'warning')
  } finally { saving.value = false }
}
function selectFile(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (file) void publish(file)
}

async function cleanupOrphans() {
  if (!auth.isAdmin) return toast('仅管理员可清理', 'warning')
  const n = report.value?.orphans?.length || 0
  if (!n) return toast('没有孤儿图片')
  if (!confirm(`将 ${n} 张未引用的图片移到回收目录（可恢复），确定继续？`)) return
  try {
    const r = await api.post<{ moved: number; trash: string }>('/api/assets/cleanup', {})
    toast(`已清理 ${r.moved} 张孤儿图片`, 'success')
    refresh()
  } catch { toast('清理失败', 'error') }
}

async function copyReference(value:string) {
  try {
    await navigator.clipboard.writeText(value)
  } catch {
    const field=document.createElement('textarea')
    field.value=value
    field.readOnly=true
    field.style.cssText='position:fixed;top:0;left:0;opacity:0'
    const active=document.activeElement
    ;(active?.closest('dialog') || document.body).append(field)
    let copied=false
    try { field.focus(); field.select(); copied=document.execCommand('copy') } catch {} finally {
      field.remove()
      if(active instanceof HTMLElement) active.focus()
    }
    if(!copied){window.prompt('请按 Ctrl+C 复制引用',value); return}
  }
  toast('Markdown 引用已复制','success')
}
function copySrc(src:string){void copyReference('![image]('+src+')')}
function copyAttachment(f:Attachment){
  void copyReference('['+(f.title||f.name).replace(/[\[\]\r\n]/g,' ')+'](html:'+f.name+')')
}
function imgUrl(name: string) { return '/images/' + name }
function fullImgUrl(src: string) {
  if (/^https?:|data:/.test(src)) return src
  const name = src.split('/').pop() || src
  return '/images/' + name
}
function fmtSize(n: number) { return n < 1024 ? n + ' B' : n < 1048576 ? (n / 1024).toFixed(1) + ' KB' : (n / 1048576).toFixed(1) + ' MB' }
function fmtTime(n: number) { return new Date(n * 1000).toLocaleDateString('zh-CN') }
function openPreview(name: string) { preview.value = '/html/' + name }
</script>

<template>
  <div class="res-page">
    <div class="page-head">
      <div>
        <h1 class="page-title"><component :is="meta.icon" :size="22" /> {{ meta.title }}</h1>
        <p class="page-sub">{{ meta.sub }}</p>
      </div>
      <div class="head-actions">
        <div class="search-box"><Search :size="15" /><input v-model="q" placeholder="搜索…" /></div>
        <button class="btn" :disabled="loading" @click="refresh"><RefreshCw :size="15" :class="{ spin: loading }" /> 刷新</button>
        <button v-if="kind === 'images' && !pickerProps.pick && auth.isAdmin && report?.orphans?.length" class="btn btn-danger" @click="cleanupOrphans"><Trash2 :size="15" /> 清理孤儿（{{ report.orphans.length }}）</button>
      </div>
    </div>

    <!-- 资源概览 -->
    <div v-if="kind === 'images' && report" class="res-stats">
      <div class="card res-stat"><HardDrive :size="18" /><div><strong>{{ report.files }}</strong><span>图片文件</span></div></div>
      <div class="card res-stat"><CheckCircle2 :size="18" /><div><strong>{{ report.referenced }}</strong><span>被引用</span></div></div>
      <div class="card res-stat warn"><AlertTriangle :size="18" /><div><strong>{{ report.orphans?.length || 0 }}</strong><span>孤儿图片</span></div></div>
      <div class="card res-stat danger"><ImageOff :size="18" /><div><strong>{{ report.broken?.length || 0 }}</strong><span>断链引用</span></div></div>
    </div>

    <!-- 断链警告 -->
    <div v-if="kind === 'images' && report?.broken?.length" class="notice">
      <AlertTriangle :size="16" /> 发现 {{ report.broken.length }} 处图片断链：{{ report.broken.slice(0, 3).map(b => b.src).join('、') }}{{ report.broken.length > 3 ? '…' : '' }}
    </div>

    <!-- 图片库 -->
    <div v-if="kind === 'images'" class="img-grid">
      <div v-for="im in filteredImages" :key="im.name" class="card img-card">
        <div class="img-thumb"><img :src="fullImgUrl(im.src)" :alt="im.name" loading="lazy" /></div>
        <div class="img-info">
          <div class="img-name" :title="im.name">{{ im.name }}</div>
          <div class="img-meta">
            <span class="ref-badge" :class="{ zero: im.refs === 0 }">引用 {{ im.refs }}</span>
            <span v-if="im.refs === 0" class="orphan-tag">孤儿</span>
          </div>
          <div v-if="im.referencedBy.length" class="img-by" :title="im.referencedBy.join('、')">用于：{{ im.referencedBy.slice(0, 2).join('、') }}</div>
          <div class="img-actions">
            <button v-if="pickerProps.pick" type="button" class="btn btn-sm btn-primary" @click="chooseResource('insert',im.name,im.name)">插入图片</button>
            <button v-else class="btn btn-sm" @click="copySrc(im.src)"><Copy :size="12" /> 复制引用</button>
            <a class="btn btn-sm" :href="fullImgUrl(im.src)" target="_blank"><ExternalLink :size="12" /> 查看</a>
          </div>
        </div>
      </div>
      <div v-if="!filteredImages.length" class="empty"><ImageOff :size="34" :stroke-width="1.4" /><div class="empty-title">暂无图片</div></div>
    </div>

    <!-- 附件/页面库 -->
    <div v-if="kind !== 'images'" class="card lib-wrap">
      <table class="table">
        <thead><tr><th>名称</th><th>版本</th><th>大小</th><th>更新时间</th><th>引用数</th><th>操作</th></tr></thead>
        <tbody>
          <tr v-for="f in filteredLib" :key="f.name">
            <td><div class="lib-title"><FileCode2 :size="15" /> {{ f.title }}</div><div class="lib-name">{{ f.name }}</div></td>
            <td>{{ f.version ? "v" + f.version : "需核对" }}</td><td>{{ fmtSize(f.size) }}</td>
            <td>{{ fmtTime(f.mtime) }}</td>
            <td><span class="ref-badge" :class="{ zero: f.refs === 0 }">{{ f.refs }}</span></td>
            <td><button v-if="pickerProps.pick" type="button" class="btn btn-sm btn-primary" @click="chooseResource('insert',f.name,f.title||f.name)">插入附件</button>
            <button v-else class="btn btn-sm" @click="copyAttachment(f)">复制引用</button>
            <button class="btn btn-sm" @click="openPreview(f.name)"><Eye :size="13" /> 预览</button> <button v-if="!pickerProps.pick && auth.isAdmin" class="btn btn-sm" @click="manage(f)">更新与历史</button></td>
          </tr>
        </tbody>
      </table>
      <div v-if="!filteredLib.length" class="empty"><LayoutTemplate :size="34" :stroke-width="1.4" /><div class="empty-title">暂无交互页面</div><div class="empty-desc">可在编辑器中上传 HTML 交互页面</div></div>
    </div>

    <!-- 预览 -->
    <Teleport to="body">
      <div v-if="active" class="overlay">
        <section class="modal modal-wide" role="dialog" aria-label="附件版本管理">
          <div class="modal-head"><strong>{{ active.title }} · 版本管理</strong><button class="icon-btn" :disabled="saving" @click="active = undefined">关闭</button></div>
          <div class="modal-body">
            <p>{{ active.name }} · {{ active.refs }} 条问答引用 · 更新保留原链接</p>
            <label class="btn">上传新版本<input hidden type="file" accept=".htm,.html" :disabled="saving" @change="selectFile"></label> HTML 文件，最大 8 MB
            <table class="table"><thead><tr><th>版本</th><th>时间</th><th>操作人</th><th>大小</th><th>操作</th></tr></thead>
            <tbody><tr v-for="(v,i) in versions" :key="v.number">
              <td>v{{ v.number }} {{ i === 0 ? '当前' : '' }} {{ v.source ? '恢复自 v' + v.source : '' }}</td>
              <td>{{ new Date(v.time * 1000).toLocaleString() }}</td><td>{{ v.author }}</td><td>{{ fmtSize(v.size) }}</td>
              <td><button class="btn btn-sm" @click="preview = url(active) + '?preview=' + v.number">预览</button>
              <button v-if="i" class="btn btn-sm" :disabled="saving" @click="publish(undefined, v.number)">恢复此版</button></td>
            </tr></tbody></table>
          </div>
        </section>
      </div>
      <div v-if="preview" class="overlay" @mousedown.self="preview = ''">
        <div class="modal modal-wide">
          <div class="modal-head"><div class="modal-title">{{ preview.split('/').pop() }}</div><button class="icon-btn" @click="preview = ''">✕</button></div>
          <div class="modal-body preview-body"><iframe :src="preview" sandbox="allow-scripts"></iframe></div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.res-page { padding: 26px 32px; max-width: 1400px; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 18px; }
.page-title { font-size: var(--fs-2xl); font-weight: 600; display: flex; align-items: center; gap: 10px; }
.page-title svg { color: var(--accent); }
.page-sub { color: var(--text-secondary); margin-top: 5px; }
.head-actions { display: flex; gap: 8px; }
.search-box { display: flex; align-items: center; gap: 7px; height: var(--control-h); padding: 0 10px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); color: var(--text-tertiary); }
.search-box input { border: none; outline: none; background: transparent; width: 150px; }
.spin { animation: spin .8s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.res-stats { display: grid; grid-template-columns: repeat(4, 1fr); gap: 10px; margin-bottom: 14px; }
.res-stat { display: flex; align-items: center; gap: 12px; padding: 14px 16px; color: var(--accent); }
.res-stat.warn { color: var(--warning); }
.res-stat.danger { color: var(--danger); }
.res-stat div { display: flex; flex-direction: column; }
.res-stat strong { font-size: 22px; color: var(--text); line-height: 1; }
.res-stat span { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 3px; }
.notice { display: flex; align-items: center; gap: 8px; padding: 10px 14px; margin-bottom: 14px; background: var(--danger-soft); color: var(--danger); border-radius: var(--radius-sm); font-size: var(--fs-sm); }
.img-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(210px, 1fr)); gap: 12px; }
.img-card { overflow: hidden; }
.img-thumb { height: 130px; background: var(--surface-sub); display: flex; align-items: center; justify-content: center; overflow: hidden; border-bottom: 1px solid var(--border); }
.img-thumb img { width: 100%; height: 100%; object-fit: cover; }
.img-info { padding: 11px 12px; }
.img-name { font-size: var(--fs-sm); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.img-meta { display: flex; align-items: center; gap: 6px; margin-top: 6px; }
.ref-badge { padding: 1px 7px; border-radius: 4px; background: var(--success-soft); color: var(--success); font-size: var(--fs-xs); }
.ref-badge.zero { background: var(--surface-hover); color: var(--text-tertiary); }
.orphan-tag { padding: 1px 6px; border-radius: 4px; background: var(--warning-soft); color: var(--warning); font-size: var(--fs-xs); }
.img-by { margin-top: 6px; font-size: var(--fs-xs); color: var(--text-tertiary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.img-actions { display: flex; gap: 5px; margin-top: 9px; }
.lib-wrap { overflow: auto; }
.lib-title { display: flex; align-items: center; gap: 6px; font-weight: 600; }
.lib-title svg { color: var(--accent); }
.lib-name { font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 2px; }
.preview-body { padding: 0; height: 70vh; }
.preview-body iframe { width: 100%; height: 100%; border: none; }
@media (max-width: 860px) { .res-page { padding: 18px 14px; } .page-head { flex-direction: column; } .res-stats { grid-template-columns: repeat(2, 1fr); } }
</style>
