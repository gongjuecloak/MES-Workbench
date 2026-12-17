<script setup lang="ts">
import { computed, ref, watch, onMounted, onUnmounted, nextTick } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  ArrowLeft, Save, Eye, Code2, Columns2, Bold, Italic, Strikethrough, Highlighter,
  Link2, List, ListOrdered, ListChecks, Quote, Heading2, Minus, Table2, Image as ImageIcon,
  Eraser, Undo2, Redo2, HelpCircle, ChevronDown, Plus, Check, Clock3, Languages,
  X, Type, AlignLeft, Lightbulb, AlertTriangle, Info, Sparkles, Copy, Star,
} from 'lucide-vue-next'
import { useWorkbenchStore, type Item, nowStamp } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import StatusTag from '@/components/ui/StatusTag.vue'
import Modal from '@/components/ui/Modal.vue'
import RichTextEditor from '@/components/editor/RichTextEditor.vue'
import { toast } from '@/components/ui/toast'
import { renderMarkdown } from '@/services/markdown'
import { hasRawHtml } from '@/services/html2md'
import { api } from '@/services/api/client'
import {
  applyTool, continueListOnEnter, cleanHtmlToMd, TEMPLATES, FORMAT_HELP,
  type TextAreaApi,
} from '@/utils/editorTools'

const route = useRoute()
const router = useRouter()
const wb = useWorkbenchStore()
const auth = useAuthStore()

const id = computed(() => route.query.id as string | undefined)
const item = computed(() => wb.items.find(i => i.id === id.value) || null)
const lang = ref('')
// 默认可视化编辑：填写人不需要懂 Markdown；需要抠细节时可切到 Markdown/分屏
const mode = ref<'visual' | 'edit' | 'preview' | 'split'>('visual')
const richEl = ref<InstanceType<typeof RichTextEditor> | null>(null)
const saving = ref(false)
const savedTip = ref('')
const qEl = ref<HTMLInputElement | null>(null)
const aEl = ref<HTMLTextAreaElement | null>(null)
const fileInput = ref<HTMLInputElement | null>(null)
const qaTarget = ref<'q' | 'a'>('a')

const tableOpen = ref(false)
const tableRows = ref(3)
const tableCols = ref(3)
const helpOpen = ref(false)
const tplOpen = ref(false)
const linkOpen = ref(false)
const linkUrl = ref('https://')
const emojiOpen = ref(false)
const aiOpen = ref(false)
const aiMode = ref('polish')
const aiResult = ref('')
const aiBusy = ref(false)
const imageOpen = ref(false)

const emojis = ['😀','😅','😂','👍','👎','✅','❌','⚠️','ℹ️','🔧','📋','📌','🔍','💡','🚀','⏰','📦','🔔','🛠️','📷','💻','🔒','🔑','📊','📈','📉','🎯','⭐','🔥','💯','🙏','👀','🧰','🏭','⚙️','🖥️','🔌','📱','✏️','📝','🗂️','📅','🔄','⏸️','▶️','⏹️','❓','❗','💬','🔗','🏷️','📐','🧪','🔬']

function currentTr() {
  const it = item.value
  if (!it) return null
  if (!it.translations[lang.value]) it.translations[lang.value] = { q: '', a: '', qImages: [], status: 'draft' }
  return it.translations[lang.value]
}
const tr = computed(() => {
  const it = item.value
  if (!it) return null
  if (!it.translations[lang.value]) it.translations[lang.value] = { q: '', a: '', qImages: [], status: 'draft' }
  return it.translations[lang.value]
})

watch(() => item.value?.id, () => { if (!lang.value) lang.value = wb.master }, { immediate: true })
onMounted(() => {
  lang.value = (route.query.lang as string) || wb.master
  window.addEventListener('keydown', onGlobalKey)
})
onUnmounted(() => window.removeEventListener('keydown', onGlobalKey))

const previewHtml = computed(() => renderMarkdown(tr.value?.a || ''))
const wordCount = computed(() => (tr.value?.a || '').replace(/\s/g, '').length)
// 老文档里如果混入了原始 HTML，可视化编辑可能保不住，主动提示切到 Markdown 模式
const rawHtmlWarn = computed(() => mode.value === 'visual' && hasRawHtml(tr.value?.a || ''))

