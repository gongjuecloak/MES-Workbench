<script setup lang="ts">
// 知识详情页：Wiki 的核心阅读界面。
// 顶部：面包屑 + 标题 + 元信息 + 页面标签（阅读 / 讨论 / 历史 / 编辑）
// 正文：Markdown 渲染 + 右侧自动目录 + 底部页面信息与相关知识
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  BookOpen, MessageSquare, History, Pencil, Languages, ArrowLeft, Plus, Send,
  CheckCircle2, AlertTriangle, ChevronRight, Tag, Clock, Trash2, FileClock, Link2,
} from 'lucide-vue-next'
import { useWorkbenchStore } from '@/stores/workbench'
import { useAuthStore } from '@/stores/auth'
import { api } from '@/services/api/client'
import { renderMarkdown } from '@/services/markdown'
import { toast } from '@/components/ui/toast'
import { lineDiff, diffStat, type DiffRow } from '@/utils/diff'

interface TocItem { id: string; text: string; level: number }
interface Revision {
  name: string; at: string; actor?: string; role?: string; lang: string
  bytes: number; first: boolean; current?: boolean
}
interface Reply { id: number; content: string; createdBy: string; createdAt: string }
interface Talk {
  id: number; itemId: string; lang: string; title: string; content: string
  status: string; createdBy: string; createdAt: string; updatedAt: string
  replies?: Reply[]
}

const route = useRoute()
const router = useRouter()
const wb = useWorkbenchStore()
const auth = useAuthStore()

const id = computed(() => String(route.params.id || ''))
const item = computed(() => wb.items.find(i => i.id === id.value) || null)

const lang = ref('')
const tab = ref<'read' | 'talk' | 'history'>('read')

watch([() => route.query.lang, () => route.query.tab], () => {
  lang.value = String(route.query.lang || wb.master)
  const t = String(route.query.tab || 'read')
  tab.value = (t === 'talk' || t === 'history') ? t : 'read'
}, { immediate: true })

watch(item, (it) => {
  if (it && !it.translations[lang.value]) lang.value = wb.master
}, { immediate: true })

const tr = computed(() => (item.value ? item.value.translations[lang.value] : undefined))
const status = computed(() => (tr.value?.status || 'draft').toLowerCase())
const hasContent = computed(() => !!(tr.value?.q?.trim() || tr.value?.a?.trim()))

const bodyHtml = computed(() => renderMarkdown(tr.value?.a || ''))
const talkCount = ref(0)
const revCount = ref(0)

// ---------- 目录 ----------
const toc = ref<TocItem[]>([])
const activeId = ref('')

function buildToc() {
  const root = document.getElementById('wiki-body')
  if (!root) { toc.value = []; return }
  const nodes = Array.from(root.querySelectorAll('h2, h3, h4')) as HTMLElement[]
  const list: TocItem[] = []
  nodes.forEach((el, i) => {
    if (!el.id) {
      const base = (el.textContent || `section-${i}`).trim().toLowerCase()
        .replace(/[^\w\u4e00-\u9fa5]+/g, '-').replace(/^-+|-+$/g, '') || `section-${i}`
      el.id = `${base}-${i}`
    }
    list.push({ id: el.id, text: (el.textContent || '').trim(), level: Number(el.tagName.slice(1)) })
  })
  toc.value = list
}

function jumpTo(hid: string) {
  const el = document.getElementById(hid)
  if (!el) return
  const top = el.getBoundingClientRect().top + window.scrollY - 80
  window.scrollTo({ top, behavior: 'smooth' })
  activeId.value = hid
}

function onScroll() {
  if (!toc.value.length) return
  const y = window.scrollY + 120
  let cur = toc.value[0]?.id || ''
  for (const h of toc.value) {
    const el = document.getElementById(h.id)
    if (el && el.offsetTop <= y) cur = h.id
  }
  activeId.value = cur
}

watch([bodyHtml, lang], async () => {
  await nextTick()
  buildToc()
})

onMounted(async () => {
  window.addEventListener('scroll', onScroll, { passive: true })
  wb.visit(id.value)
  await nextTick()
  buildToc()
  loadTalks()
  loadRelations()
  if (route.query.tab === 'history') loadRevisions()
})
onBeforeUnmount(() => window.removeEventListener('scroll', onScroll))

// ---------- 语言 ----------
const langList = computed(() => wb.languages.map(l => ({
  ...l,
  state: item.value?.translations[l.code],
})))

function switchLang(code: string) {
  if (code === lang.value) return
  router.replace({ query: { ...route.query, lang: code } })
}

