<script setup lang="ts">
// 问题详情：围绕「一个问题」组织阅读。
//   标题 → 问题描述 / 原因分析 / 解决方案 / 操作步骤 / 注意事项 → 是否有帮助 → 相关问题
// 正文仍然是一份 Markdown，按二级标题分节呈现；没有分节就整篇呈现。
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  Pencil, Link2, History, MessageSquare, Printer, ChevronRight, ArrowLeft,
  ImageOff, Check, ThumbsUp, ThumbsDown, Clock3, User2,
  CornerDownRight, CheckCircle2, Loader2,
} from 'lucide-vue-next'
import { useWorkbenchStore, type Item } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import StatusTag from '@/components/ui/StatusTag.vue'
import Modal from '@/components/ui/Modal.vue'
import { toast } from '@/components/ui/toast'
import { api } from '@/services/api/client'
import { renderMarkdown, normalizeImageSrc } from '@/services/markdown'
import { parseAnswer, fmtDay, statusMeta, KIND_LABEL } from '@/services/faq'
import { lineDiff, type DiffRow } from '@/utils/diff'

const route = useRoute()
const router = useRouter()
const wb = useWorkbenchStore()
const auth = useAuthStore()

const id = computed(() => String(route.params.id || ''))
const lang = ref(String(route.query.lang || ''))

const item = computed(() => wb.items.find(i => i.id === id.value) || null)
const activeLang = computed(() => {
  const want = lang.value || wb.master
  if (item.value?.translations?.[want]) return want
  return wb.master
})
const tr = computed(() => item.value ? wb.trOf(item.value, activeLang.value) : null)
const langs = computed(() => (wb.languages.length ? wb.languages : [{ code: wb.master, name: wb.master }]))
const filledLangs = computed(() => item.value
  ? langs.value.filter(l => (item.value!.translations?.[l.code]?.q || '').trim())
  : [])

const parsed = computed(() => parseAnswer(tr.value?.a || ''))
const introHtml = computed(() => renderMarkdown(parsed.value.intro))
const sectionHtml = computed(() => parsed.value.sections.map(s => ({
  ...s,
  html: renderMarkdown(s.markdown),
  label: KIND_LABEL[s.kind],
})))
const hasBody = computed(() => !!(tr.value?.a || '').trim())

const meta = computed(() => statusMeta(tr.value?.status))
const updated = computed(() => fmtDay(item.value?.updatedAt))
const wordCount = computed(() => (tr.value?.a || '').replace(/\s/g, '').length)

// ---------- 反馈 ----------
const fbKey = computed(() => `mom-faq-fb:${id.value}:${activeLang.value}`)
const fb = ref<'up' | 'down' | ''>('')
onMounted(() => { try { fb.value = (localStorage.getItem(fbKey.value) as 'up' | 'down') || '' } catch { /* ignore */ } })
watch(fbKey, k => { try { fb.value = (localStorage.getItem(k) as 'up' | 'down') || '' } catch { fb.value = '' } })
async function feedback(ok: boolean) {
  fb.value = ok ? 'up' : 'down'
  try { localStorage.setItem(fbKey.value, fb.value) } catch { /* ignore */ }
  try { await api.post('/api/share/track', { kind: 'feedback', itemId: id.value, lang: activeLang.value, ok }, true) } catch { /* 埋点失败不影响阅读 */ }
  if (ok) {
    toast('谢谢反馈，答案已标记为有帮助', 'success')
  } else {
    toast(auth.canEdit
      ? '已记录。你可以在下方讨论区说明哪里不对'
      : '已记录，维护者会看到这条反馈', 'success')
    // 引导到讨论区：展开并滚动，只读用户也能看到已有讨论。
    await nextTick()
    document.getElementById('talk')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
    if (auth.canEdit) talkOpen.value = true
  }
}

// ---------- 相关问题 ----------
interface Relation { fromId: string; toId: string; kind: string }
const relations = ref<Relation[]>([])
const relatedItems = computed<Item[]>(() => {
  if (!item.value) return []
  const ids = relations.value
    .map(r => (r.fromId === item.value!.id ? r.toId : r.fromId))
    .filter(x => x && x !== item.value!.id)
  if (ids.length) {
    return ids
      .map(rid => wb.items.find(i => i.id === rid))
      .filter((x): x is Item => !!x)
      .slice(0, 6)
  }
  return wb.items.filter(i => i.id !== item.value!.id && i.category === item.value!.category).slice(0, 4)
})
const isExplicit = computed(() => relations.value.length > 0)
async function loadRelations() {
  if (!item.value) return
  try {
    const r = await api.get<{ items: Relation[] }>(`/api/relations?item=${encodeURIComponent(id.value)}`, true)
    relations.value = r.items || []
  } catch { relations.value = [] }
}