function touch() {
  if (item.value && auth.canEdit) wb.touch(item.value)
  savedTip.value = '未保存'
  scheduleAutoSave()
}

let saveTimer: ReturnType<typeof setTimeout> | null = null
function scheduleAutoSave() {
  if (!wb.data?.options?.autoSave) return
  if (saveTimer) clearTimeout(saveTimer)
  saveTimer = setTimeout(() => doSave(true), 1500)
}

async function doSave(silent = false) {
  if (!auth.canEdit || !item.value) return
  if (saveTimer) { clearTimeout(saveTimer); saveTimer = null }
  saving.value = true
  const r = await wb.save()
  saving.value = false
  if (r === 'ok') {
    savedTip.value = `已保存 ${nowStamp().slice(11)}`
    if (!silent) toast('已保存', 'success')
  } else if (r === 'conflict') {
    toast('检测到编辑冲突，请到工作台处理', 'warning')
  } else toast(wb.error || '保存失败', 'error')
}

function onGlobalKey(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') { e.preventDefault(); doSave() }
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'b' && document.activeElement === aEl.value) {
    e.preventDefault(); applyTool(aEl.value as TextAreaApi, 'bold')
  }
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'i' && document.activeElement === aEl.value) {
    e.preventDefault(); applyTool(aEl.value as TextAreaApi, 'italic')
  }
}

function tool(kind: string) {
  if (!auth.canEdit) return
  if (kind === 'table') { tableOpen.value = true; return }
  if (kind === 'link') { linkOpen.value = true; return }
  if (kind === 'emoji') { emojiOpen.value = !emojiOpen.value; return }
  if (kind === 'help') { helpOpen.value = true; return }
  if (kind === 'image') { qaTarget.value = 'a'; imageOpen.value = true; return }
  if (kind === 'template') { tplOpen.value = true; return }
  if (kind === 'ai') { aiOpen.value = true; return }
  // 可视化模式下工具栏直接操作富文本（TipTap 命令），不需要用户懂语法
  if (mode.value === 'visual') {
    richEl.value?.run(kind)
    touch()
    return
  }
  const ta = aEl.value
  if (ta) { applyTool(ta as TextAreaApi, kind); touch() }
}

function insertTable() {
  if (mode.value === 'visual') {
    richEl.value?.run('table', { rows: tableRows.value, cols: tableCols.value })
    touch()
  } else {
    const ta = aEl.value
    if (ta) { applyTool(ta as TextAreaApi, 'table', { rows: tableRows.value, cols: tableCols.value }); touch() }
  }
  tableOpen.value = false
}
function insertLink() {
  if (mode.value === 'visual') {
    richEl.value?.setLink(linkUrl.value)
    touch()
  } else {
    const ta = aEl.value
    if (ta) { applyTool(ta as TextAreaApi, 'link', { url: linkUrl.value }); touch() }
  }
  linkOpen.value = false
}
function insertEmoji(e: string) {
  if (mode.value === 'visual') {
    richEl.value?.insertText(e)
    touch()
    emojiOpen.value = false
    return
  }
  const ta = aEl.value
  if (ta) {
    const s = ta.selectionStart
    ta.value = ta.value.slice(0, s) + e + ta.value.slice(ta.selectionEnd)
    ta.focus(); ta.setSelectionRange(s + e.length, s + e.length)
    ta.dispatchEvent(new Event('input', { bubbles: true })); touch()
  }
  emojiOpen.value = false
}
function applyTemplate(key: string) {
  const t = TEMPLATES[key], it = item.value
  if (!t || !it) return
  const target = it.translations[lang.value]
  if (!target.q.trim()) target.q = t.q
  if (!target.a.trim()) target.a = t.a
  else target.a = target.a + '\n\n' + t.a
  if (mode.value === 'visual') richEl.value?.replaceMarkdown(target.a)
  touch(); tplOpen.value = false
  toast(`已套用「${t.label}」模板`)
}

