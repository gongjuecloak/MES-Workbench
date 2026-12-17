<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ScrollText, RefreshCw, Download, Search, Radio, Server, AlertTriangle, Info, Filter } from 'lucide-vue-next'
import { api } from '@/services/api/client'
import { toast } from '@/components/ui/toast'

interface LogFile { name: string; size: number; modified: string; current: boolean }
interface LogListResp { dir: string; current: string; files: LogFile[]; policy: string }
interface TailResp { file: string; lines: number; limit: number; size: number; text: string; at: string }

type Level = 'error' | 'warn' | 'info'
interface LogEntry {
  no: number
  clock: string   // 10:49:40
  ms: string      // 579
  module: string  // startup / http / tray ...
  msg: string
  level: Level
}

const files = ref<LogFile[]>([])
const dir = ref('')
const policy = ref('')
const currentFile = ref('')
const text = ref('')
const lineLimit = ref(500)
const level = ref<'all' | 'issues' | 'error'>('all')
const moduleFilter = ref('')
const q = ref('')
const withHttp = ref(false)
const autoRefresh = ref(false)
const loading = ref(false)
const fetchedAt = ref('')
let timer: number | null = null

const LINE_OPTS = [200, 500, 1000, 2000, 5000]

// 把 "2026/12/12 10:49:40.579567 [startup] xxx" 解析成结构化事件，
// 不再以终端文本形式展示，而是时间 + 模块 + 内容三段式。
const reLine = /^(\d{4}\/\d{2}\/\d{2})[ T](\d{2}:\d{2}:\d{2})(?:\.(\d{1,6}))?\s*(?:\[([^\]]+)\])?\s*(.*)$/

function detectLevel(mod: string, msg: string): Level {
  const s = (mod + ' ' + msg).toLowerCase()
  if (s.includes('error') || s.includes('fatal') || s.includes('panic') || s.includes('失败') || s.includes('异常退出') || s.includes('✘')) return 'error'
  if (s.includes('warn') || s.includes('警告') || s.includes('超期') || s.includes('已被占用') || s.includes('占用')) return 'warn'
  return 'info'
}

const entries = computed<LogEntry[]>(() => {
  if (!text.value) return []
  return text.value.split('\n').map((raw, idx) => {
    const t = raw.trimEnd()
    const m = t.match(reLine)
    if (!m) {
      return { no: idx + 1, clock: '', ms: '', module: '', msg: t, level: detectLevel('', t) }
    }
    const mod = m[4] || ''
    return {
      no: idx + 1,
      clock: m[2],
      ms: (m[3] || '').slice(0, 3),
      module: mod,
      msg: m[5] || '',
      level: detectLevel(mod, m[5] || ''),
    }
  }).filter(e => e.msg !== '' && !/^[-—=~*]{3,}$/.test(e.msg))
})

const modules = computed(() => {
  const m = new Map<string, number>()
  for (const e of entries.value) {
    if (!e.module) continue
    m.set(e.module, (m.get(e.module) || 0) + 1)
  }
  return [...m.entries()].sort((a, b) => b[1] - a[1])
})

const counts = computed(() => {
  let err = 0, warn = 0, http = 0
  for (const e of entries.value) {
    if (e.level === 'error') err++
    else if (e.level === 'warn') warn++
    if (e.module === 'http') http++
  }
  return { err, warn, http, total: entries.value.length }
})

const shown = computed(() => {
  const kw = q.value.trim().toLowerCase()
  return entries.value.filter(e => {
    if (!withHttp.value && e.module === 'http') return false
    if (level.value === 'issues' && e.level === 'info') return false
    if (level.value === 'error' && e.level !== 'error') return false
    if (moduleFilter.value && e.module !== moduleFilter.value) return false
    if (kw) {
      const s = (e.module + ' ' + e.msg + ' ' + e.clock).toLowerCase()
      if (!s.includes(kw)) return false
    }
    return true
  })
})

const currentInfo = computed(() => files.value.find(f => f.name === currentFile.value) || null)

function humanSize(n: number) {
  if (n < 1024) return n + ' B'
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB'
  return (n / 1024 / 1024).toFixed(1) + ' MB'
}

function moduleTone(mod: string) {
  if (mod === 'startup') return 'accent'
  if (mod === 'tray') return 'success'
  if (mod === 'shutdown') return 'warning'
  if (mod === 'http') return 'muted'
  return 'neutral'
}

