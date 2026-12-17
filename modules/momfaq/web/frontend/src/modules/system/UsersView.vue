<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { Shield } from 'lucide-vue-next'
import { api, ApiError } from '@/services/api/client'

type List = { users: { name: string }[], current: number }
const list = ref<List>()
const name = ref('')
const removing = ref('')
const busy = ref(false)
const error = ref('')
const message = ref('')

async function refresh() {
  busy.value = true
  error.value = ''
  message.value = ''
  removing.value = ''
  try {
    list.value = await api.get<List>('/api/users')
  } catch {
    list.value = undefined
    error.value = '无法加载管理员名单，请确认账号权限后重试。'
  } finally { busy.value = false }
}
onMounted(refresh)

async function changeAdmin(action: 'add' | 'remove', account: string) {
  const change = { action, name: account.trim() }
  if (!change.name || busy.value) return
  error.value = message.value = ''
  busy.value = true
  try {
    list.value = await api.post<List>('/api/users', change)
    message.value = change.action === 'add' ? '已添加账号 ' + change.name : change.name + ' 已改为只读'
    if (change.action === 'add') name.value = ''
  } catch (e) {
    error.value = '未能确认保存结果，请刷新名单后重试。'
    if (e instanceof ApiError) {
      try { error.value = JSON.parse(e.body).error || error.value } catch { /* keep fallback */ }
    }
  } finally {
    removing.value = ''
    busy.value = false
  }
}
</script>
<template>
  <section class="card permissions">
    <div class="line">
      <h1 class="page-title"><Shield :size="20" /> 用户与权限</h1>
      <button class="btn btn-sm" :disabled="busy || !!removing" @click="refresh">刷新</button>
    </div>
    <p>只需添加 SMOM 登录账号。正式库登录验证通过后，账号匹配本机名单即可管理知识库。其他账号和测试库账号只读。</p>
    <form v-if="list" class="line" @submit.prevent="changeAdmin('add', name)">
      <input v-model="name" aria-label="SMOM 登录账号" placeholder="输入正式库 SMOM 登录账号" maxlength="128" required :disabled="busy || !!removing">
      <button class="btn btn-primary" :disabled="busy || !!removing || !name.trim()">添加管理员</button>
    </form>
    <div v-if="removing" class="confirm" role="group" aria-label="确认移除权限">
      <p>确认移除 {{ removing }} 的管理员权限？该账号将只能查看知识库。</p>
      <button class="btn" :disabled="busy" @click="removing = ''">取消</button>
      <button class="btn btn-primary" :disabled="busy" @click="changeAdmin('remove', removing)">确认移除</button>
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-else role="status">{{ busy ? '处理中…' : message || '如需移除自己的权限，请联系另一位管理员。' }}</p>
    <div v-for="(user, i) in list?.users" :key="user.name" class="line account">
      <strong>{{ user.name }}</strong>
      <span v-if="i === list?.current">当前账号</span>
      <button v-else class="btn btn-sm" :disabled="busy || !!removing" @click="removing = user.name">移除权限</button>
    </div>
  </section>
</template>
<style scoped>
.permissions { padding:24px; max-width:760px; margin:24px auto; overflow-wrap:anywhere }
.permissions p { margin:16px 0; line-height:1.6 }
.line { display:flex; align-items:center; justify-content:space-between; gap:12px; flex-wrap:wrap }
input { flex:1; min-width:180px; padding:10px; border:1px solid #b5cdcb; border-radius:8px; font:inherit }
.account { padding:14px 0; border-top:1px solid #dce8e7 }
.account span, [role=status] { color:#0f766e }
[role=alert] { color:#a33020 }
.confirm { margin-top:16px; padding:12px 16px; background:#edf8f6; color:#153e39; border-radius:8px }
.confirm p { margin-top:0 }
.confirm button { margin-right:8px }
</style>