// ---------- 历史版本 ----------
interface Rev {
  name: string; versionNo?: number; versionId?: number; at: string
  actor?: string; summary?: string; kind?: string; lang: string; bytes?: number
  current?: boolean; first?: boolean
}
const revOpen = ref(false)
const revLoading = ref(false)
const revs = ref<Rev[]>([])
const revPick = ref<Rev | null>(null)
const revDiff = ref<DiffRow[] | null>(null)
const revDiffBusy = ref(false)
const restoring = ref(false)

async function openHistory() {
  revOpen.value = true
  revPick.value = null
  revDiff.value = null
  revLoading.value = true
  try {
    const r = await api.get<{ items: Rev[] }>(`/api/revisions?id=${encodeURIComponent(id.value)}&lang=${activeLang.value}`, true)
    revs.value = (r.items || []).filter(x => !x.current)
  } catch (e) {
    toast('历史版本加载失败：' + (e as Error).message, 'error')
  } finally {
    revLoading.value = false
  }
}
async function pickRev(r: Rev) {
  revPick.value = r
  revDiffBusy.value = true
  try {
    const d = await api.get<{ before: string; after: string }>(
      `/api/revisions/diff?id=${encodeURIComponent(id.value)}&name=${encodeURIComponent(r.name)}&lang=${activeLang.value}`, true)
    revDiff.value = lineDiff(d.before || '', d.after || '').slice(0, 400)
  } catch (e) {
    toast('差异加载失败：' + (e as Error).message, 'error')
    revDiff.value = null
  } finally {
    revDiffBusy.value = false
  }
}
async function restoreRev() {
  if (!revPick.value?.versionNo) return
  if (!confirm(`把 v${revPick.value.versionNo} 的${wb.langName(activeLang.value)}正文恢复为当前版本？\n原历史不会删除，恢复本身会生成新版本。`)) return
  restoring.value = true
  try {
    await api.post('/api/revisions/restore', { itemId: id.value, lang: activeLang.value, version: revPick.value.versionNo })
    await wb.load()
    toast('已恢复，并生成了新的历史版本', 'success')
    revOpen.value = false
    await nextTick(); buildToc()
  } catch (e) {
    toast('恢复失败：' + (e as Error).message, 'error')
  } finally {
    restoring.value = false
  }
}

// ---------- 讨论 ----------
interface Reply { id: number; content: string; createdBy: string; createdAt: string }
interface Talk {
  id: number; itemId: string; lang: string; title: string; content: string
  status: string; createdBy: string; createdAt: string; replies?: Reply[]
}
const talks = ref<Talk[]>([])
const talkOpen = ref(false)
const talkTitle = ref('')
const talkBody = ref('')
const talkBusy = ref(false)
const replyFor = ref<number | null>(null)
const replyText = ref('')

async function loadTalks() {
  if (!item.value) return
  try {
    const r = await api.get<{ items: Talk[] }>(`/api/discussions?item=${encodeURIComponent(id.value)}&limit=50`, true)
    talks.value = r.items || []
  } catch { talks.value = [] }
}
async function createTalk() {
  if (!talkTitle.value.trim()) return toast('先写一句讨论标题', 'warning')
  talkBusy.value = true
  try {
    await api.post('/api/discussions', { itemId: id.value, lang: activeLang.value, title: talkTitle.value.trim(), content: talkBody.value.trim() })
    talkTitle.value = ''; talkBody.value = ''
    await loadTalks()
    toast('讨论已发起', 'success')
  } catch (e) { toast((e as Error).message, 'error') } finally { talkBusy.value = false }
}
async function sendReply(t: Talk) {
  if (!replyText.value.trim()) return
  talkBusy.value = true
  try {
    await api.post('/api/discussions/reply', { id: t.id, content: replyText.value.trim() })
    replyText.value = ''; replyFor.value = null
    await loadTalks()
  } catch (e) { toast((e as Error).message, 'error') } finally { talkBusy.value = false }
}
async function resolveTalk(t: Talk) {
  try {
    await api.post('/api/discussions/status', { id: t.id, status: t.status === 'resolved' ? 'open' : 'resolved' })
    await loadTalks()
  } catch (e) { toast((e as Error).message, 'error') }
}

// ---------- 目录 ----------
interface TocItem { key: string; title: string; label: string }
const toc = ref<TocItem[]>([])
const activeToc = ref('')
function buildToc() {
  const list = sectionHtml.value
    .filter(s => s.title || sectionHtml.value.length > 1)
    .map(s => ({ key: s.key, title: s.title || '解答', label: s.label }))
  if (parsed.value.intro) list.unshift({ key: 'intro', title: '问题描述', label: '问题描述' })
  toc.value = list
}
function goSection(key: string) {
  const el = document.getElementById(`sec-${key}`)
  if (!el) return
  el.scrollIntoView({ behavior: 'smooth', block: 'start' })
  activeToc.value = key
}
function printPage() { window.print() }

// 问答截图：相对路径归一为 /images/…；作者上传时的内部文件名不当图注。
function shotSrc(src: string) { return normalizeImageSrc(src) }
function shotAlt(alt: string, i: number) {
  const a = (alt || '').trim()
  if (!a || /^[a-z]{0,3}[_-]?\d{8,}/i.test(a)) return `问题截图 ${i + 1}`
  return a
}

