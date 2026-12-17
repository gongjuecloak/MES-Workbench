<script setup lang="ts">
// 批量导入：把历史 Excel/CSV、Word、Markdown 里的内容导进工作台。
// 全部在浏览器解析后调后端的结构化导入接口，导入前会提示先备份。
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  Upload, Table2, FileText, FileCode2, ArrowRight, Check, AlertTriangle,
  ListOrdered, RefreshCw, Database, Info,
} from 'lucide-vue-next'
import { api } from '@/services/api/client'
import { useWorkbenchStore } from '@/stores/workbench'
import { toast } from '@/components/ui/toast'

interface ImportRow { q: string; a: string; category: string; tags: string; status: string }

const router = useRouter()
const wb = useWorkbenchStore()

const tab = ref<'table' | 'word' | 'md'>('table')
const lang = ref(wb.master)
const mode = ref<'append' | 'replace'>('append')
const status = ref<'draft' | 'review' | 'synced'>('draft')
const busy = ref(false)
const result = ref('')

// ---------- 表格 ----------
const rawTable = ref('')
const headerRow = ref(true)
const delim = ref<'auto' | ',' | '\t' | ';'>('auto')
const map = ref({ q: 0, a: 1, category: 2, tags: 3 })
const tableFile = ref<HTMLInputElement | null>(null)

function detectDelim(text: string): string {
  const first = text.split('\n').find(l => l.trim()) || ''
  const counts: Record<string, number> = { ',': 0, '\t': 0, ';': 0 }
  for (const ch of first) if (ch in counts) counts[ch]++
  const best = Object.entries(counts).sort((x, y) => y[1] - x[1])[0]
  return best && best[1] > 0 ? best[0] : ','
}

// 支持引号包裹、转义引号、逗号/制表符/分号
function parseDelimited(text: string, d: string): string[][] {
  const out: string[][] = []
  let row: string[] = [], cell = '', quoted = false
  for (let i = 0; i < text.length; i++) {
    const c = text[i]
    if (quoted) {
      if (c === '"') {
        if (text[i + 1] === '"') { cell += '"'; i++ } else quoted = false
      } else cell += c
    } else if (c === '"') quoted = true
    else if (c === d) { row.push(cell); cell = '' }
    else if (c === '\n') { row.push(cell); out.push(row); row = []; cell = '' }
    else if (c !== '\r') cell += c
  }
  if (cell || row.length) { row.push(cell); out.push(row) }
  return out.filter(r => r.some(v => v.trim()))
}

const tableGrid = computed(() => {
  if (!rawTable.value.trim()) return [] as string[][]
  return parseDelimited(rawTable.value, delim.value === 'auto' ? detectDelim(rawTable.value) : delim.value)
})

const columns = computed(() => {
  const g = tableGrid.value
  if (!g.length) return [] as { i: number; label: string }[]
  const head = headerRow.value ? g[0] : g[0]
  return head.map((name, i) => ({ i, label: (headerRow.value ? name.trim() : `第 ${i + 1} 列`) || `第 ${i + 1} 列` }))
})

const dataGrid = computed(() => headerRow.value ? tableGrid.value.slice(1) : tableGrid.value)

const rows = computed<ImportRow[]>(() => dataGrid.value.map(r => ({
  q: (r[map.value.q] || '').trim(),
  a: (r[map.value.a] || '').trim(),
  category: (r[map.value.category] || '').trim(),
  tags: (r[map.value.tags] || '').trim(),
  status: status.value,
})).filter(r => r.q))

const validCount = computed(() => rows.value.filter(r => r.q).length)

function onTableFile(e: Event) {
  const f = (e.target as HTMLInputElement).files?.[0]
  if (!f) return
  const reader = new FileReader()
  reader.onload = () => {
    rawTable.value = String(reader.result || '').replace(/^\uFEFF/, '')
    autoMap()
  }
  reader.readAsText(f, 'utf-8')
}

