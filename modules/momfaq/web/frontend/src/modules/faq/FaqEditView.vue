<script setup lang="ts">
// 问题编辑：以「填写一个问题和它的答案」为中心，不是写一篇文章。
//   左：问题标题 + 答案正文（可视化 / Markdown 双模式）
//   右：分类、标签、语言、状态、更新说明
// 结构化小节通过约定的二级标题实现（原因分析 / 解决方案 / 操作步骤 / 注意事项），
// 一键插入模板，详情页会自动按小节排版。
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter, onBeforeRouteLeave } from 'vue-router'
import {
  ArrowLeft, Save, Bold, Italic, Heading2, List, ListOrdered, Quote,
  Table2, Image as ImageIcon, Link2, Code2, Eye, Plus, X, Check,
  Lightbulb, AlertTriangle, Layers, Tag as TagIcon, Languages, Loader2,
} from 'lucide-vue-next'
import { useWorkbenchStore, type Item } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import ResourcesView from '../resources/ResourcesView.vue'
import RichTextEditor from '@/components/editor/RichTextEditor.vue'
import { toast } from '@/components/ui/toast'
import { api } from '@/services/api/client'
import { applyTool, type TextAreaApi } from '@/utils/editorTools'
import { statusMeta } from '@/services/faq'

const route = useRoute()
const router = useRouter()
const wb = useWorkbenchStore()
const auth = useAuthStore()

const isNew = computed(() => route.name === 'faq-new')
const editId = computed(() => (route.params.id ? String(route.params.id) : ''))
const existing = computed<Item | null>(() => (isNew.value ? null : wb.items.find(i => i.id === editId.value) || null))
const missing = computed(() => !isNew.value && !existing.value)

const langs = computed(() => (wb.languages.length ? wb.languages : [{ code: wb.master, name: wb.master }]))
const lang = ref(String(route.query.lang || wb.master))
const mode = ref<'visual' | 'md'>('visual')
const saving = ref(false)
const dirty = ref(false)

interface Draft { q: string; a: string; status: string }
const drafts = reactive<Record<string, Draft>>({})
const category = ref('')
const tags = ref<string[]>([])
const summary = ref('')
const minor = ref(false)
const reviewDays = ref(0)
const owner = ref('')
const tagInput = ref('')
const richEl = ref<InstanceType<typeof RichTextEditor> | null>(null)
const mdEl = ref<HTMLTextAreaElement | null>(null)
const fileEl = ref<HTMLInputElement | null>(null)
const htmlEl = ref<HTMLInputElement | null>(null)
const uploadingHTML = ref(false)
const tableOpen = ref(false)
const linkOpen = ref(false)
const linkUrl = ref('https://')

const cur = computed<Draft>(() => drafts[lang.value] || { q: '', a: '', status: 'draft' })

function ensureDrafts() {
  for (const l of langs.value) {
    const t = existing.value?.translations?.[l.code]
    drafts[l.code] = drafts[l.code] || { q: t?.q || '', a: t?.a || '', status: t?.status || 'draft' }
  }
}

function init() {
  if (existing.value) {
    category.value = existing.value.category || wb.categories[0] || '未分类'
    tags.value = [...(existing.value.tags || [])]
    reviewDays.value = existing.value.reviewDays || 0
    const masterTr = existing.value.translations?.[wb.master]
    owner.value = masterTr?.owner || ''
    lang.value = String(route.query.lang || wb.master)
  } else {
    category.value = String(route.query.cat || wb.categories[0] || '未分类')
    tags.value = []
    reviewDays.value = 0
    lang.value = wb.master
  }
  ensureDrafts()
  // 从搜索空态带词过来：预填标题，省去重复输入，形成「搜不到→补一条」闭环。
  const seededQ = String(route.query.q || '').trim()
  if (!existing.value && seededQ && drafts[wb.master]) {
    drafts[wb.master].q = seededQ.slice(0, 200)
  }
}

// 数据在壳层已加载完成，setup 阶段就把草稿建好，避免首帧 v-model 落到临时对象上。
init()

onMounted(() => {
  if (!auth.canEdit) { toast('当前账号只有只读权限', 'warning'); router.replace('/faq') }
})