function langState(code: string) {
  const t = item.value?.translations[code]
  if (!t || (!t.q.trim() && !t.a.trim())) return 'missing'
  const s = (t.status || '').toLowerCase()
  if (s === 'synced') return 'done'
  if (s === 'review') return 'review'
  return 'draft'
}

// ---------- 页面标签 ----------
function goTab(t: 'read' | 'talk' | 'history') {
  router.replace({ query: { ...route.query, tab: t } })
  if (t === 'talk') loadTalks()
  if (t === 'history') loadRevisions()
}

const editUrl = computed(() => ({
  path: '/content/editor',
  query: { id: id.value, lang: lang.value },
}))

// ---------- 历史版本 ----------
const revisions = ref<Revision[]>([])
const revLoading = ref(false)
const selected = ref<{ name: string; at: string; actor?: string; lang: string; before: string; after: string; current?: boolean } | null>(null)
const diffRows = computed<DiffRow[]>(() => selected.value ? lineDiff(selected.value.before, selected.value.after) : [])
const diffInfo = computed(() => diffStat(diffRows.value))

async function loadRevisions() {
  if (!item.value) return
  revLoading.value = true
  try {
    const r = await api.get<{ items: Revision[]; total: number }>(
      `/api/revisions?id=${encodeURIComponent(id.value)}&limit=100`, true)
    revisions.value = r.items || []
    revCount.value = r.total || r.items.length
    const want = String(route.query.rev || '')
    if (want) {
      const hit = revisions.value.find(x => x.name === want)
      if (hit) openRevision(hit)
      else toast('这个版本里没有该知识', 'warning')
      return
    }
    // 从「最近更改」点「差异」过来时只带时间，这里取时间最接近的版本
    const wantAt = String(route.query.revAt || '')
    if (!wantAt) return
    const target = new Date(wantAt).getTime()
    if (isNaN(target)) return
    let best: Revision | null = null
    let bestDiff = Infinity
    for (const rev of revisions.value) {
      const t = new Date(rev.at.replace(' ', 'T')).getTime()
      if (isNaN(t)) continue
      const d = Math.abs(t - target)
      if (d < bestDiff) { bestDiff = d; best = rev }
    }
    if (best && bestDiff < 12 * 3600 * 1000) openRevision(best)
  } catch (e) {
    toast('版本列表加载失败：' + (e as Error).message, 'error')
  } finally {
    revLoading.value = false
  }
}

const restoring = ref(false)
async function restoreSelected() {
  const r = selected.value
  if (!r || r.name === 'current') return
  if (!confirm(`把 ${r.at} 的${wb.langName(r.lang)}正文恢复为新的当前版本？\n原历史不会被删除，恢复本身也会生成一条新版本。`)) return
  restoring.value = true
  try {
    await api.post('/api/revisions/restore', {
      itemId: id.value, lang: r.lang, version: Number(String(r.name).replace(/^v/, '')),
    })
    await wb.load()
    toast('已恢复，并生成了新的历史版本', 'success')
    await loadRevisions()
    selected.value = null
  } catch (e: any) {
    toast(e?.message || '恢复失败', 'error')
  } finally {
    restoring.value = false
  }
}

async function openRevision(r: Revision) {
  try {
    const d = await api.get<{
      name: string; at: string; actor?: string; lang: string; before: string; after: string
    }>(`/api/revisions/diff?id=${encodeURIComponent(id.value)}&name=${encodeURIComponent(r.name)}&lang=${encodeURIComponent(r.lang)}`, true)
    selected.value = d
    await nextTick()
    document.getElementById('rev-diff')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  } catch (e) {
    toast('差异加载失败：' + (e as Error).message, 'error')
  }
}

// ---------- 讨论 ----------
const talks = ref<Talk[]>([])
const talkLoading = ref(false)
const newTitle = ref('')
const newBody = ref('')
const posting = ref(false)
const replyDraft = ref<Record<number, string>>({})

async function loadTalks() {
  if (!item.value) return
  talkLoading.value = true
  try {
    const r = await api.get<{ items: Talk[]; open: number; resolved: number }>(
      `/api/discussions?item=${encodeURIComponent(id.value)}`, true)
    talks.value = r.items || []
    talkCount.value = r.open || 0
  } catch (e) {
    toast('讨论加载失败：' + (e as Error).message, 'error')
  } finally {
    talkLoading.value = false
  }
}