async function loadFiles(keep = true) {
  try {
    const r = await api.get<LogListResp>('/api/logs')
    files.value = r.files || []
    dir.value = r.dir
    policy.value = r.policy
    if (!keep || !currentFile.value || !files.value.some(f => f.name === currentFile.value)) {
      currentFile.value = r.current || (files.value[0]?.name ?? '')
    }
  } catch (e) {
    toast('读取日志列表失败：' + (e as Error).message, 'error')
  }
}

async function tail() {
  if (!currentFile.value) return
  loading.value = true
  try {
    const r = await api.get<TailResp>(`/api/logs/tail?file=${encodeURIComponent(currentFile.value)}&lines=${lineLimit.value}`)
    text.value = r.text || ''
    fetchedAt.value = r.at
  } catch (e) {
    toast('读取日志失败：' + (e as Error).message, 'error')
  }
  loading.value = false
}

async function refresh() {
  await loadFiles()
  await tail()
}

function toggleAuto() {
  autoRefresh.value = !autoRefresh.value
  if (autoRefresh.value) {
    timer = window.setInterval(() => tail(), 8000)
    toast('已开启自动刷新（每 8 秒）')
  } else if (timer) {
    window.clearInterval(timer)
    timer = null
  }
}

function download() {
  if (!currentFile.value) return
  const a = document.createElement('a')
  a.href = `/api/logs/download?file=${encodeURIComponent(currentFile.value)}`
  a.download = currentFile.value
  a.click()
}

watch(currentFile, () => tail())
watch(lineLimit, () => tail())

onMounted(async () => {
  await loadFiles(false)
  await tail()
})
onUnmounted(() => { if (timer) window.clearInterval(timer) })
</script>