async function copyLink() {
  try {
    await navigator.clipboard.writeText(location.href)
    toast('链接已复制', 'success')
  } catch { toast('复制失败，请手动复制地址栏', 'warning') }
}

function switchLang(code: string) {
  lang.value = code
  router.replace({ query: { ...route.query, lang: code } })
}

// 路由切换（相关问题之间跳转）时刷新依赖数据的块
watch(() => route.params.id, async () => {
  relations.value = []
  talks.value = []
  revs.value = []
  await nextTick()
  buildToc()
  loadRelations()
  loadTalks()
  window.scrollTo({ top: 0 })
}, { immediate: false })

watch(sectionHtml, () => { nextTick().then(buildToc) })
watch(activeLang, () => { nextTick().then(buildToc) })

onMounted(() => {
  if (!lang.value) lang.value = wb.master
  wb.visit(id.value)
  buildToc()
  loadRelations()
  loadTalks()
})

const lightbox = ref<HTMLDialogElement>()
const gallery = ref<{src: string; alt: string}[]>([])
const photo = ref(0)
const zoom = ref(1)
function openPhoto(event: MouseEvent) {
  const target = event.target as Element
  const image = target.closest('.shot')?.querySelector('img') || target.closest('img')
  if (!image) return
  event.preventDefault()
  event.stopPropagation()
  const images = Array.from((event.currentTarget as HTMLElement).querySelectorAll('img'))
  photo.value = images.indexOf(image)
  gallery.value = images.map(im => ({src: im.currentSrc || im.src, alt: im.alt}))
  zoom.value = 1
  lightbox.value?.showModal()
}
function stepPhoto(delta: number) {
  photo.value = (photo.value + delta + gallery.value.length) % gallery.value.length
  zoom.value = 1
}
function changeZoom(delta: number) {
  zoom.value = Math.max(0.5, Math.min(4, zoom.value + delta))
}
watch(() => route.fullPath, () => lightbox.value?.close())
</script>