// 未保存离开提醒
onBeforeRouteLeave(() => {
  if (uploadingImage.value || uploadingHTML.value) return false
  if (!dirty.value || saving.value) return true
  return confirm('还有未保存的修改，确定离开？')
})

const catOptions = computed(() => {
  const set = new Set([...wb.categories, category.value].filter(Boolean))
  return [...set]
})
const tagOptions = computed(() => {
  const lib = wb.data?.tagLibrary || []
  return [...new Set([...lib, ...tags.value])]
})
const filledCount = computed(() => langs.value.filter(l => (drafts[l.code]?.q || '').trim()).length)

const statusChoices = [
  { v: 'draft', label: '完善中', hint: '还在补充，先存起来' },
  { v: 'review', label: '待审核', hint: '已写完，等确认' },
  { v: 'synced', label: '已解决', hint: '确认可用，对外展示' },
]

// ---------- 正文工具 ----------
function touch() { dirty.value = true }
function run(kind: string) {
  if (mode.value === 'visual') richEl.value?.run(kind)
  else if (mdEl.value) applyTool(mdEl.value as unknown as TextAreaApi, kind, { url: linkUrl.value })
  touch()
}
function insertStructure() {
  const tpl = [
    '## 问题描述',
    '',
    '在什么页面、做什么操作时，出现了什么现象。',
    '',
    '## 原因分析',
    '',
    '- 原因一',
    '- 原因二',
    '',
    '## 解决方案',
    '',
    '1. 第一步',
    '2. 第二步',
    '',
    '## 注意事项',
    '',
    '> 操作前请确认……',
    '',
  ].join('\n')
  if (mode.value === 'visual') richEl.value?.appendMarkdown(tpl)
  else if (mdEl.value) mdEl.value.value = (mdEl.value.value || '') + (mdEl.value.value ? '\n' : '') + tpl
  cur.value.a = mode.value === 'visual' ? cur.value.a : (mdEl.value?.value || '')
  touch()
  toast('已插入结构模板，把内容填进去就行', 'success')
}
function applyLink() {
  if (!linkUrl.value.trim()) return
  if (mode.value === 'visual') richEl.value?.setLink(linkUrl.value.trim())
  else if (mdEl.value) applyTool(mdEl.value as unknown as TextAreaApi, 'link', { url: linkUrl.value.trim() })
  linkOpen.value = false
  touch()
}
const library = ref<'images'|'attachments'>('images')
const libraryDialog = ref<HTMLDialogElement>()
const browsing=ref(false)
function browse(kind:'images'|'attachments'){
  library.value=kind
  browsing.value=true
  libraryDialog.value?.showModal()
}
function insertExisting(name:string,title:string){
  libraryDialog.value?.close()
  const image=library.value==='images'
  const label=title.replace(/[\r\n]/g,' ').replace(/[\\[\]<>*_~`]/g,'\\$&')
  const md='\n\n'+(image?'!':'')+'['+label+']('+(image?'./images/':'html:')+name+')\n\n'
  if(mode.value==='visual'){
    if(image) richEl.value?.insertImage('/images/'+name,title)
    else richEl.value?.appendMarkdown(md)
  }else if(mdEl.value){
    const area=mdEl.value
    area.setRangeText(md,area.selectionStart,area.selectionEnd,'end')
    cur.value.a=area.value
    area.focus()
  }
  touch()
}
async function pickHTML(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file || uploadingHTML.value) return
  const draft = cur.value
  const fd = new FormData()
  fd.append('file', file)
  uploadingHTML.value = true
  try {
    const { name, title } = await api.post<{ name: string; title: string }>('/api/html', fd)
    const label = (title || file.name).replace(/[\r\n]/g, ' ').replace(/[\\[\]<>*_~`]/g, '\\$&')
    const md = '\n\n[' + label + '](html:' + name + ')\n\n'
    if (draft === cur.value && mode.value === 'visual' && richEl.value) richEl.value.appendMarkdown(md)
    else if (draft === cur.value && mdEl.value) {
      const area = mdEl.value
      draft.a = area.value.slice(0, area.selectionStart) + md + area.value.slice(area.selectionEnd)
    } else draft.a += md
    touch()
    toast('已上传 HTML 附件，请保存问题', 'success')
  } catch (error) { toast('附件上传失败：' + (error as Error).message, 'error') }
  finally { input.value = ''; uploadingHTML.value = false }
}
const uploadingImage = ref(false)
function pickImage(e: Event) {
  const input = e.target as HTMLInputElement
  const files = Array.from(input.files || [])
  input.value = ''
  if (files.length) void insertImages(files)
}