<template>
  <div class="logs-page">
    <!-- 概览 -->
    <div class="logs-head">
      <div class="card sum-card">
        <div class="sum-ic accent"><ScrollText :size="18" /></div>
        <div class="sum-main">
          <div class="sum-num">{{ counts.total }}</div>
          <div class="sum-label">事件数（最近 {{ lineLimit }} 行）</div>
        </div>
      </div>
      <div class="card sum-card">
        <div class="sum-ic danger"><AlertTriangle :size="18" /></div>
        <div class="sum-main">
          <div class="sum-num">{{ counts.err }}</div>
          <div class="sum-label">错误 / 失败</div>
        </div>
      </div>
      <div class="card sum-card">
        <div class="sum-ic warning"><Info :size="18" /></div>
        <div class="sum-main">
          <div class="sum-num">{{ counts.warn }}</div>
          <div class="sum-label">警告</div>
        </div>
      </div>
      <div class="card sum-card wide">
        <div class="sum-ic"><Server :size="18" /></div>
        <div class="sum-main">
          <div class="sum-num small">{{ files.length }} 个文件 · {{ humanSize(currentInfo?.size ?? 0) }}</div>
          <div class="sum-label">{{ policy }}</div>
        </div>
      </div>
    </div>

    <!-- 工具条 -->
    <div class="card logs-toolbar">
      <div class="tb-row">
        <div class="grp">
          <label class="lb">日志文件</label>
          <select v-model="currentFile" class="select file-select">
            <option v-for="f in files" :key="f.name" :value="f.name">
              {{ f.name }}{{ f.current ? '（当前）' : '' }} · {{ humanSize(f.size) }}
            </option>
          </select>
        </div>

        <div class="grp">
          <label class="lb">范围</label>
          <select v-model.number="lineLimit" class="select lines-select">
            <option v-for="n in LINE_OPTS" :key="n" :value="n">最近 {{ n }} 行</option>
          </select>
        </div>

        <div class="grp">
          <label class="lb">模块</label>
          <select v-model="moduleFilter" class="select mod-select">
            <option value="">全部模块</option>
            <option v-for="[m, c] in modules" :key="m" :value="m">{{ m }}（{{ c }}）</option>
          </select>
        </div>

        <div class="seg">
          <button :class="{ on: level === 'all' }" @click="level = 'all'">全部</button>
          <button :class="{ on: level === 'issues' }" @click="level = 'issues'">仅问题</button>
          <button :class="{ on: level === 'error' }" @click="level = 'error'">仅错误</button>
        </div>

        <label class="chk" :title="`默认隐藏 http 访问日志（共 ${counts.http} 条），避免刷屏`">
          <input type="checkbox" v-model="withHttp" /> 含访问日志
        </label>

        <div class="tb-right">
          <div class="search-wrap">
            <Search :size="14" />
            <input v-model="q" class="input" placeholder="搜索事件内容" />
          </div>
          <button class="btn btn-sm" @click="refresh" :disabled="loading">
            <RefreshCw :size="14" :class="{ spin: loading }" /> 刷新
          </button>
          <button class="btn btn-sm" :class="{ 'btn-primary': autoRefresh }" @click="toggleAuto">
            <Radio :size="14" /> {{ autoRefresh ? '自动刷新中' : '自动刷新' }}
          </button>
          <button class="btn btn-sm" @click="download" :disabled="!currentFile">
            <Download :size="14" /> 下载
          </button>
        </div>
      </div>
      <div class="tb-meta">
        <span class="path" :title="dir"><Filter :size="12" /> {{ dir }}</span>
        <span v-if="fetchedAt">最后读取 {{ fetchedAt }}</span>
        <span>显示 {{ shown.length }} / {{ counts.total }} 条</span>
      </div>
    </div>

    <!-- 事件流 -->
    <div class="card log-card">
      <div class="log-head">
        <span class="c-time">时间</span>
        <span class="c-mod">模块</span>
        <span class="c-msg">事件</span>
      </div>
      <div class="log-body">
        <div v-if="!shown.length" class="log-empty">
          <ScrollText :size="24" />
          <div>没有符合条件的事件</div>
          <div class="muted">换一个关键字，或把筛选切回「全部」</div>
        </div>
        <div v-for="e in shown" :key="e.no" class="log-item" :class="e.level">
          <span class="c-time">
            <span class="t">{{ e.clock || '—' }}</span>
            <span v-if="e.ms" class="ms">.{{ e.ms }}</span>
          </span>
          <span class="c-mod">
            <span v-if="e.module" class="mod-chip" :class="moduleTone(e.module)">{{ e.module }}</span>
            <span v-else class="mod-chip neutral">系统</span>
          </span>
          <span class="c-msg">
            <span v-if="e.level === 'error'" class="lvl-chip error">错误</span>
            <span v-else-if="e.level === 'warn'" class="lvl-chip warn">警告</span>
            <span class="txt">{{ e.msg }}</span>
          </span>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.logs-page { display: flex; flex-direction: column; gap: 12px; height: 100%; min-height: 0; overflow: hidden; }