<template>
  <div v-if="!item" class="page">
    <div class="empty">
      <div class="empty-title">这个问题不存在或已被删除</div>
      <div class="empty-desc">它可能已经合并到别的问题，或者还在回收站里。</div>
      <div style="margin-top:16px">
        <button class="btn" @click="router.push('/faq')"><ArrowLeft :size="14" /> 返回问题库</button>
      </div>
    </div>
  </div>

  <div v-else class="detail">
    <article class="article" @click.capture="openPhoto">
      <!-- 面包屑 -->
      <nav class="crumb">
        <RouterLink to="/faq">问题库</RouterLink>
        <ChevronRight :size="12" />
        <RouterLink :to="{ path: '/faq', query: { cat: item.category } }">{{ item.category || '未分类' }}</RouterLink>
      </nav>

      <!-- 标题区 -->
      <header class="head">
        <div class="head-meta">
          <StatusTag :status="tr?.status" />
          <span class="head-note">{{ meta.note }}</span>
          <span class="meta-dot"></span>
          <span class="meta-line"><Clock3 :size="12" /> 更新于 {{ updated }}</span>
          <span v-if="tr?.owner" class="meta-line"><User2 :size="12" /> {{ tr.owner }}</span>
        </div>

        <h1 class="title">{{ wb.titleOf(item, activeLang) }}</h1>

        <div class="head-tools">
          <div v-if="filledLangs.length > 1" class="lang-switch">
            <span class="eyebrow">语言</span>
            <button
              v-for="l in filledLangs" :key="l.code" class="lang-btn"
              :class="{ on: activeLang === l.code }" @click="switchLang(l.code)"
            >{{ l.name }}</button>
          </div>
          <span class="spacer"></span>
          <button class="btn btn-sm" @click="copyLink"><Link2 :size="14" /> 复制链接</button>
          <button class="btn btn-sm" @click="openHistory"><History :size="14" /> 历史版本</button>
          <RouterLink v-if="auth.canEdit" class="btn btn-sm btn-primary" :to="{ path: `/faq/${item.id}/edit`, query: { lang: activeLang } }">
            <Pencil :size="14" /> 编辑
          </RouterLink>
        </div>
      </header>

      <!-- 问题截图 -->
      <div v-if="tr?.qImages?.length" class="shots">
        <button type="button" v-for="(im, i) in tr.qImages" :key="i" class="shot">
          <img :src="shotSrc(im.src)" :alt="shotAlt(im.alt, i)" loading="lazy" />
          <span v-if="shotAlt(im.alt, i) !== `问题截图 ${i + 1}`" class="shot-cap">{{ shotAlt(im.alt, i) }}</span>
        </button>
      </div>

      <!-- 正文 -->
      <div v-if="hasBody" class="content">
        <section v-if="introHtml" id="sec-intro" class="sec sec-intro">
          <div class="md-body" v-html="introHtml"></div>
        </section>

        <section
          v-for="(s, i) in sectionHtml" :key="s.key" :id="`sec-${s.key}`"
          class="sec" :class="[`kind-${s.kind}`]"
        >
          <div class="sec-head">
            <span class="sec-no num">{{ String(i + 1).padStart(2, '0') }}</span>
            <h2 class="sec-title">{{ s.title || '解答' }}</h2>
            <span v-if="s.label && s.title !== s.label" class="sec-kind eyebrow">{{ s.label }}</span>
          </div>
          <div class="md-body" v-html="s.html"></div>
        </section>
      </div>

      <div v-else class="no-body">
        <ImageOff :size="26" :stroke-width="1.4" />
        <div class="empty-title">这个语言还没有答案</div>
        <div class="empty-desc">
          <template v-if="activeLang !== wb.master">
            中文版已有内容，可以先看中文，或补一份{{ wb.langName(activeLang) }}翻译。
          </template>
          <template v-else>把问题现象、原因和解决步骤写下来，下次遇到就不用再查。</template>
        </div>
        <div class="no-body-actions">
          <button v-if="activeLang !== wb.master && filledLangs.length" class="btn btn-sm" @click="switchLang(wb.master)">
            查看{{ wb.langName(wb.master) }}
          </button>
          <RouterLink v-if="auth.canEdit" class="btn btn-sm btn-accent" :to="{ path: `/faq/${item.id}/edit`, query: { lang: activeLang } }">
            <Pencil :size="14" /> 补充答案
          </RouterLink>
        </div>
      </div>

      <!-- 反馈：只读用户也可评价，帮助维护者定位问题答案 -->
      <section v-if="hasBody" class="feedback">
        <div class="fb-q">
          <span class="fb-title">这个问题解决了吗？</span>
          <span class="fb-sub">你的反馈会进入维护清单，帮我们优先补齐不准确的答案。</span>
        </div>
        <div class="fb-actions">
          <button class="fb-btn" :class="{ on: fb === 'up' }" :disabled="!!fb" @click="feedback(true)">
            <ThumbsUp :size="15" /> 有帮助
          </button>
          <button class="fb-btn" :class="{ on: fb === 'down' }" :disabled="!!fb" @click="feedback(false)">
            <ThumbsDown :size="15" /> 没帮助
          </button>
          <span v-if="fb" class="fb-thanks">
            <Check :size="13" /> 已记录
          </span>
        </div>
      </section>

      <!-- 讨论 -->
      <section id="talk" class="talk">
        <div class="talk-head">
          <h2 class="section-title"><MessageSquare :size="15" /> 讨论</h2>
          <span class="section-count">{{ talks.filter(t => t.status !== 'resolved').length }} 待处理 / {{ talks.length }}</span>
          <span class="spacer"></span>
          <button v-if="auth.canEdit" class="btn btn-sm" @click="talkOpen = !talkOpen">
            {{ talkOpen ? '收起' : '发起讨论' }}
          </button>
        </div>

        <div v-if="talkOpen" class="talk-new">
          <input v-model="talkTitle" class="input" placeholder="讨论标题，例如：这条步骤在旧版本里不适用" />
          <textarea v-model="talkBody" class="textarea" rows="3" placeholder="补充说明（可选）：现象、版本、工位…"></textarea>
          <div class="talk-actions">
            <button class="btn btn-sm btn-primary" :disabled="talkBusy" @click="createTalk">
              <Loader2 v-if="talkBusy" :size="13" class="spin" /> 提交讨论
            </button>
            <button class="btn btn-sm btn-ghost" @click="talkOpen = false">取消</button>
          </div>
        </div>

        <div v-if="talks.length" class="talk-list">
          <div v-for="t in talks" :key="t.id" class="talk-item" :class="{ resolved: t.status === 'resolved' }">
            <div class="talk-row">
              <span class="talk-state" :class="t.status === 'resolved' ? 'ok' : 'wait'"></span>
              <div class="talk-main">
                <div class="talk-title">{{ t.title }}</div>
                <div class="talk-meta">{{ t.createdBy || '匿名' }} · {{ fmtDay(t.createdAt) }}</div>
                <p v-if="t.content" class="talk-body">{{ t.content }}</p>
                <div v-for="r in t.replies || []" :key="r.id" class="reply">
                  <CornerDownRight :size="12" />
                  <span><b>{{ r.createdBy || '匿名' }}</b> {{ r.content }}</span>
                </div>
              </div>
              <div class="talk-tools">
                <button v-if="auth.canEdit" class="mini" @click="replyFor = replyFor === t.id ? null : t.id">回复</button>
                <button v-if="auth.canEdit" class="mini" :title="t.status === 'resolved' ? '重新打开' : '标记已解决'" @click="resolveTalk(t)">
                  <CheckCircle2 :size="12" />
                </button>
              </div>
            </div>
            <div v-if="replyFor === t.id" class="reply-box">
              <input v-model="replyText" class="input" placeholder="写一句回复…" @keyup.enter="sendReply(t)" />
              <button class="btn btn-sm btn-primary" :disabled="talkBusy" @click="sendReply(t)">发送</button>
            </div>
          </div>
        </div>
        <p v-else class="talk-empty">还没有讨论。发现问题不准确时，可以在这里提出来。</p>
      </section>
    </article>

    <!-- 右栏 -->
    <aside class="rail">
      <section v-if="toc.length" class="rail-block">
        <div class="rail-head"><span class="eyebrow">本页目录</span></div>
        <button v-for="t in toc" :key="t.key" class="toc-item" :class="{ on: activeToc === t.key }" @click="goSection(t.key)">
          {{ t.title }}
        </button>
      </section>

      <section class="rail-block">
        <div class="rail-head">
          <span class="eyebrow">{{ isExplicit ? '相关问题' : '同类问题' }}</span>
        </div>
        <div v-if="relatedItems.length" class="rel-list">
          <RouterLink v-for="r in relatedItems" :key="r.id" class="rel-item" :to="`/faq/${r.id}`">
            <span class="rel-q">{{ wb.titleOf(r, activeLang) }}</span>
            <span class="rel-meta">{{ r.category }}</span>
          </RouterLink>
        </div>
        <p v-else class="rail-empty">还没有关联到其它问题。</p>
        <RouterLink v-if="auth.canEdit" class="rail-more" :to="{ path: '/knowledge/links' }">
          维护关联 <ChevronRight :size="12" />
        </RouterLink>
      </section>

      <section class="rail-block">
        <div class="rail-head"><span class="eyebrow">信息</span></div>
        <dl class="facts">
          <div class="fact"><dt>分类</dt><dd>{{ item.category || '未分类' }}</dd></div>
          <div class="fact"><dt>状态</dt><dd>{{ meta.label }}</dd></div>
          <div class="fact"><dt>语言</dt><dd>{{ filledLangs.map(l => l.name).join(' / ') || '—' }}</dd></div>
          <div class="fact"><dt>字数</dt><dd class="num">{{ wordCount }}</dd></div>
          <div v-if="item.tags?.length" class="fact"><dt>标签</dt>
            <dd class="fact-tags">
              <RouterLink v-for="t in item.tags" :key="t" :to="{ path: '/faq', query: { tag: t } }">#{{ t }}</RouterLink>
            </dd>
          </div>
        </dl>
      </section>

      <button class="print-btn" @click="printPage"><Printer :size="13" /> 打印这条问答</button>
    </aside>

    <!-- 历史版本弹窗 -->
    <Modal :open="revOpen" title="历史版本" :desc="`${wb.langName(activeLang)} · 恢复历史会生成新版本，旧版本永远不会被删除`" wide @close="revOpen = false">
      <div class="rev-wrap">
        <div class="rev-list">
          <div v-if="revLoading" class="rev-loading"><Loader2 :size="14" class="spin" /> 加载中…</div>
          <template v-else-if="revs.length">
            <button v-for="r in revs" :key="r.name" class="rev-item" :class="{ on: revPick?.name === r.name }" @click="pickRev(r)">
              <span class="rev-no num">{{ r.name }}</span>
              <span class="rev-info">
                <span class="rev-sum">{{ r.summary || r.kind || '内容更新' }}</span>
                <span class="rev-sub">{{ r.actor || '未知' }} · {{ r.at }}</span>
              </span>
            </button>
          </template>
          <p v-else class="rev-empty">还没有历史版本。第一次保存后就会开始记录。</p>
        </div>
        <div class="rev-diff">
          <div v-if="revDiffBusy" class="rev-loading"><Loader2 :size="14" class="spin" /> 计算差异…</div>
          <template v-else-if="revDiff">
            <div class="diff-head">
              <span class="eyebrow">与上一版对比</span>
              <span class="diff-legend"><i class="add"></i>新增 <i class="del"></i>删除</span>
            </div>
            <pre class="diff"><code><span
              v-for="(row, i) in revDiff" :key="i" class="dl" :class="row.type"
            >{{ row.type === 'add' ? '+' : row.type === 'del' ? '-' : ' ' }} {{ row.text }}