// 有表头时按名字猜列，没表头就按 问题/回答/分类/标签 顺序
function autoMap() {
  const head = tableGrid.value[0] || []
  const pick = (names: string[]) => head.findIndex(h => names.some(n => h.toLowerCase().includes(n)))
  if (headerRow.value) {
    const q = pick(['问题', '标题', 'q', 'question'])
    const a = pick(['回答', '答案', '内容', 'a', 'answer'])
    const c = pick(['分类', '类别', 'category'])
    const t = pick(['标签', 'tag'])
    map.value = {
      q: q >= 0 ? q : 0, a: a >= 0 ? a : 1,
      category: c >= 0 ? c : 2, tags: t >= 0 ? t : 3,
    }
  } else {
    map.value = { q: 0, a: 1, category: 2, tags: 3 }
  }
}

async function doImportRows() {
  if (!validCount.value) { toast('没有解析到有效行（至少要有问题列）', 'warning'); return }
  if (mode.value === 'replace' && !confirm('替换模式会清空当前全部知识，只保留本次导入内容。确认继续？')) return
  busy.value = true
  try {
    const r = await api.post<{ added: number }>('/api/import/rows', {
      lang: lang.value, mode: mode.value, rows: rows.value,
    })
    result.value = `已导入 ${r.added} 条到「${wb.langName(lang.value)}」`
    toast(result.value, 'success')
    await wb.load()
  } catch (e) {
    toast('导入失败：' + (e as Error).message, 'error')
  }
  busy.value = false
}

// ---------- Word ----------
const docxText = ref('')
const wordFile = ref<HTMLInputElement | null>(null)

async function onDocx(e: Event) {
  const f = (e.target as HTMLInputElement).files?.[0]
  if (!f) return
  busy.value = true
  try {
    const fd = new FormData()
    fd.append('file', f)
    const r = await api.post<{ text: string }>('/api/import/docx', fd)
    docxText.value = r.text
    toast(`已从 Word 抽取 ${r.text.length} 个字符，确认分段后导入`, 'success')
  } catch (err) {
    toast('读取 Word 失败：' + (err as Error).message, 'error')
  }
  busy.value = false
}

// 按空行分段：首行当问题、其余当回答；切到表格页复用同一套预览/导入
function splitDocxToRows() {
  const blocks = docxText.value.split(/\n{2,}/).map(b => b.trim()).filter(Boolean)
  if (!blocks.length) { toast('没有可分段的内容', 'warning'); return }
  const lines = blocks.map(b => {
    const [first, ...rest] = b.split('\n')
    const q = first.replace(/^\d+[.、)]\s*/, '').trim()
    return [q, rest.join('\n').trim(), '', '']
  })
  const esc = (s: string) => `"${s.replace(/"/g, '""')}"`
  rawTable.value = lines.map(l => l.map(esc).join(',')).join('\n')
  headerRow.value = false
  delim.value = ','
  map.value = { q: 0, a: 1, category: 2, tags: 3 }
  tab.value = 'table'
  toast(`已拆成 ${lines.length} 条，检查无误后点导入`, 'success')
}

// ---------- Markdown ----------
async function importBundle(e: Event) {
 const el=e.target as HTMLInputElement
 const f=el.files?.[0]
 if(!f)return
 el.value=''
 busy.value=true
 result.value=''
 try{
 const data=new FormData()
 data.append('file',f)
 const r=await api.post<{added:number;skipped:number;assets:number}>('/api/import/bundle',data)
 await wb.load()
 result.value=`新增 ${r.added} 条，跳过重复 ${r.skipped} 条，新增附件 ${r.assets} 个`
 toast(result.value,'success')
 }catch(err){toast('导入失败：'+(err as Error).message,'error')}
 finally{busy.value=false}
}
const mdRaw = ref('')
const mdFile = ref<HTMLInputElement | null>(null)
const mdMode = ref<'merge' | 'replace'>('merge')

function onMdFile(e: Event) {
  const f = (e.target as HTMLInputElement).files?.[0]
  if (!f) return
  const reader = new FileReader()
  reader.onload = () => { mdRaw.value = String(reader.result || '') }
  reader.readAsText(f, 'utf-8')
}