/* 概览卡 */
.logs-head { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)) minmax(0, 1.4fr); gap: 12px; }
.sum-card { display: flex; align-items: center; gap: 12px; padding: 14px 16px; min-width: 0; }
.sum-ic { width: 34px; height: 34px; border-radius: var(--radius); display: grid; place-items: center; background: var(--surface-hover); color: var(--text-secondary); flex: none; }
.sum-ic.accent { background: var(--accent-soft); color: var(--accent); }
.sum-ic.danger { background: var(--danger-soft); color: var(--danger); }
.sum-ic.warning { background: var(--warning-soft); color: var(--warning); }
.sum-main { min-width: 0; }
.sum-num { font-size: 20px; font-weight: 600; line-height: 1.2; }
.sum-num.small { font-size: 13px; font-weight: 600; }
.sum-label { font-size: var(--fs-xs); color: var(--text-tertiary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

/* 工具条 */
.logs-toolbar { padding: 12px 14px; display: flex; flex-direction: column; gap: 8px; }
.tb-row { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.grp { display: flex; align-items: center; gap: 6px; min-width: 0; }
.lb { font-size: var(--fs-xs); color: var(--text-tertiary); white-space: nowrap; }
.file-select { width: min(280px, 32vw); }
.lines-select { width: 118px; }
.mod-select { width: 136px; }
.tb-right { margin-left: auto; display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.search-wrap { position: relative; display: flex; align-items: center; }
.search-wrap svg { position: absolute; left: 9px; color: var(--text-tertiary); pointer-events: none; }
.search-wrap .input { padding-left: 28px; width: 190px; }

.seg { display: inline-flex; border: 1px solid var(--border); border-radius: var(--radius); overflow: hidden; }
.seg button { border: 0; background: transparent; padding: 0 10px; height: var(--control-h-sm); font-size: var(--fs-xs); color: var(--text-secondary); cursor: pointer; }
.seg button:hover { background: var(--surface-hover); }
.seg button.on { background: var(--accent-soft); color: var(--accent); font-weight: 600; }

.chk { display: inline-flex; align-items: center; gap: 4px; font-size: var(--fs-xs); color: var(--text-secondary); white-space: nowrap; }

.tb-meta { display: flex; align-items: center; gap: 14px; font-size: var(--fs-xs); color: var(--text-tertiary); flex-wrap: wrap; }
.tb-meta .path { display: inline-flex; align-items: center; gap: 4px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 52vw; }

/* 事件流 */
.log-card { flex: 1; min-height: 0; padding: 0; display: flex; flex-direction: column; overflow: hidden; }
.log-head {
  display: grid; grid-template-columns: 104px 96px 1fr; gap: 10px;
  padding: 9px 16px; background: var(--surface-sub); border-bottom: 1px solid var(--border);
  font-size: var(--fs-xs); color: var(--text-tertiary); font-weight: 600; flex: none;
}
.log-body { flex: 1; min-height: 0; overflow-y: auto; }
.log-item {
  display: grid; grid-template-columns: 104px 96px 1fr; gap: 10px; align-items: baseline;
  padding: 9px 16px; border-bottom: 1px solid var(--border);
  font-size: var(--fs-sm); color: var(--text);
}
.log-item:last-child { border-bottom: 0; }
.log-item:hover { background: var(--surface-sub); }
.log-item.error { background: var(--danger-soft); }
.log-item.error:hover { background: var(--danger-soft); }
.log-item.warn { background: var(--warning-soft); }
.log-item.warn:hover { background: var(--warning-soft); }

.c-time { font-family: var(--font-mono); font-size: var(--fs-xs); color: var(--text-secondary); white-space: nowrap; }
.c-time .ms { color: var(--text-tertiary); }
.c-mod { display: flex; align-items: center; }
.c-msg { display: flex; align-items: baseline; gap: 6px; min-width: 0; }
.txt { word-break: break-word; line-height: 1.55; }

.mod-chip {
  display: inline-block; padding: 1px 7px; border-radius: 999px; font-size: var(--fs-xs); font-weight: 600;
  background: var(--surface-hover); color: var(--text-secondary);
}
.mod-chip.accent { background: var(--accent-soft); color: var(--accent); }
.mod-chip.success { background: var(--success-soft); color: var(--success); }
.mod-chip.warning { background: var(--warning-soft); color: var(--warning); }
.mod-chip.muted { background: var(--surface-sub); color: var(--text-tertiary); font-weight: 500; }

.lvl-chip { flex: none; padding: 0 6px; border-radius: 4px; font-size: var(--fs-xs); font-weight: 600; }
.lvl-chip.error { background: var(--danger); color: #fff; }
.lvl-chip.warn { background: var(--warning-soft); color: var(--warning); border: 1px solid #EFD9AC; }

.log-empty { height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 6px; color: var(--text-tertiary); font-size: var(--fs-sm); }
.muted { color: var(--text-tertiary); font-size: var(--fs-xs); }

.spin { animation: spin 1s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }

@media (max-width: 1200px) {
  .logs-head { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .search-wrap .input { width: 150px; }
}
@media (max-width: 760px) {
  .logs-head { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .grp { flex: 1 1 46%; }
  .file-select { width: 100%; }
  .lines-select, .mod-select { width: 100%; }
  .tb-right { margin-left: 0; width: 100%; }
  .search-wrap { flex: 1; }
  .search-wrap .input { width: 100%; }
  .tb-meta .path { max-width: 100%; }

  /* 手机端：时间与模块一行，事件内容另起一行 */
  .log-head { display: none; }
  .log-item { grid-template-columns: 1fr auto; grid-template-areas: "time mod" "msg msg"; gap: 4px 8px; padding: 10px 12px; }
  .log-item .c-time { grid-area: time; }
  .log-item .c-mod { grid-area: mod; justify-content: flex-end; }
  .log-item .c-msg { grid-area: msg; }
  .mod-chip { font-size: 10px; }
}
</style>
