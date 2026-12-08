<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ExternalLink, KeyRound, Link, LoaderCircle, Save, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { presentError } from '../errors'
import { activeTaskStates } from '../taskFeedback'
import { deniedTokenServices, partialTokenMessage, tokenScopeChecks, tokenServiceLabels, type TokenScopeCheck } from '../tokenFeedback'
import type { DNSTokenStatus, Task } from '../types'
import type { AppAccounts } from '../appTypes'
import EditorDialog from './EditorDialog.vue'

const props = defineProps<{ accountId: string; tasks: Task[]; maintenance?: boolean; refreshKey?: number; service?: 'dns' | 'workers' | 'pages' }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string] }>()
const data = ref<AppAccounts>(), dns = ref<DNSTokenStatus>(), open = ref(false), binding = ref(false), busy = ref(false), clearing = ref(false)
const token = ref(''), identity = ref(''), selectedProfile = ref(''), enabled = ref(false), services = ref<string[]>([])
const serviceLabels = tokenServiceLabels
const pendingTaskId = ref(''), saveNotice = ref(''), scopeChecks = ref<TokenScopeCheck[]>([])
const profile = computed(() => data.value?.items.find(item => item.id === props.accountId))
const formProfile = computed(() => data.value?.items.find(item => item.id === selectedProfile.value))
const local = computed(() => props.service === 'dns' ? { saved: dns.value?.saved, enabled: dns.value?.enabled, revision: dns.value?.localRevision || 0, source: dns.value?.source, configured: dns.value?.configured } : props.service ? profile.value?.tokens?.[props.service] : undefined)
const active = computed(() => props.maintenance || busy.value || props.tasks.some(task => ['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state) && (task.kind.startsWith('cloudflare.api-token.') || task.kind.startsWith('apps.token.') || task.kind.startsWith('cloudflare.dns-token.') || task.kind === 'apps.account.bind')))
const canSave = computed(() => !!identity.value && (binding.value || (props.service ? !!token.value.trim() || !!local.value?.saved : token.value.trim() ? services.value.length > 0 : !!data.value?.global.configured)))
let loadGeneration = 0, disposed = false
async function load() {
  const generation = ++loadGeneration
  try {
    const result = await api<AppAccounts>('apps/accounts')
    const dnsResult = props.service === 'dns' ? await api<DNSTokenStatus>(`cloudflare/accounts/${props.accountId}/dns-token`) : undefined
    if (!disposed && generation === loadGeneration) { data.value = result; dns.value = dnsResult }
  } catch (e) { if (!disposed && generation === loadGeneration) reportError(e) }
}
function show(bind = false) {
  selectedProfile.value = props.accountId
  identity.value = profile.value?.accountId || (!props.service ? data.value?.global.accountId : '') || ''
  token.value = ''; enabled.value = !!local.value?.enabled
  services.value = [...(data.value?.global.services || ['dns', 'pages', 'workers'])]
  clearing.value = false; binding.value = bind; open.value = true
  saveNotice.value = ''; scopeChecks.value = []
}
function close() { if (!busy.value) { open.value = false; token.value = '' } }
watch(selectedProfile, () => { identity.value = formProfile.value?.accountId || (!props.service ? data.value?.global.accountId : '') || '' })
watch(() => [props.refreshKey, props.accountId, props.service], () => { close(); void load() })
watch(() => [pendingTaskId.value, props.tasks.filter(task => task.kind.startsWith('apps.token.') || task.kind.startsWith('cloudflare.api-token.') || task.kind.startsWith('cloudflare.dns-token.') || task.kind === 'apps.account.bind' || task.kind === 'backup.restore').map(task => `${task.taskId}:${task.state}`).join('|')], () => {
  const task = props.tasks.find(item => item.taskId === pendingTaskId.value)
  if (task && !activeTaskStates.includes(task.state)) void finishSave(task)
  else void load()
})
onMounted(load)
onUnmounted(() => { disposed = true; loadGeneration++; token.value = '' })
async function finishSave(task: Task) {
  if (disposed || task.taskId !== pendingTaskId.value || activeTaskStates.includes(task.state)) return
  pendingTaskId.value = ''
  const partialMessage = partialTokenMessage(task)
  scopeChecks.value = tokenScopeChecks(task)
  const denied = deniedTokenServices(task)
  services.value = services.value.filter(service => !denied.includes(service))
  if (task.state === 'succeeded') {
    token.value = ''
    if (partialMessage) {
      saveNotice.value = partialMessage
      if (Array.isArray(task.result?.services)) services.value = task.result.services.filter((value): value is string => typeof value === 'string' && Object.hasOwn(serviceLabels, value))
    } else open.value = false
  } else saveNotice.value = task.error ? presentError(task.error) : '设置未完成，输入已保留，请查看日志后重试。'
  await load()
  if (!disposed) busy.value = false
}
async function save() {
  if (active.value || !canSave.value) return
  busy.value = true
  saveNotice.value = ''; scopeChecks.value = []
  try {
    let path = 'apps/token', method = 'PUT', body: unknown
    if (binding.value) {
      path = `apps/accounts/${selectedProfile.value}/bind`; method = 'POST'
      body = { accountId: identity.value.trim().toLowerCase(), provider: props.service }
    } else if (props.service === 'dns') {
      path = `cloudflare/accounts/${selectedProfile.value}/dns-token`
      body = { token: token.value.trim(), enabled: enabled.value, revision: local.value?.revision || 0 }
    } else if (props.service) {
      path = `apps/accounts/${selectedProfile.value}/${props.service}/token`
      body = { accountId: identity.value.trim().toLowerCase(), token: token.value.trim(), enabled: enabled.value, revision: local.value?.revision || 0 }
    } else {
      body = { profileId: selectedProfile.value, accountId: identity.value.trim().toLowerCase(), token: token.value.trim(), services: services.value, revision: data.value?.global.revision || 0 }
    }
    const task = await api<Task>(path, method, body)
    if (disposed) return
    pendingTaskId.value = task.taskId
    emit('changed', task, '正在验证并保存 Token 设置')
    await finishSave(task)
  } catch (e) { if (!disposed) { saveNotice.value = presentError(e); reportError(e); busy.value = false } }
}
async function clear() {
  if (active.value) return
  busy.value = true
  try {
    const path = props.service === 'dns' ? `cloudflare/accounts/${selectedProfile.value}/dns-token` : props.service ? `apps/accounts/${selectedProfile.value}/${props.service}/token` : 'apps/token'
    const task = await api<Task>(path, 'DELETE', { confirm: true, revision: props.service ? local.value?.revision || 0 : data.value?.global.revision || 0, ...(props.service === 'dns' ? { scoped: true } : {}) })
    open.value = false; emit('changed', task, '清除本地 Token 任务已创建')
  } catch (e) { reportError(e) } finally { busy.value = false }
}
</script>

<template>
  <template v-if="service">
    <button class="quiet" :disabled="active || !profile" :title="`${serviceLabels[service]} Token 设置`" @click="show()"><KeyRound :size="18"/>Token</button>
    <button v-if="profile && !profile.accountId && local?.configured" class="quiet" :disabled="active" @click="show(true)"><Link :size="18"/>绑定账号</button>
  </template>
  <section v-else class="section"><div class="tool-frame">
    <div class="section-title"><h2>全局 Cloudflare API Token</h2><a class="action-link" href="https://dash.cloudflare.com/profile/api-tokens" target="_blank" rel="noopener noreferrer"><ExternalLink :size="18"/>获取 Token</a></div>
    <dl class="details"><div><dt>全局 Token</dt><dd>{{ data?.global.configured ? '已保存' : '未配置' }}</dd></div><div><dt>适用范围</dt><dd>{{ data?.global.configured ? data.global.services?.map(value => serviceLabels[value]).join('、') || '全部关闭' : '未配置' }}</dd></div></dl>
    <button :disabled="active || !data" @click="show()"><KeyRound :size="18"/>设置全局 Token</button>
  </div></section>
  <EditorDialog v-if="open" :title="clearing ? '清除本地 Token' : binding ? '绑定 Cloudflare 账号' : service ? `${serviceLabels[service]} 独立 Token` : '全局 Cloudflare API Token'" :busy="busy" @close="close">
    <template v-if="clearing"><p>{{ service ? '清除后回退到已启用此服务的全局 Token。' : '各页面的独立 Token 保留。' }}云端 Token 不会被撤销。</p><div class="form-actions"><button class="danger" :disabled="active" @click="clear"><Trash2 :size="18"/>确认清除</button><button :disabled="busy" @click="clearing = false">返回</button></div></template>
    <form v-else class="form-stack" @submit.prevent="save">
      <dl v-if="service && !binding" class="details"><div><dt>当前来源</dt><dd>{{ local?.source === 'override' ? '独立 Token' : local?.source === 'global' ? '全局 Token' : '未配置可用 Token' }}</dd></div><div><dt>独立 Token</dt><dd>{{ local?.saved ? '已保存' : '未保存' }}</dd></div></dl>
      <label v-if="!service">账号<select v-model="selectedProfile" aria-label="Token 账号" :disabled="busy"><option v-for="item in data?.items" :key="item.id" :value="item.id">{{ item.name }}</option></select></label>
      <label>Account ID<input v-model="identity" required pattern="[a-fA-F0-9]{32}" maxlength="32" :readonly="!!formProfile?.accountId" :disabled="busy" autocomplete="off" spellcheck="false"/></label>
      <label v-if="!binding">{{ service ? '独立 API Token' : '全局 API Token' }}<input v-model="token" type="password" :required="service ? !local?.saved : !data?.global.configured" :placeholder="(service ? local?.saved : data?.global.configured) ? '已保存；留空保留原值' : '输入 API Token'" autocomplete="off" spellcheck="false" :disabled="busy"/></label>
      <fieldset v-if="!service && !binding" class="token-scopes"><legend>适用范围</legend><label v-for="value in ['dns', 'pages', 'workers']" :key="value" class="check-label"><input v-model="services" type="checkbox" :value="value" :disabled="busy"/>{{ serviceLabels[value] }}</label></fieldset>
      <p v-if="pendingTaskId" class="meta" role="status">正在验证权限并保存设置</p>
      <p v-if="saveNotice" class="notice" role="status">{{ saveNotice }}</p>
      <dl v-if="scopeChecks.some(check => check.state !== 'verified')" class="details" aria-label="Token 权限验证结果"><div v-for="check in scopeChecks.filter(item => item.state !== 'verified')" :key="check.service"><dt>{{ serviceLabels[check.service] }}</dt><dd>{{ presentError(check.message) }}</dd></div></dl>
      <label v-if="service && !binding" class="check-label"><input v-model="enabled" type="checkbox" role="switch" :disabled="busy || !local?.saved && !token.trim()"/>启用独立 Token</label>
      <a v-if="!binding" class="action-link" href="https://dash.cloudflare.com/profile/api-tokens" target="_blank" rel="noopener noreferrer"><ExternalLink :size="18"/>获取 Token</a>
      <div class="form-actions"><button class="primary" :disabled="active || !canSave"><LoaderCircle v-if="pendingTaskId" :size="18" class="spinner"/><Save v-else :size="18"/>{{ pendingTaskId ? '验证中' : '保存' }}</button><button v-if="!binding && (service ? local?.saved : data?.global.configured)" type="button" class="danger" :disabled="active" @click="clearing = true"><Trash2 :size="18"/>清除 Token</button></div>
    </form>
  </EditorDialog>
</template>