async function createTalk() {
  if (!newTitle.value.trim()) { toast('请填写讨论标题', 'warning'); return }
  posting.value = true
  try {
    await api.post('/api/discussions', {
      itemId: id.value, lang: lang.value,
      title: newTitle.value.trim(), content: newBody.value.trim(),
    })
    newTitle.value = ''; newBody.value = ''
    await loadTalks()
    toast('讨论已发布', 'success')
  } catch (e) {
    toast('发布失败：' + (e as Error).message, 'error')
  } finally {
    posting.value = false
  }
}

async function reply(t: Talk) {
  const text = (replyDraft.value[t.id] || '').trim()
  if (!text) return
  try {
    await api.post('/api/discussions/reply', { id: t.id, content: text })
    replyDraft.value[t.id] = ''
    await loadTalks()
  } catch (e) {
    toast('回复失败：' + (e as Error).message, 'error')
  }
}

async function toggleResolved(t: Talk) {
  try {
    await api.post('/api/discussions/status', { id: t.id, status: t.status === 'resolved' ? 'open' : 'resolved' })
    await loadTalks()
  } catch (e) {
    toast((e as Error).message, 'error')
  }
}

async function removeTalk(t: Talk) {
  if (!confirm(`删除讨论「${t.title}」？回复会一起删除。`)) return
  try {
    await api.post('/api/discussions/delete', { id: t.id })
    await loadTalks()
    toast('已删除', 'success')
  } catch (e) {
    toast((e as Error).message, 'error')
  }
}

// ---------- 相关知识 / 页面信息 ----------
// 显式关联（SQLite item_relations）优先；没有维护过关联时，退回「同分类」推荐。
interface Relation { fromId: string; toId: string; kind: string; createdBy?: string; createdAt?: string }
const relations = ref<Relation[]>([])
const relPick = ref('')
const relBusy = ref(false)
const explicitIds = computed(() => {
  if (!item.value) return [] as string[]
  return relations.value
    .map(r => (r.fromId === item.value!.id ? r.toId : r.fromId))
    .filter(x => x && x !== item.value!.id)
})
const related = computed(() => {
  if (!item.value) return []
  if (explicitIds.value.length) {
    return explicitIds.value
      .map(rid => wb.items.find(i => i.id === rid))
      .filter((x): x is NonNullable<typeof x> => !!x)
      .slice(0, 8)
  }
  return wb.items
    .filter(i => i.id !== item.value!.id && i.category === item.value!.category)
    .slice(0, 6)
})
const relOptions = computed(() => wb.items.filter(i => i.id !== item.value?.id && !explicitIds.value.includes(i.id)))
async function loadRelations() {
  try {
    const r = await api.get<{ items: Relation[] }>(`/api/relations?item=${encodeURIComponent(id.value)}`, true)
    relations.value = r.items || []
  } catch { relations.value = [] }
}
async function addRelation() {
  if (!relPick.value || !item.value) return
  relBusy.value = true
  try {
    await api.post('/api/relations', { itemId: item.value.id, toId: relPick.value, action: 'add' })
    relPick.value = ''
    await loadRelations()
    toast('已建立关联', 'success')
  } catch (e) { toast((e as Error).message, 'error') } finally { relBusy.value = false }
}
async function removeRelation(toId: string) {
  if (!item.value) return
  try {
    await api.post('/api/relations', { itemId: item.value.id, toId, action: 'remove' })
    await loadRelations()
    toast('已取消关联', 'success')
  } catch (e) { toast((e as Error).message, 'error') }
}