function onKeydown(e: KeyboardEvent) {
  if (aEl.value && continueListOnEnter(aEl.value as TextAreaApi, e)) touch()
}
function onPaste(e: ClipboardEvent) {
  const html = e.clipboardData?.getData('text/html')
  if (!html || !aEl.value) return
  const md = cleanHtmlToMd(html)
  if (!md) return
  e.preventDefault()
  const ta = aEl.value
  const s = ta.selectionStart, en = ta.selectionEnd
  ta.value = ta.value.slice(0, s) + md + ta.value.slice(en)
  ta.focus(); ta.setSelectionRange(s + md.length, s + md.length)
  ta.dispatchEvent(new Event('input', { bubbles: true })); touch()
  toast('已将粘贴内容清洗为 Markdown')
}

async function onPickImage(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  const fd = new FormData()
  fd.append('file', file)
  fd.append('kind', qaTarget.value)
  try {
    const r = await api.post<{ src: string; url: string; alt: string }>('/api/images', fd)
    if (mode.value === 'visual') {
      // 富文本里用站点绝对路径，保存时 html2md 会写回 ./images/xxx
      richEl.value?.insertImage(r.url || r.src, r.alt)
    } else {
      const ta = aEl.value
      if (ta) {
        const s = ta.selectionStart
        const tag = `\n![${r.alt}](${r.src})\n`
        ta.value = ta.value.slice(0, s) + tag + ta.value.slice(ta.selectionEnd)
        ta.focus(); ta.setSelectionRange(s + tag.length, s + tag.length)
        ta.dispatchEvent(new Event('input', { bubbles: true }))
      }
    }
    touch(); toast('图片已上传并插入', 'success')
  } catch { toast('图片上传失败', 'error') }
  input.value = ''
}

async function callAi() {
  if (!item.value || !tr.value) return
  aiBusy.value = true; aiResult.value = ''
  try {
    const r = await api.post<{ suggestion?: string; text?: string }>('/api/ai/suggest', {
      text: [tr.value.q, tr.value.a].filter(Boolean).join('\n\n'),
      mode: aiMode.value, lang: lang.value,
    })
    aiResult.value = (r.suggestion || r.text || '').trim()
    if (!aiResult.value) toast('AI 未返回结果，可手动编辑', 'warning')
  } catch (e) {
    const msg = (e as Error).message || ''
    // 501 = 后端没配 AI，给出可执行的提示，而不是"调用失败，请检查配置"
    if (msg.includes('501')) toast('AI 未启用：设置环境变量 MOMFAQ_AI_URL 与 MOMFAQ_AI_KEY 后重启', 'warning')
    else toast('AI 调用失败：' + msg.replace(/^HTTP \d+: /, '').slice(0, 80), 'error')
  }
  aiBusy.value = false
}
function applyAiResult() {
  if (!tr.value || !aiResult.value) return
  tr.value.a = tr.value.a ? tr.value.a + '\n\n' + aiResult.value : aiResult.value
  touch(); aiOpen.value = false; toast('已追加 AI 结果到回答，请复核后再保存', 'success')
}

const TOOLS = [
  { k: 'bold', t: '加粗 (Ctrl+B)', icon: Bold }, { k: 'italic', t: '斜体 (Ctrl+I)', icon: Italic },
  { k: 'strike', t: '删除线', icon: Strikethrough }, { k: 'hl', t: '高亮', icon: Highlighter },
  { k: 'code', t: '行内代码', icon: Code2 }, { k: 'h', t: '小标题', icon: Heading2 },
  { k: 'ul', t: '无序列表', icon: List }, { k: 'ol', t: '有序列表', icon: ListOrdered },
  { k: 'check', t: '任务清单', icon: ListChecks }, { k: 'quote', t: '引用', icon: Quote },
  { k: 'hr', t: '分割线', icon: Minus }, { k: 'link', t: '链接', icon: Link2 },
  { k: 'table', t: '表格', icon: Table2 }, { k: 'image', t: '图片', icon: ImageIcon },
  { k: 'emoji', t: '表情', icon: Type }, { k: 'template', t: '内容模板', icon: Lightbulb },
  { k: 'ai', t: 'AI 助手', icon: Sparkles }, { k: 'clear', t: '清除格式', icon: Eraser },
  { k: 'help', t: '格式速查', icon: HelpCircle },
]
function goBack() { if (item.value) wb.visit(item.value.id); router.push('/faq') }
</script>

