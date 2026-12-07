<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ExternalLink, KeyRound, Link, Pencil, ShieldCheck, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import type { Task } from '../types'
import type { AppAccounts } from '../appTypes'
import EditorDialog from './EditorDialog.vue'

const props = defineProps<{ accountId: string; tasks: Task[]; maintenance?: boolean; refreshKey?: number }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string] }>()
const data = ref<AppAccounts>(), mode = ref<'' | 'global' | 'override' | 'bind'>(''), busy = ref(false), clearing = ref(false)
const token = ref(''), identity = ref(''), provider = ref('workers'), selectedProfile = ref('')
const profile = computed(() => data.value?.items.find(item => item.id === props.accountId))
const formProfile = computed(() => data.value?.items.find(item => item.id === selectedProfile.value))
const active = computed(() => props.maintenance || busy.value || props.tasks.some(task => ['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state) && (task.kind.startsWith('cloudflare.api-token.') || task.kind.startsWith('apps.token.') || task.kind === 'apps.account.bind')))
const sourceLabels = { global: '使用全局 Token', override: '使用单独配置', missing: '未配置' }
const serviceLabels: Record<string, string> = { workers: 'Workers', pages: 'Pages', dns: 'DNS 区域' }
let loadGeneration = 0, disposed = false
async function load() {
  const generation = ++loadGeneration
  try { const result = await api<AppAccounts>('apps/accounts'); if (!disposed && generation === loadGeneration) data.value = result } catch (e) { if (!disposed && generation === loadGeneration) reportError(e) }
}
function open(value: 'global' | 'override' | 'bind') {
  selectedProfile.value = props.accountId
  identity.value = profile.value?.accountId || ''
  token.value = ''; provider.value = value === 'global' ? 'dns' : 'workers'; clearing.value = false; mode.value = value
}
watch(selectedProfile, () => { identity.value = formProfile.value?.accountId || '' })
watch(() => props.refreshKey, load)
watch(() => props.tasks.filter(task => task.kind.startsWith('apps.token.') || task.kind.startsWith('cloudflare.api-token.') || task.kind === 'apps.account.bind').map(task => `${task.taskId}:${task.state}`).join('|'), load)
watch(() => props.accountId, load)
onMounted(load)
onUnmounted(() => { disposed = true; loadGeneration++; token.value = '' })
async function save() {
  if (active.value || !mode.value) return
  busy.value = true
  try {
    const path = mode.value === 'global' ? 'apps/token' : `apps/accounts/${selectedProfile.value}/${mode.value === 'bind' ? 'bind' : 'token'}`
    const body = mode.value === 'bind' ? { accountId: identity.value.trim().toLowerCase(), provider: provider.value } : { profileId: selectedProfile.value, accountId: identity.value.trim().toLowerCase(), token: token.value.trim(), provider: provider.value, revision: mode.value === 'global' ? data.value?.global.revision || 0 : formProfile.value?.revision || 0 }
    const task = await api<Task>(path, mode.value === 'bind' ? 'POST' : 'PUT', body)
    mode.value = ''; emit('changed', task, 'Token 验证任务已创建')
  } catch (e) { reportError(e) } finally { token.value = ''; busy.value = false }
}
async function clear() {
  if (active.value) return
  busy.value = true
  try {
    const task = await api<Task>(mode.value === 'global' ? 'apps/token' : `apps/accounts/${selectedProfile.value}/token`, 'DELETE', { confirm: true, revision: mode.value === 'global' ? data.value?.global.revision || 0 : formProfile.value?.revision || 0 })
    mode.value = ''; clearing.value = false; emit('changed', task, '清除本地 Token 任务已创建')
  } catch (e) { reportError(e) } finally { busy.value = false }
}
</script>

<template>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>Cloudflare API Token</h2><a class="action-link" href="https://dash.cloudflare.com/profile/api-tokens" target="_blank" rel="noopener noreferrer"><ExternalLink :size="18"/>获取 Token</a></div>
    <dl class="details"><div><dt>全局默认</dt><dd>{{ data?.global.configured ? '已配置' : '未配置' }}</dd></div><div><dt>当前账号应用管理</dt><dd>{{ profile ? sourceLabels[profile.source] : '读取中' }}</dd></div><div v-if="data?.global.configured"><dt>全局 Token 最近核验</dt><dd>{{ serviceLabels[data.global.verifiedService || ''] || '待验证' }} · 读取权限</dd></div></dl>
    <div class="form-actions">
      <button :disabled="active || !data" @click="open('global')"><KeyRound :size="18"/>全局 Token</button>
      <button :disabled="active || !profile" @click="open('override')"><Pencil :size="18"/>应用单独配置</button>
      <button v-if="profile && !profile.accountId && profile.configured" :disabled="active" @click="open('bind')"><Link :size="18"/>绑定 Account ID</button>
    </div>
  </div></section>
  <EditorDialog v-if="mode" :title="clearing ? '清除本地 Token' : mode === 'global' ? '全局默认 API Token' : mode === 'bind' ? '绑定 Cloudflare 账号' : '应用管理单独配置'" :busy="busy" @close="mode = ''; token = ''">
    <template v-if="clearing"><p>{{ mode === 'global' ? '未单独配置 Token 的功能将暂时无法访问 Cloudflare API，已有单独配置继续生效。' : '清除后使用全局默认 Token。' }} 云端 Token 不会被撤销。</p><div class="form-actions"><button class="danger" :disabled="active" @click="clear"><Trash2 :size="18"/>确认清除</button><button :disabled="busy" @click="clearing = false">返回</button></div></template>
    <form v-else class="form-stack" @submit.prevent="save">
      <p class="meta">{{ mode === 'global' ? 'DNS 与应用管理共用此 Token；各账号的单独配置优先。' : mode === 'bind' ? '使用当前有效 Token 验证账号身份。' : '仅覆盖当前账号的应用管理 Token，DNS 保持原配置。' }}</p>
      <label>验证账号<select v-model="selectedProfile" aria-label="验证账号" :disabled="mode !== 'global' || busy"><option v-for="item in data?.items" :key="item.id" :value="item.id">{{ item.name }}</option></select></label>
      <label>Account ID<input v-model="identity" required pattern="[a-fA-F0-9]{32}" maxlength="32" :readonly="!!formProfile?.accountId" autocomplete="off" spellcheck="false"/></label>
      <label>验证读取权限<select v-model="provider" aria-label="验证读取权限" :disabled="busy"><option v-if="mode !== 'override'" value="dns">DNS 区域</option><option value="workers">Workers</option><option value="pages">Pages</option></select></label>
      <label v-if="mode !== 'bind'">API Token<input v-model="token" type="password" required autocomplete="off" spellcheck="false" :disabled="busy"/></label>
      <p class="meta">验证只读取所选账号和平台，其他权限在使用对应功能时核验。</p>
      <div class="form-actions"><button class="primary" :disabled="active || !identity || mode !== 'bind' && !token"><ShieldCheck :size="18"/>验证并保存</button><button v-if="mode === 'global' ? data?.global.configured : mode === 'override' && formProfile?.override" type="button" class="danger" :disabled="active" @click="clearing = true"><Trash2 :size="18"/>清除{{ mode === 'global' ? '全局 Token' : '单独配置' }}</button></div>
    </form>
  </EditorDialog>
</template>