</span></code></pre>
          </template>
          <div v-else class="rev-hint">选一个版本，看看它和上一版的差异。</div>
        </div>
      </div>
      <template #footer>
        <button class="btn btn-sm" :disabled="!revPick || restoring" @click="restoreRev">
          <Loader2 v-if="restoring" :size="13" class="spin" />
          {{ revPick ? `恢复 ${revPick.name}` : '恢复此版本' }}
        </button>
        <span class="spacer"></span>
        <button class="btn btn-sm btn-ghost" @click="revOpen = false">关闭</button>
      </template>
    </Modal>
  </div>
  <dialog ref="lightbox" class="lightbox" aria-label="图片预览" @keydown.left.prevent="stepPhoto(-1)" @keydown.right.prevent="stepPhoto(1)" @close="gallery = []">
    <template v-if="gallery[photo]">
      <div class="photo-tools">
        <button v-if="gallery.length > 1" @click="stepPhoto(-1)">上一张</button>
        <span>{{ photo + 1 }} / {{ gallery.length }}</span>
        <button v-if="gallery.length > 1" @click="stepPhoto(1)">下一张</button>
        <button aria-label="缩小" @click="changeZoom(-0.25)">−</button>
        <button title="重置缩放" @click="zoom = 1">{{ Math.round(zoom * 100) }}%</button>
        <button aria-label="放大" @click="changeZoom(0.25)">＋</button>
        <button autofocus @click="lightbox?.close()">关闭</button>
      </div>
      <div class="photo-stage" :key="photo" @click.self="lightbox?.close()" @wheel.ctrl.prevent="changeZoom($event.deltaY > 0 ? -0.25 : 0.25)">
        <img :src="gallery[photo].src" :alt="gallery[photo].alt" :style="{width: zoom*100+'%',height:zoom*100+'%'}" @click="zoom = zoom === 1 ? 2 : 1" />
      </div>
    </template>
  </dialog>