function pasteImage(e: ClipboardEvent) {
  const files = Array.from(e.clipboardData?.files || []).filter(f => f.type.startsWith('image/'))
  if (!files.length) return
  e.preventDefault()
  e.stopPropagation()
  void insertImages(files)
}

async function insertImages(files: File[]) {
  if (!auth.canEdit || saving.value) return
  if (uploadingImage.value) return toast('图片上传中，请稍后再粘贴', 'warning')
  const md = mdEl.value
  const rich = richEl.value
  const draft = cur.value
  uploadingImage.value = true
  try {
    for (const file of files) {
      if (file.size > 16 * 1024 * 1024) { toast('单张图片不能超过 16 MB', 'warning'); continue }
      const fd = new FormData()
      fd.append('file', file, file.name || 'screenshot.png')
      fd.append('kind', 'a')
      const r = await api.post<{ src: string; url: string; alt: string }>('/api/images', fd)
      if (cur.value !== draft || (!r.url && !r.src)) throw Error()
      if (md) {
        const tag = '\n![' + (r.alt || '截图').replace(/[\[\]\r\n]/g, '') + '](' + (r.src || r.url) + ')\n'
        md.setRangeText(tag, md.selectionStart, md.selectionEnd, 'end')
        draft.a = md.value
        md.focus()
      } else if (rich) rich.insertImage(r.url || r.src, r.alt || '截图')
      else throw Error()
      touch()
    }
  } catch { toast('图片插入失败，请检查格式和网络后重试', 'error') }
  finally { uploadingImage.value = false }
}
function onMdInput() { if (mdEl.value) cur.value.a = mdEl.value.value; touch() }

