<script setup lang="ts">
// 可视化编辑器：给不懂 Markdown 的填写人用。
// 内部是富文本（ProseMirror/TipTap），对外仍然是 Markdown 字符串，
// 保存时由 html2md 序列化回 Markdown，事实源保持不变。
import { ref, watch, onMounted, onBeforeUnmount } from 'vue'
import { Editor, EditorContent } from '@tiptap/vue-3'
import StarterKit from '@tiptap/starter-kit'
import Image from '@tiptap/extension-image'
import { Table, TableRow, TableCell, TableHeader } from '@tiptap/extension-table'
import { TaskList } from '@tiptap/extension-task-list'
import { TaskItem } from '@tiptap/extension-task-item'
import Highlight from '@tiptap/extension-highlight'
import { Placeholder } from '@tiptap/extension-placeholder'
import { renderMarkdown } from '@/services/markdown'
import { htmlToMarkdown } from '@/services/html2md'

const props = withDefaults(defineProps<{
  modelValue: string
  readonly?: boolean
  placeholder?: string
}>(), { placeholder: '在这里写回答，像用 Word 一样：选中文字加粗、插入图片、做列表…' })

const emit = defineEmits<{
  (e: 'update:modelValue', v: string): void
  (e: 'change'): void
}>()

const settings=ref<HTMLDialogElement>()
const size=ref(50)
const unit=ref('%')
const previewSrc=ref('')
function editPhoto(event:MouseEvent){
  const img=event.target
  if(!(img instanceof HTMLImageElement)||!editor.value?.isEditable)return
  const width=img.getAttribute('width')||''
  previewSrc.value=img.src
  unit.value=width.endsWith('%')?'%':width?'px':'auto'
  size.value=parseInt(width)||50
  settings.value?.showModal()
}
function applyPhoto(){
  settings.value?.close()
  resizePhoto(unit.value==='auto'?'auto':String(size.value)+(unit.value==='%'?'%':''))
}
const selectedWidth = ref('')
const editor = ref<Editor>()
function syncPhoto(e: Pick<Editor, 'isActive' | 'getAttributes'>) {
  selectedWidth.value = e.isActive('image') ? String(e.getAttributes('image').width || 'auto') : ''
}
function resizePhoto(width: string) {
  const e = editor.value
  if (!e?.isActive('image')) return
  e.chain().focus().updateAttributes('image', {width: width === 'auto' ? null : width, height: null}).run()
  selectedWidth.value = width
}
// 记录自己刚刚产出的 Markdown，避免外部 v-model 回写导致光标跳动/内容被重设
let lastEmitted = ''

onMounted(() => {
  editor.value = new Editor({
    content: renderMarkdown(props.modelValue || ''),
    editable: !props.readonly,
    extensions: [
      StarterKit.configure({ heading: { levels: [1, 2, 3, 4] } }),
      Highlight,
      Image.extend({ addAttributes() { return { ...this.parent?.(), width: {default: null, renderHTML: attrs => {
        const w=String(attrs.width||'')
        return /^(?:[1-9]\d?|100)%$/.test(w)?{width:w,style:'width:calc('+w+' - 8px) !important'}:w?{width:w}:{}
      }} } } }).configure({ inline: false, allowBase64: false }),
      Table.configure({ resizable: true }),
      TableRow, TableHeader, TableCell,
      TaskList,
      TaskItem.configure({ nested: true }),
      Placeholder.configure({ placeholder: props.placeholder }),
    ],
    editorProps: {
      attributes: { class: 'md-body rt-content' },
    },
    onSelectionUpdate: ({ editor }) => syncPhoto(editor),
    onUpdate: ({ editor }) => {
      syncPhoto(editor)
      const md = htmlToMarkdown(editor.getHTML())
      lastEmitted = md
      emit('update:modelValue', md)
      emit('change')
    },
  })
})

watch(() => props.modelValue, (v) => {
  if (!editor.value) return
  if (v === lastEmitted) return
  editor.value.commands.setContent(renderMarkdown(v || ''), { emitUpdate: false })
  lastEmitted = v
})

watch(() => props.readonly, (ro) => {
  editor.value?.setEditable(!ro)
})

watch(() => props.placeholder, (p) => {
  // 占位文案变化时重建占位（Placeholder 只在初始化读一次，这里刷新一次内容即可）
  if (editor.value && !editor.value.getText().trim()) {
    editor.value.commands.setContent(editor.value.getHTML(), { emitUpdate: false })
  }
  void p
})

onBeforeUnmount(() => { editor.value?.destroy() })