async function doImportMd() {
  if (!mdRaw.value.trim()) { toast('请先粘贴或选择 .md 文件', 'warning'); return }
  if (mdMode.value === 'replace' && !confirm('替换模式会清空当前全部知识，只保留本次导入内容。确认继续？')) return
  busy.value = true
  try {
    result.value=''
    const counts=await api.post<{added:number;updated:number}>('/api/md/import', { raw: mdRaw.value, lang: lang.value, mode: mdMode.value })
    result.value = `新增 ${counts.added} 条，更新 ${counts.updated} 条（${mdMode.value === 'replace' ? '替换' : '合并'}）`
    toast(result.value, 'success')
    await wb.load()
  } catch (e) {
    toast('导入失败：' + (e as Error).message, 'error')
  }
  busy.value = false
}

function goList() { router.push('/faq') }
</script>

<template>
  <div class="import-page">
    <header class="page-head">
      <div>
        <h1 class="page-title"><Upload :size="20" /> 批量导入</h1>
        <p class="page-sub">把历史 Excel / Word / Markdown 里的问答一次性搬进来，导入后逐条校对即可。</p>
      </div>
      <div class="head-actions">
        <label class="mini-field"><span>目标语种</span>
          <select v-model="lang" class="select sm">
            <option v-for="l in wb.languages" :key="l.code" :value="l.code">{{ l.name }}</option>
          </select>
        </label>
        <label class="mini-field"><span>导入方式</span>
          <select v-model="mode" class="select sm">
            <option value="append">追加到现有内容</option>
            <option value="replace">替换全部内容</option>
          </select>
        </label>
      </div>
    </header>

    <div class="warn-bar">
      <AlertTriangle :size="14" /> 导入会写入事实源文件（Markdown）。建议先在「系统配置 → 导出内容」备份一份，尤其是选择「替换全部内容」时。
    </div>

    <!-- 标签页 -->
    <div class="tabs">
      <button :class="{ on: tab === 'table' }" @click="tab = 'table'"><Table2 :size="15" /> 表格（Excel / CSV）</button>
      <button :class="{ on: tab === 'word' }" @click="tab = 'word'"><FileText :size="15" /> Word 文档</button>
      <button :class="{ on: tab === 'md' }" @click="tab = 'md'"><FileCode2 :size="15" /> Markdown</button>
    </div>

    <!-- 表格 -->
    <section v-if="tab === 'table'" class="card">
      <div class="card-body">
        <div class="input-head">
          <button class="btn btn-sm" @click="tableFile?.click()"><Upload :size="14" /> 选择 CSV / TSV 文件</button>
          <input ref="tableFile" type="file" accept=".csv,.tsv,.txt" hidden @change="onTableFile" />
          <span class="hint">Excel 请先「另存为 CSV（UTF-8）」；也可直接从 Excel 复制整块粘贴到下面。</span>
        </div>

        <textarea v-model="rawTable" class="textarea mono" rows="7"
          placeholder="问题,回答,分类,标签&#10;扫码提示未匹配生产任务怎么办,排查三步：先查料号…,故障与异常类,扫码;工单"
          @input="autoMap"></textarea>

        <div class="opt-row">
          <label class="chk"><input type="checkbox" v-model="headerRow" @change="autoMap" /> 第一行是表头</label>
          <label class="mini-field"><span>分隔符</span>
            <select v-model="delim" class="select sm">
              <option value="auto">自动识别</option>
              <option value=",">逗号 ,</option>
              <option value="	">制表符 Tab</option>
              <option value=";">分号 ;</option>
            </select>
          </label>
          <label class="mini-field"><span>导入后状态</span>
            <select v-model="status" class="select sm">
              <option value="draft">草稿（推荐）</option>
              <option value="review">待审核</option>
              <option value="synced">已发布</option>
            </select>
          </label>
        </div>

        <template v-if="tableGrid.length">
          <div class="map-row">
            <label v-for="(f, key) in { q: '问题', a: '回答', category: '分类', tags: '标签' }" :key="key" class="mini-field">
              <span>{{ f }}</span>
              <select v-model.number="map[key as keyof typeof map]" class="select sm">
                <option :value="-1">不使用</option>
                <option v-for="c in columns" :key="c.i" :value="c.i">{{ c.label }}</option>
              </select>
            </label>
            <span class="valid">识别到 <b>{{ validCount }}</b> 条有效问答</span>
          </div>

          <div class="preview">
            <table>
              <thead><tr><th>问题</th><th>回答</th><th>分类</th><th>标签</th></tr></thead>
              <tbody>
                <tr v-for="(r, i) in rows.slice(0, 8)" :key="i">
                  <td>{{ r.q }}</td>
                  <td class="ellipsis">{{ r.a }}</td>
                  <td>{{ r.category || '未分类' }}</td>
                  <td>{{ r.tags }}</td>
                </tr>
              </tbody>
            </table>
            <div v-if="rows.length > 8" class="more">仅预览前 8 条，共 {{ rows.length }} 条</div>
          </div>

          <div class="foot-actions">
            <button class="btn btn-primary" :disabled="busy || !validCount" @click="doImportRows">
              <Check :size="15" /> {{ busy ? '导入中…' : `导入 ${validCount} 条` }}
            </button>
            <span class="hint"><Info :size="13" /> 导入后可在「全部知识」按分类筛选、逐条补图片与译文。</span>
          </div>
        </template>
        <div v-else class="empty-hint">粘贴表格或选择文件后，这里会显示列映射与预览</div>
      </div>
    </section>

    <!-- Word -->
    <section v-if="tab === 'word'" class="card">
      <div class="card-body">
        <div class="input-head">
          <button class="btn btn-sm" @click="wordFile?.click()"><Upload :size="14" /> 选择 .docx</button>
          <input ref="wordFile" type="file" accept=".docx" hidden @change="onDocx" />
          <span class="hint">只抽取文字段落；图片请在导入后用编辑器逐条插入。</span>
        </div>

        <textarea v-model="docxText" class="textarea" rows="10" placeholder="上传 Word 后，抽取的文字会出现在这里，可直接编辑"></textarea>

        <div class="foot-actions">
          <button class="btn btn-primary" :disabled="!docxText.trim()" @click="splitDocxToRows">
            <ListOrdered :size="15" /> 按空行拆成问答 <ArrowRight :size="14" />
          </button>
          <span class="hint">每段第一行当问题、其余当回答；拆完会跳到表格页预览，可改列映射后再导入。</span>
        </div>
      </div>
    </section>

    <!-- Markdown -->
    <section v-if="tab === 'md'" class="card">
      <div class="card-body">
        <div class="input-head">
          <label class="btn btn-primary"><Upload :size="14" />合并导入 FAQ ZIP<input type="file" hidden accept=".zip" :disabled="busy" @change="importBundle" /></label>
          <button class="btn btn-sm" @click="mdFile?.click()"><Upload :size="14" /> 选择 .md 文件</button>
          <input ref="mdFile" type="file" accept=".md,.markdown,.txt" hidden @change="onMdFile" />
          <label class="mini-field"><span>方式</span>
            <select v-model="mdMode" class="select sm">
              <option value="merge">合并（保留现有）</option>
              <option value="replace">替换（清空后导入）</option>
            </select>
          </label>
        </div>

        <textarea v-model="mdRaw" class="textarea mono" rows="10"
          placeholder="支持 ### 问题标题和旧版折叠问答"></textarea>

        <div class="foot-actions">
          <button class="btn btn-primary" :disabled="busy || !mdRaw.trim()" @click="doImportMd">
            <Database :size="15" /> {{ busy ? '导入中…' : '导入 Markdown' }}
          </button>
          <span class="hint"><Info :size="13" /> 管理员选择原始 ZIP 后立即合并，保留多语言、图片和 HTML。相同编号或问题会跳过。单独导入 MD 只读取文字和附件链接。</span>
        </div>
      </div>
    </section>

    <div v-if="result" class="result-bar">
      <Check :size="15" /> {{ result }}
      <button class="btn btn-sm" @click="goList">去知识列表查看 <ArrowRight :size="13" /></button>
      <button class="btn btn-sm btn-ghost" @click="result = ''"><RefreshCw :size="13" /> 继续导入</button>
    </div>
  </div>