// ---------- 标签 ----------
function addTag(name: string) {
  const t = (name || '').trim().replace(/^#/, '')
  if (!t) return
  if (!tags.value.includes(t)) { tags.value.push(t); touch() }
  tagInput.value = ''
}
function removeTag(t: string) { tags.value = tags.value.filter(x => x !== t); touch() }
function toggleTag(t: string) {
  if (tags.value.includes(t)) removeTag(t)
  else addTag(t)
}

// ---------- 保存 ----------
async function save(goDetail = true) {
  if (uploadingImage.value || uploadingHTML.value) return
  if (!auth.canEdit) return
  const q = (cur.value.q || '').trim()
  if (!q) { toast('先把问题标题写上——用用户会问的那句话', 'warning'); return }

  saving.value = true
  try {
    let item = existing.value
    if (!item) {
      item = wb.createItem(category.value)
      wb.addItem(item)
    }
    item.category = category.value || '未分类'
    item.tags = [...tags.value]
    item.reviewDays = reviewDays.value || 0
    item.updatedAt = new Date().toISOString().slice(0, 19).replace('T', ' ')

    for (const l of langs.value) {
      const d = drafts[l.code]
      if (!d) continue
      const prev = item.translations[l.code]
      const shouldKeep = prev?.q?.trim() || d.q.trim() || d.a.trim()
      if (!shouldKeep) continue
      const status = l.code === lang.value ? (d.status || prev?.status || 'draft') : (prev?.status || 'draft')
      item.translations[l.code] = {
        q: d.q, a: d.a, qImages: prev?.qImages || [], status,
        owner: l.code === wb.master ? (owner.value || prev?.owner || '') : (prev?.owner || ''),
        due: prev?.due || '', note: prev?.note || '',
      }
    }

    const r = await wb.save({ summary: summary.value.trim() || (isNew.value ? '新建问题' : '编辑问题'), minor: minor.value })
    if (r !== 'ok') {
      toast(r === 'conflict' ? '内容已被他人修改，请刷新后重试' : (wb.error || '保存失败'), 'error')
      return
    }
    dirty.value = false
    toast(isNew.value ? '问题已保存' : '修改已保存', 'success')
    if (goDetail) router.replace({ path: `/faq/${item.id}`, query: { lang: lang.value } })
    else { summary.value = ''; minor.value = false }
  } catch (e) {
    toast('保存失败：' + (e as Error).message, 'error')
  } finally {
    saving.value = false
  }
}

function newCategory() {
  const n = window.prompt('新分类名称')
  if (!n || !n.trim()) return
  category.value = n.trim()
  if (!wb.categories.includes(n.trim())) wb.categories.push(n.trim())
  touch()
}

function cancel() {
  if (dirty.value && !confirm('放弃未保存的修改？')) return
  if (isNew.value) router.push('/faq')
  else router.push(`/faq/${editId.value}`)
}

const tools = [
  { k: 'bold', icon: Bold, title: '加粗' },
  { k: 'italic', icon: Italic, title: '斜体' },
  { k: 'h', icon: Heading2, title: '小标题' },
  { k: 'ul', icon: List, title: '无序列表' },
  { k: 'ol', icon: ListOrdered, title: '有序步骤' },
  { k: 'quote', icon: Quote, title: '引用 / 注意事项' },
]
</script>

<template>
  <div v-if="missing" class="page">
    <div class="empty">
      <div class="empty-title">找不到这条问题</div>
      <div class="empty-desc">它可能已被删除，或者链接里的 ID 不对。</div>
      <div style="margin-top:16px"><button class="btn" @click="router.push('/faq')">返回问题库</button></div>
    </div>
  </div>

  <div v-else class="edit">
    <!-- 顶栏：标题 + 动作 -->
    <header class="edit-head">
      <button class="back" @click="cancel"><ArrowLeft :size="15" /> 返回</button>
      <div class="head-title">
        <span class="eyebrow">{{ isNew ? '新建问题' : '编辑问题' }}</span>
        <h1 class="h1">{{ isNew ? '记录一个新问题' : '修改这个问题' }}</h1>
      </div>
      <div class="head-actions">
        <span v-if="dirty" class="dirty"><span class="dot"></span> 未保存</span>
        <button class="btn btn-sm" :disabled="saving || uploadingImage || uploadingHTML" @click="save(false)">保存但不离开</button>
        <button class="btn btn-sm btn-primary" :disabled="saving || uploadingImage || uploadingHTML" @click="save(true)">
          <Loader2 v-if="saving" :size="13" class="spin" /><Save v-else :size="14" /> 保存
        </button>
      </div>
    </header>

    <div class="edit-body">
      <!-- 主表单 -->
      <main class="form">
        <label class="field-q">
          <span class="field-label">问题标题 <b>必填</b></span>
          <textarea
            v-model="cur.q" class="q-input" rows="2" maxlength="200"
            placeholder="用用户会问的那句话，例如：工单下达后为什么没有生成条码？"
            @input="touch"
          ></textarea>
          <span class="field-hint">写「现象 + 场景」，不要写「关于……的说明」。用户搜的就是这句话。</span>
        </label>

        <div class="editor-block" @paste.capture="pasteImage">
          <div class="editor-head">
            <span class="field-label">答案 / 解决过程</span>
            <span class="spacer"></span>
            <div class="langs-mini">
              <button
                v-for="l in langs" :key="l.code" class="lang-mini"
                :class="{ on: lang === l.code, filled: (drafts[l.code]?.q || '').trim() }"
                :disabled="uploadingImage" @click="lang = l.code"
              >
                {{ l.name }}<span v-if="(drafts[l.code]?.q || '').trim()" class="lang-dot"></span>
              </button>
            </div>
          </div>

          <!-- 工具条 -->
          <div class="toolbar">
            <div class="seg mode-seg">
              <button class="seg-btn" :class="{ on: mode === 'visual' }" :disabled="uploadingImage" @click="mode = 'visual'"><Eye :size="13" /> 可视化</button>
              <button class="seg-btn" :class="{ on: mode === 'md' }" :disabled="uploadingImage" @click="mode = 'md'"><Code2 :size="13" /> Markdown</button>
            </div>
            <span class="divider-v"></span>
            <template v-if="mode === 'visual'">
              <button v-for="t in tools" :key="t.k" class="tool" :title="t.title" @click="run(t.k)">
                <component :is="t.icon" :size="15" />
              </button>
              <button class="tool" title="表格" @click="tableOpen = !tableOpen"><Table2 :size="15" /></button>
              <button class="tool" title="上传图片" @click="fileEl?.click()"><ImageIcon :size="15" /></button>
              <button class="tool" title="插入链接" @click="linkOpen = !linkOpen"><Link2 :size="15" /></button>
            </template>
            <template v-else>
              <button class="tool-text" title="加粗" @click="run('bold')">B</button>
              <button class="tool-text" title="斜体" @click="run('italic')"><i>I</i></button>
              <button class="tool" title="小标题" @click="run('h')"><Heading2 :size="15" /></button>
              <button class="tool" title="列表" @click="run('ul')"><List :size="15" /></button>
              <button class="tool" title="步骤" @click="run('ol')"><ListOrdered :size="15" /></button>
              <button class="tool" title="引用" @click="run('quote')"><Quote :size="15" /></button>
              <button class="tool" title="上传图片" @click="fileEl?.click()"><ImageIcon :size="15" /></button>
            </template>
            <span class="spacer"></span>
            <button type="button" class="btn btn-sm" @click="browse('images')">图片库</button>
            <button type="button" class="btn btn-sm" @click="browse('attachments')">附件库</button>
            <button type="button" class="btn btn-sm btn-ghost" :disabled="uploadingHTML" @click="htmlEl?.click()">{{ uploadingHTML ? '上传中…' : '上传 HTML 附件' }}</button>
            <button class="btn btn-sm btn-ghost" @click="insertStructure"><Layers :size="13" /> 插入结构模板</button>
          </div>

          <div v-if="tableOpen" class="inline-pop">
            <span>插入表格</span>
            <button class="mini" @click="run('table'); tableOpen = false">3 × 3</button>
            <button class="mini" @click="richEl?.run('table', { rows: 4, cols: 4 }); tableOpen = false">4 × 4</button>
          </div>
          <div v-if="linkOpen" class="inline-pop">
            <input v-model="linkUrl" class="input" placeholder="https://…" @keyup.enter="applyLink" />
            <button class="mini" @click="applyLink">插入</button>
          </div>

          <RichTextEditor
            v-if="mode === 'visual'" ref="richEl" v-model="cur.a"
            placeholder="写清楚三件事：出现了什么现象、为什么、怎么解决。用「插入结构模板」可以自动分好小节。"
            @change="touch"
          />
          <textarea
            v-else ref="mdEl" v-model="cur.a" class="md-input"
            placeholder="## 原因分析&#10;&#10;## 解决方案&#10;&#10;## 操作步骤"
            @input="onMdInput"
          ></textarea>

          <div class="editor-foot">
            <span class="field-hint">
              <Lightbulb :size="12" /> {{ uploadingImage ? '图片上传中…' : 'Ctrl+V 粘贴图片，点选图片可调整宽度。' }} 建议分小节：原因分析 / 解决方案 / 操作步骤 / 注意事项。详情页会自动编号排版。
            </span>
            <span class="count num">{{ (cur.a || '').replace(/\s/g, '').length }} 字</span>
          </div>
        </div>

        <dialog ref="libraryDialog" class="resource-picker" @close="browsing=false">
          <div class="picker-actions">
            <button type="button" class="btn btn-primary" @click="libraryDialog?.close(); (library==='images'?fileEl:htmlEl)?.click()">{{library==='images'?'上传图片':'上传 HTML 附件'}}</button>
            <button type="button" class="btn" @click="libraryDialog?.close()">关闭</button>
          </div>
          <ResourcesView v-if="browsing" :key="library" :pick="library" @insert="insertExisting"/>
        </dialog>
        <input ref="fileEl" type="file" accept="image/*" hidden @change="pickImage" />
        <input ref="htmlEl" type="file" accept=".html,.htm" hidden @change="pickHTML" />

        <!-- 更新说明 -->
        <div class="row-2">
          <label class="field">
            <span class="field-label">更新说明</span>
            <input v-model="summary" class="input" placeholder="一句话说明这次改了什么（会写进最近更新）" @input="touch" />
          </label>
          <label class="check">
            <input v-model="minor" type="checkbox" @change="touch" />
            <span>微小修改（在更新记录里折叠）</span>
          </label>
        </div>
      </main>

      <!-- 侧栏设置 -->
      <aside class="side">
        <section class="side-block">
          <div class="side-head"><TagIcon :size="14" /> 状态</div>
          <div class="status-list">
            <button
              v-for="s in statusChoices" :key="s.v" class="status-opt"
              :class="{ on: cur.status === s.v, [`st-${s.v}`]: true }"
              @click="cur.status = s.v; touch()"
            >
              <span class="status-name">{{ s.label }}<span class="status-hint">{{ s.hint }}</span></span>
              <Check v-if="cur.status === s.v" :size="14" />
            </button>
          </div>
          <p class="side-note">当前状态：{{ statusMeta(cur.status).label }}</p>
        </section>

        <section class="side-block">
          <div class="side-head"><Layers :size="14" /> 分类</div>
          <select v-model="category" class="select" @change="touch">
            <option v-for="c in catOptions" :key="c" :value="c">{{ c }}</option>
          </select>
          <button class="side-link" @click="newCategory">
            <Plus :size="12" /> 新建分类
          </button>
        </section>

        <section class="side-block">
          <div class="side-head"><TagIcon :size="14" /> 标签</div>
          <div v-if="tags.length" class="tag-picked">
            <span v-for="t in tags" :key="t" class="tag-picked-item">
              {{ t }}<button @click="removeTag(t)"><X :size="10" /></button>
            </span>
          </div>
          <input
            v-model="tagInput" class="input" placeholder="输入后回车添加，例如：条码 / 工单"
            @keyup.enter="addTag(tagInput)"
          />
          <div class="tag-suggest">
            <button
              v-for="t in tagOptions.filter(x => !tags.includes(x)).slice(0, 8)" :key="t"
              class="tag-sug" @click="toggleTag(t)"
            >+ {{ t }}</button>
          </div>
        </section>

        <section class="side-block">
          <div class="side-head"><Languages :size="14" /> 语言完成度</div>
          <div class="lang-rows">
            <button v-for="l in langs" :key="l.code" class="lang-row" :class="{ on: lang === l.code }" :disabled="uploadingImage" @click="lang = l.code">
              <span class="lang-name">{{ l.name }}</span>
              <span class="lang-state" :class="{ done: (drafts[l.code]?.q || '').trim() }">
                {{ (drafts[l.code]?.q || '').trim() ? '已填写' : '未填写' }}
              </span>
            </button>
          </div>
          <p class="side-note">{{ filledCount }} / {{ langs.length }} 个语言有内容</p>
        </section>

        <section class="side-block">
          <div class="side-head"><AlertTriangle :size="14" /> 维护</div>
          <label class="field">
            <span class="field-label">负责人</span>
            <input v-model="owner" class="input" placeholder="谁负责这条答案" @input="touch" />
          </label>
          <label class="field">
            <span class="field-label">复核周期（天，0 表示不设）</span>
            <input v-model.number="reviewDays" class="input" type="number" min="0" max="3650" @input="touch" />
          </label>
        </section>

        <div class="side-actions">
          <button class="btn btn-primary" :disabled="saving || uploadingImage || uploadingHTML" @click="save(true)">
            <Loader2 v-if="saving" :size="14" class="spin" /><Save v-else :size="14" />
            {{ isNew ? '保存并查看' : '保存修改' }}
          </button>
          <button class="btn" :disabled="saving || uploadingImage || uploadingHTML" @click="cancel">取消</button>
        </div>
      </aside>
    </div>
  </div>
</template>

<style scoped>
.edit { max-width: 1240px; margin: 0 auto; padding: 24px 36px 72px; }

.edit-head {
  display: flex; align-items: center; gap: 18px;
  padding-bottom: 18px; border-bottom: 1px solid var(--border-strong);
}
.back {
  display: inline-flex; align-items: center; gap: 5px; flex: none;
  border: 0; background: transparent; color: var(--text-secondary);
  font-size: var(--fs-sm); cursor: pointer; padding: 0;
}
.back:hover { color: var(--accent); }
.head-title { flex: 1; min-width: 0; }
.h1 { font-size: var(--fs-xl); font-weight: 650; letter-spacing: -.02em; margin-top: 3px; }
.head-actions { display: flex; align-items: center; gap: 8px; flex: none; }
.dirty { display: inline-flex; align-items: center; gap: 5px; font-size: var(--fs-xs); color: var(--warning); }
.dirty .dot { background: var(--warning); }

.edit-body { display: grid; grid-template-columns: minmax(0, 1fr) 296px; gap: 48px; padding-top: 26px; }
.form { min-width: 0; }
.side { position: sticky; top: 10px; align-self: start; display: flex; flex-direction: column; gap: 26px; }

.field-label { display: block; font-size: var(--fs-sm); color: var(--text-secondary); margin-bottom: 7px; }
.field-label b { color: var(--accent); font-weight: 600; font-size: var(--fs-xs); margin-left: 4px; }
.field-hint {
  display: inline-flex; align-items: center; gap: 4px;
  font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 6px; line-height: 1.6;
}

.field-q { display: block; }
.q-input {
  width: 100%; padding: 4px 0 8px; border: 0; border-bottom: 1px solid var(--border-strong);
  background: transparent; outline: none; resize: none;
  font-size: 24px; font-weight: 650; line-height: 1.45; letter-spacing: -.02em;
  transition: border-color var(--dur) var(--ease);
}
.q-input:focus { border-bottom-color: var(--accent); }
.q-input::placeholder { color: var(--text-tertiary); font-weight: 500; }

.editor-block { margin-top: 28px; }
.editor-head { display: flex; align-items: center; gap: 12px; margin-bottom: 10px; }
.editor-head .field-label { margin: 0; }
.langs-mini { display: flex; gap: 2px; }
.lang-mini {
  display: inline-flex; align-items: center; gap: 4px;
  height: 24px; padding: 0 8px; border: 1px solid transparent;
  border-radius: var(--radius-xs); background: transparent;
  color: var(--text-tertiary); font-size: var(--fs-xs); cursor: pointer;
}
.lang-mini:hover { color: var(--text); background: var(--surface-hover); }
.lang-mini.on { border-color: var(--border-strong); background: var(--surface); color: var(--text); font-weight: 600; }
.lang-dot { width: 4px; height: 4px; border-radius: 50%; background: var(--success); }

.toolbar {
  display: flex; align-items: center; gap: 4px; flex-wrap: wrap;
  padding: 6px; border: 1px solid var(--border-strong); border-bottom: 0;
  border-radius: var(--radius-sm) var(--radius-sm) 0 0; background: var(--surface-sub);
}
.mode-seg { margin-right: 4px; }
.mode-seg .seg-btn { display: inline-flex; align-items: center; gap: 4px; height: 24px; font-size: var(--fs-xs); }
.tool {
  width: 28px; height: 28px; display: inline-flex; align-items: center; justify-content: center;
  border: 0; border-radius: var(--radius-xs); background: transparent;
  color: var(--text-secondary); cursor: pointer;
}
.tool:hover { background: var(--surface-hover); color: var(--text); }
.tool-text {
  width: 26px; height: 28px; border: 0; border-radius: var(--radius-xs);
  background: transparent; color: var(--text-secondary); font-weight: 700; cursor: pointer;
}
.tool-text:hover { background: var(--surface-hover); color: var(--text); }
.inline-pop {
  display: flex; align-items: center; gap: 8px;
  padding: 8px 10px; border: 1px solid var(--border); border-top: 0;
  background: var(--surface-sub); font-size: var(--fs-xs); color: var(--text-secondary);
}
.inline-pop .input { height: 28px; min-height: 28px; font-size: var(--fs-sm); }

.editor-block :deep(.rt-wrap) { border-top-left-radius: 0; border-top-right-radius: 0; min-height: 380px; }
.md-input {
  width: 100%; min-height: 380px; padding: 16px 18px;
  border: 1px solid var(--border-strong); border-top-left-radius: 0; border-top-right-radius: 0;
  border-radius: 0 0 var(--radius-sm) var(--radius-sm);
  background: var(--surface); color: var(--text); outline: none; resize: vertical;
  font-family: var(--font-mono); font-size: 13px; line-height: 1.8;
}
.md-input:focus { border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-soft); }
.editor-foot { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-top: 8px; }
.count { font-size: var(--fs-xs); color: var(--text-tertiary); flex: none; }

