<script setup lang="ts">
// 新建知识：独立创建流程（不再往列表里插一张编辑卡片）。
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { AlertTriangle, Save, ArrowLeft } from 'lucide-vue-next'
import { useWorkbenchStore } from '@/stores/workbench'
import { toast } from '@/components/ui/toast'

const router = useRouter()
const wb = useWorkbenchStore()

const title = ref('')
const category = ref(wb.categories[0] || '未分类')
const tags = ref('')
const body = ref('')
const publish = ref(false)
const saving = ref(false)

const dup = computed(() => {
  const t = title.value.trim()
  if (t.length < 4) return null
  return wb.items.find(i => wb.titleOf(i).replace(/\s/g, '').includes(t.replace(/\s/g, ''))) || null
})

async function submit() {
  const q = title.value.trim()
  if (!q) { toast('请填写知识标题', 'warning'); return }
  saving.value = true
  try {
    const it = wb.createItem(category.value)
    it.tags = tags.value.split(/[,，、\s]+/).map(s => s.trim()).filter(Boolean)
    it.translations[wb.master] = {
      q,
      a: body.value.trim(),
      qImages: [],
      status: publish.value ? 'synced' : 'draft',
    }
    wb.addItem(it)
    const r = await wb.save({ summary: publish.value ? '新建并发布知识' : '新建知识草稿' })
    if (r !== 'ok') { toast('保存失败，请检查网络后重试', 'error'); return }
    toast(publish.value ? '已创建并发布' : '已保存为草稿', 'success')
    router.replace(`/wiki/${it.id}`)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="nk">
    <button class="back" @click="router.back()"><ArrowLeft :size="14" /> 返回</button>
    <header class="nk-head">
      <h1>新建知识</h1>
      <p>先用主语言（{{ wb.langName(wb.master) }}）建立内容，其它语种可以在详情页里补翻译。</p>
    </header>

    <div class="card nk-form">
      <label class="field">
        <span class="fl">标题 <i>*</i></span>
        <input v-model="title" class="input" placeholder="例如：生产工单如何创建？" maxlength="160" />
        <span v-if="dup" class="dup">
          <AlertTriangle :size="13" />
          已有一条相似知识：<router-link :to="`/wiki/${dup.id}`">{{ wb.titleOf(dup) }}</router-link>
        </span>
      </label>

      <div class="row">
        <label class="field">
          <span class="fl">分类</span>
          <select v-model="category" class="select">
            <option v-for="c in wb.categories" :key="c" :value="c">{{ c }}</option>
          </select>
        </label>
        <label class="field">
          <span class="fl">标签</span>
          <input v-model="tags" class="input" placeholder="用逗号分隔，例如：工单, 报工" />
        </label>
      </div>

      <label class="field">
        <span class="fl">正文（支持 Markdown）</span>
        <textarea v-model="body" class="textarea mono" rows="14"
          placeholder="写清楚现象、原因与处理步骤。图片可以保存后在编辑器里插入。"></textarea>
      </label>

      <div class="nk-foot">
        <label class="chk"><input v-model="publish" type="checkbox" /> 创建后直接发布（对外分享可见）</label>
        <span class="spacer"></span>
        <button class="btn" @click="router.push('/knowledge')">取消</button>
        <button class="btn btn-primary" :disabled="saving" @click="submit">
          <Save :size="15" /> {{ saving ? '保存中…' : '创建知识' }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.nk { max-width: 860px; margin: 0 auto; padding: 20px 32px 48px; }
.back { display: inline-flex; align-items: center; gap: 4px; border: 0; background: transparent; color: var(--text-secondary); font-size: var(--fs-sm); cursor: pointer; padding: 4px 0; }
.back:hover { color: var(--accent); }
.nk-head h1 { font-size: 24px; margin: 6px 0 4px; font-weight: 600; }
.nk-head p { margin: 0 0 14px; color: var(--text-tertiary); font-size: var(--fs-sm); }
.nk-form { padding: 18px; display: flex; flex-direction: column; gap: 14px; }
.field { display: flex; flex-direction: column; gap: 6px; flex: 1; }
.fl { font-size: var(--fs-sm); color: var(--text-secondary); }
.fl i { color: var(--danger); font-style: normal; }
.row { display: flex; gap: 14px; }
.mono { font-family: var(--font-mono); font-size: 13px; line-height: 1.7; }
.dup { display: inline-flex; align-items: center; gap: 5px; font-size: 12px; color: var(--warning); }
.dup a { color: var(--accent); }
.nk-foot { display: flex; align-items: center; gap: 10px; border-top: 1px solid var(--border); padding-top: 14px; }
.chk { display: inline-flex; align-items: center; gap: 6px; font-size: 12.5px; color: var(--text-secondary); }
.spacer { flex: 1; }
@media (max-width: 640px) { .row { flex-direction: column; } .nk-foot { flex-wrap: wrap; } }
</style>