</template>

<style scoped>
.import-page { padding: 22px 28px; max-width: 1080px; display: flex; flex-direction: column; gap: 14px; }
.page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.page-title { font-size: var(--fs-xl); font-weight: 600; display: flex; align-items: center; gap: 8px; }
.page-title svg { color: var(--accent); }
.page-sub { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 4px; }
.head-actions { display: flex; gap: 10px; }
.mini-field { display: flex; align-items: center; gap: 6px; font-size: var(--fs-xs); color: var(--text-tertiary); white-space: nowrap; }
.mini-field .select { min-width: 96px; }

.warn-bar { display: flex; align-items: center; gap: 6px; padding: 8px 12px; background: var(--warning-soft); color: var(--warning); border-radius: var(--radius); font-size: var(--fs-xs); }

.tabs { display: inline-flex; gap: 4px; background: var(--surface-sub); padding: 3px; border-radius: var(--radius); border: 1px solid var(--border); align-self: flex-start; }
.tabs button { display: inline-flex; align-items: center; gap: 6px; height: var(--control-h-sm); padding: 0 12px; border: 0; background: transparent; border-radius: var(--radius-sm); font-size: var(--fs-sm); color: var(--text-secondary); cursor: pointer; }
.tabs button:hover { background: var(--surface-hover); }
.tabs button.on { background: var(--surface); color: var(--accent); box-shadow: var(--shadow-sm); font-weight: 600; }