<template>
  <div class="editor-page">
    <!-- 顶部栏 -->
    <div class="ed-topbar">
      <div class="ed-top-left">
        <button class="icon-btn" title="返回知识列表" @click="goBack"><ArrowLeft :size="18" /></button>
        <div class="ed-title-wrap">
          <div class="ed-title">{{ tr?.q || '未命名问答' }}</div>
          <div class="ed-sub">
            <StatusTag :status="tr?.status" />
            <span class="sep">·</span><span>{{ item?.category }}</span>
            <span class="sep">·</span><span>ID {{ id?.slice(-10) }}</span>
          </div>
        </div>
      </div>
      <div class="ed-top-right">
        <span class="save-status" :class="{ dirty: savedTip === '未保存' }">
          <span class="save-dot"></span>{{ saving ? '保存中…' : (savedTip || '已同步') }}
        </span>
        <div class="mode-switch">
          <button :class="{ on: mode === 'visual' }" title="可视化编辑（推荐，像 Word 一样）" @click="mode = 'visual'"><AlignLeft :size="15" /></button>
          <button :class="{ on: mode === 'edit' }" title="Markdown 源码" @click="mode = 'edit'"><Code2 :size="15" /></button>
          <button :class="{ on: mode === 'split' }" title="源码 + 预览分屏" @click="mode = 'split'"><Columns2 :size="15" /></button>
          <button :class="{ on: mode === 'preview' }" title="预览" @click="mode = 'preview'"><Eye :size="15" /></button>
        </div>
        <button class="btn btn-primary" :disabled="!auth.canEdit || saving" @click="doSave()"><Save :size="15" /> 保存</button>
      </div>
    </div>

    <!-- 属性栏 -->
    <div v-if="item && tr" class="ed-props">
      <div class="lang-chips">
        <button v-for="l in wb.languages" :key="l.code" class="lang-chip"
          :class="{ on: lang === l.code, filled: (item?.translations[l.code]?.q || '').trim() }"
          @click="lang = l.code">
          <span class="ldot"></span>{{ l.name }}
        </button>
        <span v-if="lang !== wb.master" class="lang-hint"><Languages :size="13" /> 正在编辑{{ wb.langName(lang) }}版本</span>
      </div>
      <div class="ed-prop-actions">
        <select v-model="item!.category" class="select sm" :disabled="!auth.canEdit" @change="touch">
          <option v-for="c in wb.categories" :key="c" :value="c">{{ c }}</option>
        </select>
        <select v-model="tr!.status" class="select sm" :disabled="!auth.canEdit">
          <option value="draft">草稿</option><option value="review">待审核</option><option value="synced">已发布</option><option value="archived">已归档</option>
        </select>
        <button class="icon-btn" :title="wb.isFav(id || '') ? '取消收藏' : '收藏'" @click="id && wb.toggleFav(id)"><Star :size="16" :fill="wb.isFav(id || '') ? 'currentColor' : 'none'" /></button>
        <select v-model.number="item!.reviewDays" class="select sm" title="复核周期" :disabled="!auth.canEdit" @change="touch">
          <option :value="0">不复核</option><option :value="7">7 天</option><option :value="30">30 天</option><option :value="90">90 天</option><option :value="180">180 天</option>
        </select>
      </div>
    </div>

    <template v-if="item && tr">
      <!-- 工具栏 -->
      <div v-if="auth.canEdit && mode !== 'preview'" class="ed-toolbar">
        <template v-for="tl in TOOLS" :key="tl.k">
          <div class="tb-sep" v-if="['link','table','template','ai'].includes(tl.k)"></div>
          <button class="tool-btn" :title="tl.t" @click="tool(tl.k)"><component :is="tl.icon" :size="16" /></button>
        </template>
        <span class="spacer"></span>
        <span class="tb-hint">{{ mode === 'visual' ? '可视化编辑 · 选中文字直接格式化 · 保存自动转 Markdown' : 'Markdown 语法 · 划词可格式化 · Ctrl+S 保存' }}</span>
      </div>

      <!-- 编辑区 -->
      <div class="ed-work" :class="`mode-${mode}`">
        <div v-if="mode !== 'preview'" class="ed-edit-pane">
          <div class="ed-field">
            <div class="ed-field-label"><span class="qa-chip q-chip">问</span> 问题标题</div>
            <input ref="qEl" v-model="tr.q" class="ed-q-input" placeholder="输入问题标题…" :readonly="!auth.canEdit" @input="touch" />
          </div>
          <div class="ed-field ed-answer-field">
            <div class="ed-field-label">
              <span class="qa-chip a-chip">答</span> 回答内容
              <span class="field-tools">
                <button class="mini-btn" @click="qaTarget = 'a'; imageOpen = true"><ImageIcon :size="13" /> 插图</button>
                <button class="mini-btn" @click="tplOpen = true"><Lightbulb :size="13" /> 模板</button>
              </span>
            </div>
            <div v-if="rawHtmlWarn" class="rt-warn">
              <AlertTriangle :size="14" /> 这篇内容里有原始 HTML，可视化编辑可能无法完整保留。
              <button class="link-btn" @click="mode = 'edit'">切到 Markdown 模式</button>
            </div>
            <RichTextEditor
              v-if="mode === 'visual'"
              ref="richEl"
              v-model="tr.a"
              class="ed-rich"
              :readonly="!auth.canEdit"
              @change="touch" />
            <textarea v-else ref="aEl" v-model="tr.a" class="ed-a-input" placeholder="在这里编写回答…也可以用上方工具栏插入格式"
              :readonly="!auth.canEdit" @input="touch" @keydown="onKeydown" @paste="onPaste"></textarea>
            <div class="ed-stats"><span>{{ wordCount }} 字</span><span class="sep">·</span><span>{{ tr.a.split('\n').length }} 行</span><span class="spacer"></span><span v-if="!auth.canEdit" class="readonly-tip">只读</span></div>
          </div>
        </div>

        <div v-if="mode === 'split'" class="ed-split-line"></div>

        <div v-if="mode === 'split' || mode === 'preview'" class="ed-preview-pane">
          <div class="ed-preview-label"><Eye :size="14" /> 实时预览</div>
          <div class="md-body ed-preview" v-html="previewHtml"></div>
          <div v-if="!tr.a" class="preview-empty">在左侧输入内容，这里会实时显示效果</div>
        </div>
      </div>

      <!-- 底部状态 -->
      <div class="ed-footer">
        <span><Clock3 :size="13" /> 更新于 {{ item.updatedAt || '—' }}</span>
        <span class="sep">·</span><span>复核周期 {{ item.reviewDays ? item.reviewDays + ' 天' : '未启用' }}</span>
        <span class="spacer"></span>
        <span v-if="wb.overdueDays(item)" class="overdue"><AlertTriangle :size="13" /> 复核超期 {{ wb.overdueDays(item) }} 天</span>
      </div>
    </template>
    <div v-else class="empty"><div class="empty-title">未找到该问答</div><button class="btn" @click="goBack">返回知识列表</button></div>

    <!-- 表格对话框 -->
    <Modal :open="tableOpen" title="插入表格" desc="选择行列数，自动生成 Markdown 表格" @close="tableOpen = false">
      <div class="dlg-fields">
        <label class="field"><span>行数（含表头）</span><input v-model.number="tableRows" type="number" min="2" max="20" class="input" /></label>
        <label class="field"><span>列数</span><input v-model.number="tableCols" type="number" min="2" max="12" class="input" /></label>
      </div>
      <template #footer><span class="spacer"></span><button class="btn" @click="tableOpen = false">取消</button><button class="btn btn-primary" @click="insertTable">插入</button></template>
    </Modal>

    <!-- 链接对话框 -->
    <Modal :open="linkOpen" title="插入链接" desc="选中文字后插入链接，未选中则用网址作文字" @close="linkOpen = false">
      <label class="field"><span>链接网址</span><input v-model="linkUrl" class="input" placeholder="https://" /></label>
      <template #footer><span class="spacer"></span><button class="btn" @click="linkOpen = false">取消</button><button class="btn btn-primary" @click="insertLink">插入</button></template>
    </Modal>

    <!-- 模板对话框 -->
    <Modal :open="tplOpen" title="内容模板" desc="选择模板快速搭建内容结构，不强制填写" wide @close="tplOpen = false">
      <div class="tpl-grid">
        <button v-for="(t, key) in TEMPLATES" :key="key" class="tpl-card" @click="applyTemplate(key)">
          <div class="tpl-label"><Lightbulb :size="15" /> {{ t.label }}</div>
          <div class="tpl-desc">{{ t.desc }}</div>
        </button>
      </div>
      <template #footer><span class="spacer"></span><button class="btn" @click="tplOpen = false">关闭</button></template>
    </Modal>

    <!-- 格式速查 -->
    <Modal :open="helpOpen" title="Markdown 格式速查" desc="不懂 Markdown？用工具栏按钮即可，这里是语法参考" wide @close="helpOpen = false">
      <div class="help-grid">
        <div v-for="[name, syntax] in FORMAT_HELP" :key="name" class="help-row"><span class="help-name">{{ name }}</span><code class="help-code">{{ syntax }}</code></div>
      </div>
      <template #footer><span class="spacer"></span><button class="btn btn-primary" @click="helpOpen = false">知道了</button></template>
    </Modal>

    <!-- AI 助手 -->
    <Modal :open="aiOpen" title="AI 助手" desc="AI 结果仅作参考，需复核后手动应用，不会覆盖原文" wide @close="aiOpen = false">
      <select v-model="aiMode" class="select">
        <option value="polish">润色回答</option><option value="title">优化标题</option>
        <option value="steps">生成操作步骤</option><option value="tags">推荐标签</option><option value="summary">内容摘要</option>
      </select>
      <div class="ai-actions"><button class="btn btn-primary" :disabled="aiBusy" @click="callAi"><Sparkles :size="15" /> {{ aiBusy ? '生成中…' : '生成建议' }}</button></div>
      <div v-if="aiResult" class="ai-result md-body">{{ aiResult }}</div>
      <template #footer><span class="spacer"></span><button class="btn" @click="aiOpen = false">关闭</button><button v-if="aiResult" class="btn btn-primary" @click="applyAiResult"><Check :size="15" /> 应用到回答</button></template>
    </Modal>

    <!-- 图片库/上传提示 -->
    <Modal :open="imageOpen" title="插入图片" desc="上传图片会自动压缩并 dedup，插入后引用 Markdown 路径" @close="imageOpen = false">
      <div class="img-choices">
        <button class="img-choice" @click="fileInput?.click(); imageOpen = false"><ImageIcon :size="22" /><span>上传本地图片</span><small>点击选择文件</small></button>
        <RouterLink class="img-choice" to="/resources/images" @click="imageOpen = false"><Copy :size="22" /><span>从图片库选择</span><small>查看已有资源</small></RouterLink>
      </div>
      <input ref="fileInput" type="file" accept="image/*" hidden @change="onPickImage" />
      <template #footer><span class="spacer"></span><button class="btn" @click="imageOpen = false">关闭</button></template>
    </Modal>

    <!-- 表情 -->
    <div v-if="emojiOpen" class="emoji-pop">
      <div class="emoji-head"><span>插入表情</span><button class="icon-btn sm" @click="emojiOpen = false"><X :size="13" /></button></div>
      <div class="emoji-grid"><button v-for="e in emojis" :key="e" @click="insertEmoji(e)">{{ e }}</button></div>
    </div>
  </div>