.row-2 { display: flex; gap: 18px; align-items: flex-end; margin-top: 24px; flex-wrap: wrap; }
.row-2 .field { flex: 1; min-width: 240px; }
.check { display: flex; align-items: center; gap: 7px; font-size: var(--fs-sm); color: var(--text-secondary); padding-bottom: 8px; }
.check input { accent-color: var(--accent); }

/* 侧栏 */
.side-block { padding-bottom: 20px; border-bottom: 1px solid var(--border); }
.side-block:last-of-type { border-bottom: 0; }
.side-head {
  display: flex; align-items: center; gap: 6px;
  font-size: var(--fs-sm); color: var(--text-secondary); font-weight: 600;
  margin-bottom: 9px;
}
.side-note { font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 7px; }
.side-link {
  display: inline-flex; align-items: center; gap: 3px; margin-top: 7px;
  border: 0; background: transparent; color: var(--text-tertiary);
  font-size: var(--fs-xs); cursor: pointer; padding: 0;
}
.side-link:hover { color: var(--accent); }

.status-list { display: flex; flex-direction: column; gap: 5px; }
.status-opt {
  display: flex; align-items: center; justify-content: space-between;
  padding: 8px 10px; border: 1px solid var(--border); border-radius: var(--radius-sm);
  background: var(--surface); color: var(--text); cursor: pointer; text-align: left;
}
.status-opt:hover { border-color: var(--border-strong); }
.status-opt.on { border-color: var(--accent); background: var(--accent-soft); }
.status-opt.st-synced.on { border-color: var(--success); color: var(--success); background: var(--success-soft); }
.status-opt.st-review.on { border-color: var(--warning); color: var(--warning); background: var(--warning-soft); }
.status-name { display: flex; flex-direction: column; font-size: var(--fs-base); font-weight: 500; }
.status-hint { font-size: 10.5px; color: var(--text-tertiary); font-weight: 400; margin-top: 1px; }