// ---- 暴露给父级工具栏的指令 ----
function run(kind: string, opts: Record<string, unknown> = {}) {
  const e = editor.value
  if (!e || props.readonly) return
  const c = e.chain().focus()
  switch (kind) {
    case 'bold': return c.toggleBold().run()
    case 'italic': return c.toggleItalic().run()
    case 'strike': return c.toggleStrike().run()
    case 'hl': return c.toggleHighlight().run()
    case 'code': return c.toggleCode().run()
    case 'h': return c.toggleHeading({ level: 3 }).run()
    case 'ul': return c.toggleBulletList().run()
    case 'ol': return c.toggleOrderedList().run()
    case 'check': return c.toggleTaskList().run()
    case 'quote': return c.toggleBlockquote().run()
    case 'hr': return c.setHorizontalRule().run()
    case 'clear': return c.unsetAllMarks().clearNodes().run()
    case 'table': return c.insertTable({ rows: Number(opts.rows) || 3, cols: Number(opts.cols) || 3, withHeaderRow: true }).run()
    case 'undo': return c.undo().run()
    case 'redo': return c.redo().run()
    default: return
  }
}

function insertImage(src: string, alt = '') {
  editor.value?.chain().focus().setImage({ src, alt }).run()
}

function insertText(text: string) {
  editor.value?.chain().focus().insertContent(text).run()
}

/** 追加一段 Markdown（模板用）：转成 HTML 后插到末尾 */
function appendMarkdown(md: string) {
  editor.value?.chain().focus('end').insertContent(renderMarkdown(md)).run()
}

function replaceMarkdown(md: string) {
  editor.value?.commands.setContent(renderMarkdown(md || ''), { emitUpdate: false })
  lastEmitted = md || ''
}

function setLink(href: string, text?: string) {
  const e = editor.value
  if (!e) return
  if (e.state.selection.empty) {
    e.chain().focus().insertContent(`<a href="${href}">${text || href}</a>`).run()
  } else {
    e.chain().focus().extendMarkRange('link').setLink({ href }).run()
  }
}

function focus() { editor.value?.commands.focus() }
function isActive(name: string, attrs?: Record<string, unknown>) {
  return editor.value?.isActive(name, attrs) ?? false
}

defineExpose({ run, insertImage, insertText, appendMarkdown, replaceMarkdown, setLink, focus, isActive, editor })
</script>

<template>
  <div class="rt-wrap" :class="{ readonly: props.readonly }">
    <dialog ref="settings" class="picture-config" aria-label="图片设置">
      <form @submit.prevent="applyPhoto">
        <strong>图片设置</strong>
        <div class="sample"><img v-if="previewSrc" :src="previewSrc" alt="预览"></div>
        <label>显示宽度
          <select v-model="unit" @change="size=unit==='px'?320:50"><option value="auto">原始尺寸</option><option value="%">百分比</option><option value="px">像素</option></select>
          <input v-if="unit!=='auto'" type="number" aria-label="自定义宽度" v-model.number="size" min="1" :max="unit==='%'?100:9999" required>
        </label>
        <div v-if="unit==='%'"><button type="button" v-for="w in [25,33,50,75,100]" :key="w" :aria-pressed="size===w" @click="size=w">{{w}}%</button></div>
        <small>高度等比缩放。相邻图片设为 50% 可并排两张，25% 可并排四张。</small>
        <footer><button type="button" @click="settings?.close()">取消</button><button type="submit" class="btn-primary">应用</button></footer>
      </form>
    </dialog>
    <EditorContent @click="editPhoto" :editor="editor" class="rt-surface" />
  </div>
</template>
<style scoped>
.picture-config{margin:auto;width:min(400px,94vw);padding:22px;border:0;border-radius:14px;color:#193044}
.picture-config::backdrop{background:#13223766}
.picture-config form{display:grid;gap:16px}
.picture-config .sample{display:grid;place-items:center;background:#f2f5fa;height:145px}
.picture-config img{max-width:100%;max-height:140px}
.picture-config :is(button,input,select){padding:7px;border:1px solid #ccd8e5;border-radius:6px;margin:2px}
.picture-config button{cursor:pointer}
.picture-config button:is([aria-pressed=true],[type=submit]){background:#08746b;color:white}
.picture-config footer{text-align:right}
.rt-surface{min-width:0;width:100%}
.rt-surface :deep(img){height:auto;max-width:100%;cursor:pointer}
</style>

<style>
.rt-surface .ProseMirror img[width]{
 display:inline-block!important;vertical-align:top!important;box-sizing:border-box!important;
 height:auto!important;margin:4px 0!important;max-width:100%!important;
 border:3px solid transparent;
}
</style>

<style>
.rt-surface .ProseMirror:has(>img[width]){display:block!important}
.rt-surface .ProseMirror img[width]+p:has(>br:only-child):has(+img[width]){display:none}
.rt-surface .ProseMirror img[width]+br:has(+img[width]){display:none}
</style>