</template>

<style scoped>
.editor-page { display: flex; flex-direction: column; height: 100%; overflow: hidden; background: var(--surface); }
.ed-topbar { height: 58px; flex: none; display: flex; align-items: center; justify-content: space-between; gap: 16px; padding: 0 16px; border-bottom: 1px solid var(--border); }
.ed-top-left, .ed-top-right { display: flex; align-items: center; gap: 10px; min-width: 0; }
.ed-title-wrap { min-width: 0; }
.ed-title { font-size: var(--fs-md); font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.ed-sub { display: flex; align-items: center; gap: 6px; font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 2px; }
.sep { color: var(--border-strong); }
.save-status { display: inline-flex; align-items: center; gap: 6px; font-size: var(--fs-sm); color: var(--text-tertiary); white-space: nowrap; }
.save-dot { width: 7px; height: 7px; border-radius: 50%; background: var(--success); }
.save-status.dirty .save-dot { background: var(--warning); }
.mode-switch { display: flex; padding: 2px; background: var(--surface-sub); border: 1px solid var(--border); border-radius: var(--radius-sm); }
.mode-switch button { width: 30px; height: 27px; display: flex; align-items: center; justify-content: center; border: none; border-radius: 4px; background: transparent; color: var(--text-secondary); cursor: pointer; }
.mode-switch button.on { background: var(--surface); color: var(--accent); box-shadow: var(--shadow-sm); }
.ed-props { height: 46px; flex: none; display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 0 16px; border-bottom: 1px solid var(--border); background: var(--surface-sub); overflow-x: auto; }
.lang-chips, .ed-prop-actions { display: flex; align-items: center; gap: 6px; flex: none; }
.lang-chip { display: inline-flex; align-items: center; gap: 5px; height: 28px; padding: 0 10px; border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--surface); color: var(--text-secondary); font-size: var(--fs-sm); cursor: pointer; }
.lang-chip.on { border-color: var(--accent-border); background: var(--accent-soft); color: var(--accent); font-weight: 600; }
.ldot { width: 6px; height: 6px; border-radius: 50%; background: var(--border-strong); }
.lang-chip.filled .ldot { background: var(--success); }
.lang-hint { display: inline-flex; align-items: center; gap: 4px; color: var(--warning); font-size: var(--fs-xs); margin-left: 4px; }
.select.sm { width: auto; min-width: 94px; height: 30px; font-size: var(--fs-sm); }
.ed-toolbar { flex: none; display: flex; align-items: center; gap: 2px; padding: 6px 12px; border-bottom: 1px solid var(--border); overflow-x: auto; }
.tool-btn { width: 30px; height: 30px; flex: none; display: flex; align-items: center; justify-content: center; border: none; border-radius: var(--radius-sm); background: transparent; color: var(--text-secondary); cursor: pointer; }
.tool-btn:hover { background: var(--surface-hover); color: var(--accent); }
.tb-sep { width: 1px; height: 18px; background: var(--border); margin: 0 4px; flex: none; }
.tb-hint { font-size: var(--fs-xs); color: var(--text-tertiary); white-space: nowrap; }
.ed-work { flex: 1; display: flex; overflow: hidden; min-height: 0; }
.ed-edit-pane { flex: 1; display: flex; flex-direction: column; overflow-y: auto; min-width: 0; padding: 20px 28px; }
.mode-split .ed-edit-pane, .mode-split .ed-preview-pane { width: 50%; flex: none; }
.ed-split-line { width: 1px; background: var(--border); flex: none; }
.ed-preview-pane { width: 50%; flex: 1; overflow-y: auto; background: var(--surface-sub); padding: 20px 28px; position: relative; }
.mode-preview .ed-preview-pane { width: 100%; }
.ed-field { margin-bottom: 20px; }
.ed-field-label { display: flex; align-items: center; gap: 8px; font-size: var(--fs-sm); font-weight: 600; color: var(--text-secondary); margin-bottom: 9px; }
.qa-chip { display: inline-flex; align-items: center; justify-content: center; width: 22px; height: 22px; border-radius: 5px; font-size: 12px; font-weight: 700; }
.q-chip { background: var(--accent-soft); color: var(--accent); }
.a-chip { background: var(--success-soft); color: var(--success); }
.field-tools { margin-left: auto; display: flex; gap: 6px; }
.mini-btn { display: inline-flex; align-items: center; gap: 4px; height: 26px; padding: 0 8px; border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--surface); color: var(--text-secondary); font-size: var(--fs-xs); cursor: pointer; }
.mini-btn:hover { border-color: var(--accent-border); color: var(--accent); }
.ed-q-input { width: 100%; border: 1px solid var(--border); border-radius: var(--radius); padding: 12px 14px; font-size: var(--fs-lg); font-weight: 600; outline: none; background: var(--surface); }
.ed-q-input:focus { border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-soft); }
.ed-answer-field { flex: 1; display: flex; flex-direction: column; min-height: 0; }
.ed-a-input { width: 100%; flex: 1; min-height: 260px; border: 1px solid var(--border); border-radius: var(--radius); padding: 14px 16px; outline: none; resize: none; font-family: var(--font-mono); font-size: var(--fs-base); line-height: 1.75; background: var(--surface); }
.ed-a-input:focus { border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-soft); }