.tag-picked { display: flex; flex-wrap: wrap; gap: 5px; margin-bottom: 8px; }
.tag-picked-item {
  display: inline-flex; align-items: center; gap: 4px;
  height: 22px; padding: 0 4px 0 7px; border-radius: var(--radius-xs);
  background: var(--accent-soft); color: var(--accent); font-size: var(--fs-xs);
}
.tag-picked-item button { border: 0; background: transparent; color: inherit; cursor: pointer; display: flex; padding: 0; }
.tag-suggest { display: flex; flex-wrap: wrap; gap: 5px; margin-top: 8px; }
.tag-sug {
  height: 22px; padding: 0 7px; border: 1px dashed var(--border-strong);
  border-radius: var(--radius-xs); background: transparent;
  color: var(--text-tertiary); font-size: 10.5px; cursor: pointer;
}
.tag-sug:hover { border-color: var(--accent); color: var(--accent); }

.lang-rows { display: flex; flex-direction: column; gap: 2px; }
.lang-row {
  display: flex; align-items: center; justify-content: space-between;
  height: 30px; padding: 0 8px; border: 0; border-radius: var(--radius-xs);
  background: transparent; color: var(--text); font-size: var(--fs-sm); cursor: pointer;
}
.lang-row:hover { background: var(--surface-hover); }
.lang-row.on { background: var(--accent-soft); color: var(--accent); }
.lang-state { font-size: 10.5px; color: var(--text-tertiary); }
.lang-state.done { color: var(--success); }

.field { display: block; }
.field + .field { margin-top: 10px; }
.field .input { height: var(--control-h-sm); min-height: 28px; font-size: var(--fs-sm); }

.side-actions { display: flex; flex-direction: column; gap: 8px; }
.side-actions .btn { width: 100%; }

@media (max-width: 1000px) {
  .edit { padding: 18px 16px 64px; }
  .edit-head { flex-wrap: wrap; gap: 10px; }
  .head-actions { width: 100%; }
  .edit-body { grid-template-columns: 1fr; gap: 28px; }
  .side { position: static; }
  .q-input { font-size: 20px; }
}
</style>

<style scoped>
.resource-picker{margin:auto;width:min(1100px,95vw);max-height:90vh;overflow:auto;border:0;border-radius:14px;padding:18px;color:inherit}
.resource-picker::backdrop{background:#0b192b80}
.picker-actions{display:flex;gap:10px;justify-content:flex-end;position:sticky;top:0;background:white;padding:6px;z-index:5}
</style>