.card-body { padding: 16px; display: flex; flex-direction: column; gap: 12px; }
.input-head { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.hint { font-size: var(--fs-xs); color: var(--text-tertiary); display: inline-flex; align-items: center; gap: 4px; }
.textarea { width: 100%; resize: vertical; line-height: 1.65; }
.textarea.mono { font-family: var(--font-mono); font-size: var(--fs-sm); }

.opt-row { display: flex; align-items: center; gap: 16px; flex-wrap: wrap; }
.chk { display: inline-flex; align-items: center; gap: 5px; font-size: var(--fs-xs); color: var(--text-secondary); }

.map-row { display: flex; align-items: center; gap: 14px; flex-wrap: wrap; padding: 10px 12px; background: var(--surface-sub); border-radius: var(--radius); }
.valid { margin-left: auto; font-size: var(--fs-xs); color: var(--text-secondary); }
.valid b { color: var(--accent); font-size: var(--fs-md); }

.preview { border: 1px solid var(--border); border-radius: var(--radius); overflow: hidden; }
.preview table { width: 100%; border-collapse: collapse; font-size: var(--fs-sm); }
.preview th, .preview td { border-bottom: 1px solid var(--border); padding: 7px 10px; text-align: left; vertical-align: top; }
.preview th { background: var(--surface-sub); font-size: var(--fs-xs); color: var(--text-tertiary); font-weight: 600; }
.preview td.ellipsis { max-width: 340px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.more { padding: 8px 10px; font-size: var(--fs-xs); color: var(--text-tertiary); background: var(--surface-sub); }

.foot-actions { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.empty-hint { padding: 28px; text-align: center; font-size: var(--fs-sm); color: var(--text-tertiary); border: 1px dashed var(--border); border-radius: var(--radius); }

.result-bar { display: flex; align-items: center; gap: 10px; padding: 10px 14px; background: var(--success-soft); color: var(--success); border-radius: var(--radius); font-size: var(--fs-sm); }

@media (max-width: 760px) {
  .import-page { padding: 14px 16px; }
  .head-actions { width: 100%; }
  .tabs { width: 100%; overflow-x: auto; }
  .preview td.ellipsis { max-width: 160px; }
}
</style>