const wordCount = computed(() => {
  const s = (tr.value?.a || '').replace(/[#>*`\-_[\]()!]/g, '')
  return s.replace(/\s/g, '').length
})

const statusText = computed(() => ({
  draft: '草稿', review: '待审核', synced: '已发布', archived: '已归档',
}[status.value] || '草稿'))

function fmtTime(s?: string) {
  if (!s) return '—'
  return s.replace('T', ' ').replace(/\.\d+Z?$/, '').replace('Z', '').slice(0, 16)
}
</script>

<template>
  <div v-if="!item" class="wiki-miss">
    <div class="empty">
      <AlertTriangle :size="26" />
      <div class="empty-title">没有找到这条知识</div>
      <div class="empty-desc">它可能已被删除或移动到回收站。</div>
      <button class="btn" style="margin-top:14px" @click="router.push('/knowledge')">返回全部知识</button>
    </div>
  </div>

  <div v-else class="wiki">
    <div class="wiki-crumb">
      <router-link to="/">首页</router-link>
      <ChevronRight :size="13" />
      <router-link :to="{ path: '/knowledge', query: { cat: item.category } }">{{ item.category || '未分类' }}</router-link>
      <ChevronRight :size="13" />
      <span class="cur">{{ tr?.q || '未命名知识' }}</span>
    </div>

    <header class="wiki-head">
      <h1>{{ tr?.q || '未命名知识' }}</h1>
      <div class="wiki-meta">
        <router-link class="meta-cat" :to="{ path: '/knowledge', query: { cat: item.category } }">
          {{ item.category || '未分类' }}
        </router-link>
        <span class="meta-dot"></span>
        <span>{{ fmtTime(item.updatedAt) }}</span>
        <span class="meta-dot"></span>
        <span>{{ wb.langName(lang) }}</span>
        <span class="meta-dot"></span>
        <span class="st" :class="status">{{ statusText }}</span>
        <span v-for="t in item.tags" :key="t" class="meta-tag">#{{ t }}</span>
      </div>

      <div class="wiki-tabs">
        <button :class="{ on: tab === 'read' }" @click="goTab('read')"><BookOpen :size="14" /> 阅读</button>
        <button :class="{ on: tab === 'talk' }" @click="goTab('talk')">
          <MessageSquare :size="14" /> 讨论
          <span v-if="talkCount" class="tab-count">{{ talkCount }}</span>
        </button>
        <button :class="{ on: tab === 'history' }" @click="goTab('history')"><History :size="14" /> 历史</button>
        <span class="tabs-spacer"></span>
        <router-link v-if="auth.canEdit" class="tab-action" :to="editUrl"><Pencil :size="14" /> 编辑</router-link>
      </div>
    </header>

    <!-- 阅读 -->
    <div v-if="tab === 'read'" class="wiki-body-wrap" :class="{ 'has-toc': toc.length > 2 }">
      <article class="wiki-body">
        <div v-if="!hasContent" class="untranslated">
          <AlertTriangle :size="18" />
          <div>
            <b>{{ wb.langName(lang) }} 版本还没有内容</b>
            <p>这条知识目前只有其它语种的版本。你可以直接创建该语种译文，原文不受影响。</p>
          </div>
          <router-link v-if="auth.canEdit" class="btn btn-sm btn-primary" :to="editUrl">开始翻译</router-link>
        </div>

        <div v-else id="wiki-body" class="md-body" v-html="bodyHtml"></div>

        <footer class="wiki-foot">
          <div class="foot-block">
            <span class="foot-label">分类</span>
            <router-link class="chip" :to="{ path: '/knowledge', query: { cat: item.category } }">{{ item.category || '未分类' }}</router-link>
            <span class="foot-label" style="margin-left:16px">标签</span>
            <template v-if="item.tags.length">
              <router-link v-for="t in item.tags" :key="t" class="chip" :to="{ path: '/knowledge', query: { tag: t } }">#{{ t }}</router-link>
            </template>
            <span v-else class="muted">未设置标签</span>
          </div>

          <div class="foot-block">
            <span class="foot-label"><Languages :size="13" /> 语言版本</span>
            <button v-for="l in langList" :key="l.code" class="chip lang"
              :class="{ on: l.code === lang, [langState(l.code)]: true }" @click="switchLang(l.code)">
              {{ l.name }}
              <span class="lang-dot"></span>
            </button>
          </div>

          <div class="foot-block">
            <span class="foot-label"><Link2 :size="13" /> 相关知识</span>
            <template v-if="related.length">
              <span v-for="r in related" :key="r.id" class="rel-chip">
                <router-link class="rel" :to="`/wiki/${r.id}`">{{ wb.titleOf(r, lang) }}</router-link>
                <button v-if="auth.canEdit && explicitIds.includes(r.id)" class="rel-x" title="取消关联"
                  @click="removeRelation(r.id)">×</button>
              </span>
            </template>
            <span v-else class="muted">同分类下暂无其它知识</span>
            <span v-if="auth.canEdit" class="rel-add">
              <select v-model="relPick" class="select rel-select">
                <option value="">关联到其它知识…</option>
                <option v-for="i in relOptions" :key="i.id" :value="i.id">{{ wb.titleOf(i, lang) }}</option>
              </select>
              <button class="mini" :disabled="!relPick || relBusy" @click="addRelation">关联</button>
            </span>
          </div>

          <div class="page-info">
            <span>最后更新 {{ fmtTime(item.updatedAt) }}</span>
            <span>{{ wordCount }} 字</span>
            <span>{{ revCount || '—' }} 个历史版本</span>
            <span class="pid">{{ item.id }}</span>
          </div>
        </footer>
      </article>

      <aside v-if="toc.length > 2" class="wiki-toc">
        <div class="toc-title">本页目录</div>
        <nav>
          <button v-for="h in toc" :key="h.id" :class="['toc-item', `lv${h.level}`, { on: activeId === h.id }]"
            @click="jumpTo(h.id)">{{ h.text }}</button>
        </nav>
      </aside>
    </div>

    <!-- 讨论 -->
    <div v-else-if="tab === 'talk'" class="wiki-talk">
      <div class="talk-form card">
        <div class="talk-form-title"><Plus :size="15" /> 发起新讨论</div>
        <input v-model="newTitle" class="input" placeholder="讨论主题，例如：第三步的截图看不清" maxlength="120" />
        <textarea v-model="newBody" class="textarea" rows="3" placeholder="补充说明（可选）"></textarea>
        <div class="talk-form-foot">
          <span class="hint">讨论用于讨论这条知识本身，不会改动正文。</span>
          <button class="btn btn-primary btn-sm" :disabled="posting || !auth.canEdit" @click="createTalk">
            <Send :size="14" /> {{ posting ? '发布中…' : '发布讨论' }}
          </button>
        </div>
      </div>

      <div v-if="talkLoading" class="muted" style="padding:14px">加载讨论…</div>
      <div v-else-if="!talks.length" class="empty" style="padding:30px 0">
        <MessageSquare :size="22" />
        <div class="empty-title">还没有讨论</div>
        <div class="empty-desc">发现内容有疑问时，可以先在这里发起讨论，而不是直接改正文。</div>
      </div>

      <div v-for="t in talks" :key="t.id" class="talk card" :class="{ resolved: t.status === 'resolved' }">
        <div class="talk-head">
          <span class="talk-status" :class="t.status">{{ t.status === 'resolved' ? '已解决' : '讨论中' }}</span>
          <b>{{ t.title }}</b>
          <span class="talk-meta">{{ t.createdBy }} · {{ fmtTime(t.createdAt) }}</span>
          <span class="talk-actions">
            <button v-if="auth.canEdit" class="mini" @click="toggleResolved(t)">
              <CheckCircle2 :size="13" /> {{ t.status === 'resolved' ? '重新打开' : '标记已解决' }}
            </button>
            <button v-if="auth.isAdmin || t.createdBy === auth.me?.name" class="mini danger" @click="removeTalk(t)">
              <Trash2 :size="13" />
            </button>
          </span>
        </div>
        <p v-if="t.content" class="talk-content">{{ t.content }}</p>
        <div v-for="r in t.replies" :key="r.id" class="reply">
          <span class="reply-by">{{ r.createdBy }}</span>
          <span class="reply-at">{{ fmtTime(r.createdAt) }}</span>
          <p>{{ r.content }}</p>
        </div>
        <div v-if="auth.canEdit" class="reply-form">
          <input v-model="replyDraft[t.id]" class="input" placeholder="回复…" @keydown.enter="reply(t)" />
          <button class="btn btn-sm" @click="reply(t)">回复</button>
        </div>
      </div>
    </div>

    <!-- 历史 -->
    <div v-else class="wiki-history">
      <div class="hist-note">
        <FileClock :size="14" />
        版本来自每次保存后的快照；「当前」是最新正文。点任意版本查看与上一版的行级差异。
      </div>

      <div v-if="revLoading" class="muted" style="padding:14px">加载版本…</div>
      <div v-else-if="!revisions.length" class="empty" style="padding:30px 0">
        <History :size="22" />
        <div class="empty-title">还没有版本记录</div>
        <div class="empty-desc">这条知识保存后才会产生第一个版本。</div>
      </div>

      <div class="hist-list">
        <button v-for="r in revisions" :key="r.name + r.lang" class="hist-item"
          :class="{ on: selected?.name === r.name && selected?.lang === r.lang }" @click="openRevision(r)">
          <span class="hist-time">{{ r.at }}</span>
          <span class="hist-lang">{{ wb.langName(r.lang) }}</span>
          <span class="hist-actor">{{ r.actor || '—' }}</span>
          <span class="hist-size">{{ r.bytes }} B</span>
          <span v-if="r.first" class="hist-badge first">首次收录</span>
          <span v-if="r.current" class="hist-badge cur">当前</span>
          <ChevronRight :size="14" class="hist-arrow" />
        </button>
      </div>

      <section v-if="selected" id="rev-diff" class="diff-box">
        <header class="diff-head">
          <b>{{ selected.at }} · {{ wb.langName(selected.lang) }}</b>
          <span class="muted">{{ selected.actor || '未知操作人' }}</span>
          <span class="diff-stat"><i class="add">+{{ diffInfo.add }}</i><i class="del">−{{ diffInfo.del }}</i></span>
          <button v-if="auth.canEdit && !selected.current" class="btn btn-sm" :disabled="restoring" @click="restoreSelected">
            {{ restoring ? '恢复中…' : '恢复此版本' }}
          </button>
          <router-link class="btn btn-sm" :to="`/wiki/${id}?lang=${selected.lang}&tab=read`">查看该语言当前版本</router-link>
        </header>
        <div class="diff-rows">
          <div v-for="(row, i) in diffRows" :key="i" class="diff-row" :class="row.type">
            <span class="ln">{{ row.type === 'add' ? row.afterLine : row.beforeLine }}</span>
            <span class="sign">{{ row.type === 'add' ? '+' : row.type === 'del' ? '−' : ' ' }}</span>
            <code>{{ row.text || ' ' }}</code>
          </div>
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.wiki { max-width: 1000px; margin: 0 auto; padding: 20px 32px 48px; }
.wiki-miss { padding: 60px 0; }

/* 面包屑 */
.wiki-crumb { display: flex; align-items: center; gap: 6px; font-size: var(--fs-sm); color: var(--text-tertiary); padding: 6px 0 12px; flex-wrap: wrap; }
.wiki-crumb a { color: var(--text-secondary); text-decoration: none; }
.wiki-crumb a:hover { color: var(--accent); }
.wiki-crumb .cur { color: var(--text-tertiary); max-width: 320px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

/* 头部 */
.wiki-head { border-bottom: 1px solid var(--border); padding-bottom: 0; margin-bottom: 20px; }
.wiki-head h1 { font-size: 27px; line-height: 1.35; margin: 0 0 10px; font-weight: 600; letter-spacing: -.2px; }
.wiki-meta { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; font-size: var(--fs-sm); color: var(--text-tertiary); }
.meta-cat { color: var(--accent); text-decoration: none; }
.meta-cat:hover { text-decoration: underline; }
.meta-dot { width: 3px; height: 3px; border-radius: 50%; background: var(--border-strong); }
.meta-tag { color: var(--text-secondary); background: var(--surface-hover); border-radius: var(--radius-sm); padding: 1px 7px; font-size: 11.5px; }
.st { font-weight: 500; }
.st.synced { color: var(--success); }
.st.review { color: var(--warning); }
.st.draft { color: var(--text-secondary); }

/* 页面标签 */
.wiki-tabs { display: flex; align-items: center; gap: 2px; margin-top: 14px; }
.wiki-tabs button, .tab-action {
  display: inline-flex; align-items: center; gap: 6px; height: 34px; padding: 0 12px;
  border: 0; background: transparent; color: var(--text-secondary); font-size: var(--fs-sm);
  cursor: pointer; border-bottom: 2px solid transparent; text-decoration: none;
}
.wiki-tabs button:hover, .tab-action:hover { color: var(--text); background: var(--surface-sub); }
.wiki-tabs button.on { color: var(--accent); border-bottom-color: var(--accent); font-weight: 500; }
.tabs-spacer { flex: 1; }
.tab-count { background: var(--accent-soft); color: var(--accent); border-radius: 99px; padding: 0 6px; font-size: 11px; min-width: 17px; text-align: center; }

/* 阅读布局 */
.wiki-body-wrap { display: block; }
.wiki-body-wrap.has-toc { display: grid; grid-template-columns: minmax(0, 1fr) 210px; gap: 36px; align-items: start; }
.wiki-body { min-width: 0; max-width: 840px; }
.wiki-body-wrap.has-toc .wiki-body { max-width: none; }
.wiki-body .md-body { font-size: 15.5px; line-height: 1.85; }
.wiki-body :deep(.md-body h2) { margin-top: 1.5em; padding-bottom: 6px; border-bottom: 1px solid var(--border); scroll-margin-top: 80px; }
.wiki-body :deep(.md-body h3) { margin-top: 1.3em; scroll-margin-top: 80px; }

/* 未翻译 */
.untranslated { display: flex; gap: 12px; align-items: flex-start; padding: 16px; border: 1px solid var(--warning); background: var(--warning-soft); border-radius: var(--radius); color: var(--warning); margin-bottom: 16px; }
.untranslated b { color: var(--text); display: block; margin-bottom: 2px; }
.untranslated p { margin: 0; font-size: var(--fs-sm); color: var(--text-secondary); }
.untranslated .btn { margin-left: auto; flex: none; }

/* 底部信息 */
.wiki-foot { margin-top: 34px; padding-top: 18px; border-top: 1px solid var(--border); display: flex; flex-direction: column; gap: 12px; }
.foot-block { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; font-size: var(--fs-sm); }
.foot-label { display: inline-flex; align-items: center; gap: 4px; color: var(--text-tertiary); font-size: var(--fs-xs); }
.chip { display: inline-flex; align-items: center; gap: 5px; height: 24px; padding: 0 10px; border: 1px solid var(--border); border-radius: 99px; background: var(--surface); color: var(--text-secondary); font-size: 12px; text-decoration: none; cursor: pointer; }
.chip:hover { border-color: var(--accent-border); color: var(--accent); }
.chip.lang .lang-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--border-strong); }
.chip.lang.on { border-color: var(--accent); color: var(--accent); background: var(--accent-soft); }
.chip.lang.done .lang-dot { background: var(--success); }
.chip.lang.review .lang-dot { background: var(--warning); }
.chip.lang.missing .lang-dot { background: var(--border-strong); }
.rel { font-size: var(--fs-sm); color: var(--accent); text-decoration: none; }
.rel:hover { text-decoration: underline; }
.rel-chip { display: inline-flex; align-items: center; gap: 4px; margin: 0 10px 6px 0; }
.rel-x { border: 0; background: none; color: var(--text-3); cursor: pointer; font-size: 14px; line-height: 1; padding: 0 2px; }
.rel-x:hover { color: var(--danger, #dc2626); }
.rel-add { display: inline-flex; align-items: center; gap: 6px; margin-top: 6px; }
.rel-select { width: auto; max-width: 260px; height: 28px; font-size: 12px; }
.rel-chip { display: inline-flex; align-items: center; gap: 4px; margin: 0 10px 6px 0; }
.rel-x { border: 0; background: none; color: var(--text-3); cursor: pointer; font-size: 14px; line-height: 1; padding: 0 2px; }
.rel-x:hover { color: var(--danger, #dc2626); }
.rel-add { display: inline-flex; align-items: center; gap: 6px; margin-top: 6px; }
.rel-select { width: auto; max-width: 260px; height: 28px; font-size: 12px; }
.muted { color: var(--text-tertiary); font-size: var(--fs-sm); }
.page-info { display: flex; gap: 16px; flex-wrap: wrap; font-size: var(--fs-xs); color: var(--text-tertiary); border-top: 1px dashed var(--border); padding-top: 10px; }
.page-info .pid { font-family: var(--font-mono); }

/* 目录 */
.wiki-toc { position: sticky; top: 76px; border-left: 1px solid var(--border); padding-left: 16px; max-height: calc(100vh - 110px); overflow-y: auto; }
.toc-title { font-size: var(--fs-xs); color: var(--text-tertiary); letter-spacing: .5px; margin-bottom: 8px; }
.wiki-toc nav { display: flex; flex-direction: column; gap: 1px; }
.toc-item { text-align: left; border: 0; background: transparent; color: var(--text-secondary); font-size: 12.5px; padding: 4px 8px; border-radius: var(--radius-sm); cursor: pointer; line-height: 1.45; }
.toc-item:hover { background: var(--surface-hover); color: var(--text); }
.toc-item.on { color: var(--accent); background: var(--accent-soft); font-weight: 500; }
.toc-item.lv3 { padding-left: 18px; font-size: 12px; }
.toc-item.lv4 { padding-left: 28px; font-size: 12px; color: var(--text-tertiary); }

/* 讨论 */
.wiki-talk { display: flex; flex-direction: column; gap: 12px; max-width: 880px; }
.talk-form { padding: 14px; display: flex; flex-direction: column; gap: 10px; }
.talk-form-title { display: flex; align-items: center; gap: 6px; font-weight: 500; font-size: var(--fs-md); }
.talk-form-foot { display: flex; align-items: center; gap: 12px; }
.talk-form-foot .hint { flex: 1; color: var(--text-tertiary); font-size: var(--fs-xs); }
.talk { padding: 14px; }
.talk.resolved { opacity: .78; }
.talk-head { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.talk-head b { font-size: var(--fs-md); }
.talk-status { font-size: 11px; padding: 1px 7px; border-radius: 99px; background: var(--accent-soft); color: var(--accent); }
.talk-status.resolved { background: var(--success-soft); color: var(--success); }
.talk-meta { font-size: var(--fs-xs); color: var(--text-tertiary); }
.talk-actions { margin-left: auto; display: flex; gap: 6px; }
.mini { display: inline-flex; align-items: center; gap: 4px; height: 26px; padding: 0 8px; border: 1px solid var(--border); background: var(--surface); border-radius: var(--radius-sm); font-size: 12px; color: var(--text-secondary); cursor: pointer; }
.mini:hover { border-color: var(--accent-border); color: var(--accent); }
.mini.danger:hover { border-color: var(--danger); color: var(--danger); }
.talk-content { margin: 10px 0 4px; font-size: var(--fs-base); color: var(--text); line-height: 1.7; white-space: pre-wrap; }
.reply { margin-top: 10px; padding: 10px 12px; background: var(--surface-sub); border-radius: var(--radius); border-left: 2px solid var(--border-strong); }
.reply-by { font-size: var(--fs-xs); font-weight: 500; color: var(--text-secondary); }
.reply-at { font-size: 11px; color: var(--text-tertiary); margin-left: 8px; }
.reply p { margin: 4px 0 0; font-size: var(--fs-sm); white-space: pre-wrap; }
.reply-form { display: flex; gap: 8px; margin-top: 10px; }

/* 历史 */
.wiki-history { display: flex; flex-direction: column; gap: 12px; max-width: 920px; }
.hist-note { display: flex; align-items: center; gap: 6px; font-size: var(--fs-xs); color: var(--text-tertiary); }
.hist-list { border: 1px solid var(--border); border-radius: var(--radius); overflow: hidden; }
.hist-item { display: flex; align-items: center; gap: 12px; width: 100%; padding: 9px 12px; border: 0; border-bottom: 1px solid var(--border); background: var(--surface); font-size: var(--fs-sm); color: var(--text-secondary); cursor: pointer; text-align: left; }
.hist-item:last-child { border-bottom: 0; }
.hist-item:hover { background: var(--surface-hover); }
.hist-item.on { background: var(--accent-soft); }
.hist-time { font-variant-numeric: tabular-nums; color: var(--text); width: 148px; flex: none; }
.hist-lang { width: 60px; flex: none; }
.hist-actor { width: 90px; flex: none; color: var(--text-secondary); }
.hist-size { width: 66px; flex: none; color: var(--text-tertiary); font-variant-numeric: tabular-nums; }
.hist-badge { font-size: 11px; padding: 0 7px; border-radius: 99px; background: var(--surface-hover); color: var(--text-secondary); }
.hist-badge.first { background: var(--accent-soft); color: var(--accent); }
.hist-badge.cur { background: var(--success-soft); color: var(--success); }
.hist-arrow { margin-left: auto; color: var(--text-tertiary); }

.diff-box { border: 1px solid var(--border); border-radius: var(--radius); overflow: hidden; }
.diff-head { display: flex; align-items: center; gap: 10px; padding: 10px 12px; background: var(--surface-sub); border-bottom: 1px solid var(--border); font-size: var(--fs-sm); flex-wrap: wrap; }
.diff-head .btn { margin-left: auto; }
.diff-stat { display: flex; gap: 8px; font-family: var(--font-mono); font-size: 12px; }
.diff-stat .add { color: var(--success); font-style: normal; }
.diff-stat .del { color: var(--danger); font-style: normal; }
.diff-rows { max-height: 520px; overflow: auto; font-family: var(--font-mono); font-size: 12.5px; line-height: 1.6; background: var(--surface); }
.diff-row { display: flex; gap: 8px; padding: 1px 10px; white-space: pre-wrap; word-break: break-word; }
.diff-row .ln { width: 38px; flex: none; text-align: right; color: var(--text-tertiary); user-select: none; }
.diff-row .sign { width: 10px; flex: none; color: var(--text-tertiary); }
.diff-row.add { background: var(--success-soft); }
.diff-row.add .sign { color: var(--success); }
.diff-row.del { background: var(--danger-soft); }
.diff-row.del .sign { color: var(--danger); }
.diff-row code { white-space: pre-wrap; word-break: break-word; }

@media (max-width: 1024px) {
  .wiki-body-wrap.has-toc { grid-template-columns: 1fr; }
  .wiki-toc { display: none; }
}
@media (max-width: 640px) {
  .wiki { padding: 12px 14px 36px; }
  .wiki-head h1 { font-size: 21px; }
  .wiki-tabs { overflow-x: auto; }
  .hist-time { width: 118px; }
  .hist-actor, .hist-size { display: none; }
  .talk-form-foot { flex-direction: column; align-items: stretch; }
}
</style>