</template>

<style scoped>
.article :deep(.md-body img) { height:auto; max-width:100%; }
.article :deep(img), .shot { cursor: zoom-in; }
button.shot { border: 0; background: transparent; padding: 0; text-align: left; }
.lightbox { width:100vw; height:100dvh; max-width:none; max-height:none; margin:0; border:0; padding:0; color:white; background:rgba(12,18,26,.94); }
.lightbox[open] { display:flex; flex-direction:column; }
.photo-tools { display:flex; justify-content:center; align-items:center; gap:8px; padding:12px; flex-wrap:wrap; }
.photo-tools button { background:#344250; color:white; padding:7px 12px; border:0; border-radius:6px; cursor:pointer; }
.photo-tools button:hover { background:#536777; }
.photo-stage { flex:1; min-height:0; overflow:auto; display:flex; }
.photo-stage img { flex:none; margin:auto; max-width:none; max-height:none; object-fit:contain; cursor:zoom-in; }

.detail {
  display: grid; grid-template-columns: minmax(0, 1fr) 288px;
  gap: 56px; max-width: 1180px; margin: 0 auto;
  padding: 30px 36px 80px;
}
.article { min-width: 0; max-width: 760px; }
:global(.embedded .detail) { max-width: none; gap: 32px; }
:global(.embedded .article) { max-width: none; }

/* 面包屑 */
.crumb {
  display: flex; align-items: center; gap: 5px;
  font-size: var(--fs-sm); color: var(--text-tertiary); margin-bottom: 22px;
}
.crumb a { color: var(--text-secondary); }
.crumb a:hover { color: var(--accent); }

/* 头部 */
.head-meta { display: flex; align-items: center; gap: 9px; flex-wrap: wrap; }
.head-note { font-size: var(--fs-xs); color: var(--text-tertiary); }
.meta-dot { width: 3px; height: 3px; border-radius: 50%; background: var(--border-strong); }
.meta-line { display: inline-flex; align-items: center; gap: 4px; font-size: var(--fs-xs); color: var(--text-tertiary); }

.title {
  margin-top: 14px;
  font-size: clamp(24px, 3vw, 32px); line-height: 1.3;
  font-weight: 700; letter-spacing: -.025em; text-wrap: balance;
}
.head-tools {
  display: flex; align-items: center; gap: 8px; flex-wrap: wrap;
  margin-top: 18px; padding-bottom: 18px; border-bottom: 1px solid var(--border-strong);
}
.lang-switch { display: flex; align-items: center; gap: 6px; }
.lang-switch .eyebrow { margin-right: 2px; }
.lang-btn {
  height: 26px; padding: 0 9px; border: 1px solid var(--border);
  border-radius: var(--radius-xs); background: transparent;
  color: var(--text-secondary); font-size: var(--fs-sm); cursor: pointer;
}
.lang-btn:hover { border-color: var(--border-strong); color: var(--text); }
.lang-btn.on { background: var(--accent); border-color: var(--accent); color: #fff; }

/* 截图 */
.shots { display: flex; flex-wrap: wrap; gap: 12px; margin-top: 22px; }
.shot { display: flex; flex-direction: column; gap: 5px; max-width: 320px; }
.shot img {
  max-width: 100%; max-height: 220px; width: auto;
  border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--surface-sub);
}
.shot-cap { font-size: var(--fs-xs); color: var(--text-tertiary); }

/* 正文分节 */
.content { margin-top: 26px; }
.sec { padding: 4px 0 26px; scroll-margin-top: 24px; }
.sec + .sec { border-top: 1px solid var(--border); padding-top: 24px; }
.sec-head { display: flex; align-items: baseline; gap: 10px; margin-bottom: 10px; }
.sec-no {
  font-size: 11px; color: var(--accent); font-weight: 600;
  padding-top: 3px;
}
.sec-title { font-size: var(--fs-lg); font-weight: 650; letter-spacing: -.01em; }
.sec-kind { margin-left: auto; color: var(--text-tertiary); }
.sec .md-body { font-size: 15px; line-height: 1.85; }
.sec-intro .md-body { font-size: 15.5px; color: var(--text-secondary); line-height: 1.85; }
.kind-note { background: var(--surface-sub); border-left: 3px solid var(--warning); padding: 16px 18px 18px; margin: 4px 0 20px; border-radius: 0 var(--radius-sm) var(--radius-sm) 0; }
.kind-note.sec { border-top: 0; }
.kind-note .sec-no { color: var(--warning); }
.kind-steps .md-body ol { padding-left: 1.4em; }
.kind-steps .md-body ol > li { margin: .5em 0; padding-left: 4px; }
.kind-steps .md-body ol > li::marker { color: var(--accent); font-weight: 600; font-family: var(--font-mono); }
.kind-solution .md-body > ul > li::marker { color: var(--success); }

.no-body {
  margin-top: 26px; padding: 40px 24px; text-align: center;
  border: 1px dashed var(--border-strong); background: var(--surface-sub);
  color: var(--text-secondary);
}
.no-body .empty-title { margin-top: 10px; }
.no-body-actions { display: flex; gap: 8px; justify-content: center; margin-top: 16px; }

/* 反馈 */
.feedback {
  display: flex; align-items: center; justify-content: space-between; gap: 20px; flex-wrap: wrap;
  margin-top: 8px; padding: 18px 20px;
  border: 1px solid var(--border-strong); background: var(--surface);
}
.fb-q { display: flex; flex-direction: column; gap: 3px; }
.fb-title { font-size: var(--fs-md); font-weight: 600; }
.fb-sub { font-size: var(--fs-sm); color: var(--text-secondary); }
.fb-actions { display: flex; align-items: center; gap: 8px; }
.fb-btn {
  display: inline-flex; align-items: center; gap: 6px;
  height: 34px; padding: 0 14px; border: 1px solid var(--border-strong);
  border-radius: var(--radius-sm); background: var(--surface);
  color: var(--text-secondary); font-size: var(--fs-base); cursor: pointer;
  transition: all var(--dur) var(--ease);
}
.fb-btn:hover:not(:disabled) { border-color: var(--text-tertiary); color: var(--text); }
.fb-btn.on { border-color: var(--success); color: var(--success); background: var(--success-soft); }
.fb-btn:disabled { opacity: .55; cursor: default; }
.fb-thanks { display: inline-flex; align-items: center; gap: 4px; font-size: var(--fs-sm); color: var(--text-tertiary); }

/* 讨论 */
.talk { margin-top: 40px; padding-top: 26px; border-top: 1px solid var(--border-strong); }
.talk-head { display: flex; align-items: center; gap: 10px; margin-bottom: 14px; }
.talk-head .section-title { display: inline-flex; align-items: center; gap: 7px; }
.talk-new { display: flex; flex-direction: column; gap: 8px; margin-bottom: 18px; }
.talk-actions { display: flex; gap: 8px; }
.talk-list { display: flex; flex-direction: column; }
.talk-item { padding: 13px 0; border-top: 1px solid var(--border); }
.talk-item.resolved { opacity: .62; }
.talk-row { display: flex; align-items: flex-start; gap: 10px; }
.talk-state { width: 6px; height: 6px; border-radius: 50%; margin-top: 8px; flex: none; }
.talk-state.wait { background: var(--warning); }
.talk-state.ok { background: var(--success); }
.talk-main { flex: 1; min-width: 0; }
.talk-title { font-size: var(--fs-base); font-weight: 600; line-height: 1.5; }
.talk-meta { font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 2px; }
.talk-body { font-size: var(--fs-sm); color: var(--text-secondary); margin-top: 6px; white-space: pre-wrap; }
.reply {
  display: flex; gap: 6px; margin-top: 8px; padding: 7px 10px;
  background: var(--surface-sub); border-left: 2px solid var(--border-strong);
  font-size: var(--fs-sm); color: var(--text-secondary);
}
.reply b { color: var(--text); font-weight: 600; margin-right: 4px; }
.talk-tools { display: flex; gap: 4px; flex: none; }
.reply-box { display: flex; gap: 8px; margin-top: 8px; padding-left: 16px; }
.talk-empty { font-size: var(--fs-sm); color: var(--text-tertiary); padding: 14px 0; }

/* 右栏 */
.rail { position: sticky; top: 10px; align-self: start; display: flex; flex-direction: column; gap: 26px; }
.rail-head { margin-bottom: 8px; }
.toc-item {
  display: block; width: 100%; text-align: left;
  padding: 5px 0 5px 11px; border: 0; border-left: 1px solid var(--border);
  background: transparent; color: var(--text-secondary);
  font-size: var(--fs-sm); line-height: 1.5; cursor: pointer;
}
.toc-item:hover { color: var(--text); border-left-color: var(--border-strong); }
.toc-item.on { color: var(--accent); border-left-color: var(--accent); font-weight: 600; }

.rel-list { display: flex; flex-direction: column; }
.rel-item { padding: 8px 0; border-bottom: 1px solid var(--border); color: var(--text); }
.rel-item:hover .rel-q { color: var(--accent); }
.rel-q { display: block; font-size: var(--fs-sm); line-height: 1.55; font-weight: 500; }
.rel-meta { display: block; margin-top: 2px; font-size: 10.5px; color: var(--text-tertiary); }
.rail-empty { font-size: var(--fs-sm); color: var(--text-tertiary); }
.rail-more { display: inline-flex; align-items: center; gap: 3px; margin-top: 8px; font-size: var(--fs-xs); color: var(--text-tertiary); }
.rail-more:hover { color: var(--accent); }

.facts { margin: 0; display: flex; flex-direction: column; gap: 7px; }
.fact { display: flex; gap: 10px; font-size: var(--fs-sm); }
.fact dt { width: 42px; flex: none; color: var(--text-tertiary); }
.fact dd { margin: 0; color: var(--text-secondary); min-width: 0; }
.fact-tags { display: flex; flex-wrap: wrap; gap: 7px; }
.fact-tags a { color: var(--accent); font-size: var(--fs-xs); }

.print-btn {
  display: inline-flex; align-items: center; gap: 6px;
  border: 0; background: transparent; color: var(--text-tertiary);
  font-size: var(--fs-xs); cursor: pointer; padding: 0;
}
.print-btn:hover { color: var(--text); }

/* 版本弹窗 */
.rev-wrap { display: grid; grid-template-columns: 260px minmax(0, 1fr); gap: 0; min-height: 320px; }
.rev-list { border-right: 1px solid var(--border); padding-right: 14px; max-height: 52vh; overflow: auto; }
.rev-item {
  display: flex; gap: 10px; width: 100%; text-align: left;
  padding: 9px 8px; border: 0; border-radius: var(--radius-sm);
  background: transparent; cursor: pointer;
}
.rev-item:hover { background: var(--surface-hover); }
.rev-item.on { background: var(--accent-soft); }
.rev-no { font-size: var(--fs-sm); color: var(--accent); font-weight: 600; flex: none; width: 34px; }
.rev-info { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.rev-sum { font-size: var(--fs-sm); color: var(--text); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.rev-sub { font-size: 10.5px; color: var(--text-tertiary); }
.rev-diff { padding-left: 16px; min-width: 0; }
.diff-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 8px; }
.diff-legend { font-size: var(--fs-xs); color: var(--text-tertiary); display: inline-flex; align-items: center; gap: 5px; }
.diff-legend i { width: 9px; height: 9px; display: inline-block; border-radius: 2px; }
.diff-legend .add { background: var(--success-soft); border: 1px solid #BFE0CE; }
.diff-legend .del { background: var(--danger-soft); border: 1px solid #F3C7C2; }
.diff {
  margin: 0; max-height: 44vh; overflow: auto;
  background: var(--surface-sub); border: 1px solid var(--border);
  border-radius: var(--radius-sm); padding: 10px 0;
  font-family: var(--font-mono); font-size: 11.5px; line-height: 1.7;
}
.dl { display: block; padding: 0 12px; white-space: pre-wrap; word-break: break-word; }
.dl.add { background: var(--success-soft); }
.dl.del { background: var(--danger-soft); color: var(--text-secondary); }
.dl.same { color: var(--text-secondary); }
.rev-loading, .rev-hint, .rev-empty { display: flex; align-items: center; gap: 8px; padding: 20px 8px; font-size: var(--fs-sm); color: var(--text-tertiary); }

@media (max-width: 1080px) {
  .detail { grid-template-columns: 1fr; gap: 0; padding: 22px 20px 64px; }
  .rail { display: none; }
  .article { max-width: none; }
}
@media (max-width: 720px) {
  .title { font-size: 23px; }
  .sec .md-body { font-size: 14.5px; }
  .head-tools .btn span { display: none; }
  .feedback { flex-direction: column; align-items: flex-start; }
  .rev-wrap { grid-template-columns: 1fr; }
  .rev-list { border-right: 0; border-bottom: 1px solid var(--border); padding: 0 0 10px; max-height: 30vh; }
  .rev-diff { padding: 12px 0 0; }
}
@media print {
  .rail, .head-tools, .feedback, .talk, .crumb { display: none !important; }
  .detail { display: block; padding: 0; }
  .article { max-width: none; }
}
</style>

<style>
.article .md-body img[width]{
 display:inline-block!important;vertical-align:top!important;box-sizing:border-box!important;
 height:auto!important;margin:4px 0!important;max-width:100%!important;
 border:3px solid transparent;
}
.article .md-body p:has(>img[width]:only-child){display:contents}
.article .md-body p:has(>img[width]:only-child):not(:has(+p img[width]))::after{content:"";display:block}
</style>