/* 可视化编辑区：外观与输入框一致，内容用 md-body 的排版 */
.ed-rich { width: 100%; flex: 1; min-height: 260px; display: flex; }
.rt-warn {
  display: flex; align-items: center; gap: 6px; flex-wrap: wrap;
  margin-bottom: 8px; padding: 7px 10px; border-radius: var(--radius-sm);
  background: var(--warning-soft); color: var(--warning); font-size: var(--fs-xs);
}
.link-btn { background: none; border: 0; padding: 0; color: var(--accent); font-size: var(--fs-xs); font-weight: 600; cursor: pointer; text-decoration: underline; }
.ed-stats { display: flex; align-items: center; gap: 6px; font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 6px; }
.readonly-tip { color: var(--warning); }
.ed-preview-label { display: flex; align-items: center; gap: 6px; font-size: var(--fs-sm); font-weight: 600; color: var(--text-secondary); margin-bottom: 14px; }
.ed-preview { background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius); padding: 18px 20px; min-height: 300px; }
.preview-empty { position: absolute; top: 50%; left: 0; right: 0; text-align: center; color: var(--text-tertiary); pointer-events: none; }
.ed-footer { height: 36px; flex: none; display: flex; align-items: center; gap: 8px; padding: 0 18px; border-top: 1px solid var(--border); font-size: var(--fs-xs); color: var(--text-tertiary); background: var(--surface-sub); }
.overdue { color: var(--warning); display: inline-flex; align-items: center; gap: 4px; }
.dlg-fields { display: flex; flex-direction: column; gap: 14px; }
.field { display: flex; flex-direction: column; gap: 6px; }
.field > span { font-size: var(--fs-sm); color: var(--text-secondary); }
.tpl-grid { display: grid; grid-template-columns: repeat(2, 1fr); gap: 10px; }
.tpl-card { padding: 14px; border: 1px solid var(--border); border-radius: var(--radius); background: var(--surface); text-align: left; cursor: pointer; }
.tpl-card:hover { border-color: var(--accent-border); background: var(--accent-soft); }
.tpl-label { display: flex; align-items: center; gap: 7px; font-weight: 600; color: var(--accent); }
.tpl-desc { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 5px; }
.help-grid { display: grid; grid-template-columns: repeat(2, 1fr); gap: 8px; }
.help-row { display: flex; align-items: center; justify-content: space-between; padding: 8px 10px; border: 1px solid var(--border); border-radius: var(--radius-sm); }
.help-name { font-size: var(--fs-base); }
.help-code { font-family: var(--font-mono); font-size: var(--fs-sm); color: var(--accent); }
.ai-actions { margin: 12px 0; }
.ai-result { padding: 14px; background: var(--surface-sub); border: 1px solid var(--border); border-radius: var(--radius); max-height: 240px; overflow-y: auto; }
.img-choices { display: grid; grid-template-columns: 1fr 1fr; gap: 10px; }
.img-choice { display: flex; flex-direction: column; align-items: center; gap: 6px; padding: 24px; border: 1px dashed var(--border-strong); border-radius: var(--radius); cursor: pointer; color: var(--text-secondary); }
.img-choice:hover { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
.img-choice span { font-weight: 600; }
.img-choice small { color: var(--text-tertiary); }
.emoji-pop { position: fixed; right: 24px; bottom: 60px; z-index: 120; width: 320px; background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius); box-shadow: var(--shadow-pop); padding: 10px; }
.emoji-head { display: flex; align-items: center; justify-content: space-between; padding: 0 4px 8px; font-size: var(--fs-sm); font-weight: 600; }
.icon-btn.sm { width: 22px; height: 22px; }
.emoji-grid { display: grid; grid-template-columns: repeat(8, 1fr); gap: 2px; max-height: 220px; overflow-y: auto; }
.emoji-grid button { height: 34px; border: none; border-radius: 4px; background: transparent; font-size: 18px; cursor: pointer; }
.emoji-grid button:hover { background: var(--surface-hover); }
@media (max-width: 900px) {
  .ed-work.mode-split { flex-direction: column; }
  .mode-split .ed-edit-pane, .mode-split .ed-preview-pane { width: 100%; height: 50%; }
  .ed-split-line { width: 100%; height: 1px; }
  .ed-edit-pane, .ed-preview-pane { padding: 14px 16px; }
  .ed-topbar { padding: 0 10px; }
  .tb-hint, .lang-hint { display: none; }
}
</style>
