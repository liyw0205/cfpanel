<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, ExternalLink, Plus, RefreshCw, Unlink, X } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { WorkerDomain, WorkerDomainsSnapshot, WorkerZonesSnapshot } from '../appTypes'

const props = defineProps<{ accountId: string; workerName: string; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, message?: string]; busy: [value: boolean]; recordChanged: [] }>()
type Action = 'refresh' | 'zones' | 'attach' | 'detach' | 'acknowledge'
const snapshot = ref<WorkerDomainsSnapshot>(), zones = ref<WorkerZonesSnapshot>(), error = ref('')
const submitting = ref(false), pending = ref(false), taskId = ref(''), action = ref<Action>('refresh')
const form = ref<'' | 'attach' | 'detach' | 'acknowledge'>(''), hostname = ref(''), zoneId = ref(''), confirmation = ref(''), selected = ref<WorkerDomain>()
const busy = computed(() => !!props.maintenance || submitting.value || pending.value)
const managed = computed(() => snapshot.value?.record?.status === 'ready' && !snapshot.value.record.accessIntent && !snapshot.value.record.deleteIntent)
const unresolved = computed(() => snapshot.value?.record?.domainIntent)
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/workers/${encodeURIComponent(props.workerName)}/domains`
const zoneBase = `apps/accounts/${encodeURIComponent(props.accountId)}/worker-zones`
let disposed = false, handled = ''
const controller = new AbortController()

async function load() {
  const result = await api<WorkerDomainsSnapshot>(base, 'GET', undefined, undefined, controller.signal)
  if (!disposed) snapshot.value = result
}
async function loadZones() {
  const result = await api<WorkerZonesSnapshot>(zoneBase, 'GET', undefined, undefined, controller.signal)
  if (!disposed) zones.value = result
}
async function openForm(kind: 'attach' | 'detach' | 'acknowledge', domain?: WorkerDomain) {
  form.value = kind; selected.value = domain; confirmation.value = ''; error.value = ''
  if (kind === 'attach') {
    try { await loadZones(); if (zones.value?.stale || zones.value?.cacheMiss) await start('zones', true) }
    catch (cause) { if (!disposed) error.value = presentError(cause) }
  }
}
async function start(kind: Action, automatic = false) {
  if (busy.value || disposed) return
  submitting.value = true; action.value = kind; error.value = ''
  try {
    let body: unknown = { automatic }
    if (kind === 'attach' || kind === 'detach') body = {
      confirmName: props.workerName, revision: snapshot.value?.record?.revision,
      hostname: kind === 'attach' ? hostname.value.trim() : selected.value?.hostname,
      zoneId: kind === 'attach' ? zoneId.value : selected.value?.zone_id,
      domainId: kind === 'detach' ? selected.value?.id : '', fingerprint: kind === 'detach' ? selected.value?.fingerprint : '',
    }
    if (kind === 'acknowledge') body = { confirmName: confirmation.value, revision: snapshot.value?.record?.revision }
    const path = kind === 'zones' ? `${zoneBase}/refresh` : `${base}/${kind}`
    const result = await api<Task>(path, 'POST', body)
    taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state)
    emit('changed', result, automatic ? undefined : { refresh: '正在刷新域名', zones: '正在刷新可用区域', attach: '正在绑定域名', detach: '正在解除域名绑定', acknowledge: '正在核对当前域名状态' }[kind])
    if (!pending.value) await finish(result)
  } catch (cause) { if (!disposed) error.value = presentError(cause) }
  finally { submitting.value = false }
}
async function finish(result: Task) {
  if (disposed || handled === result.taskId) return
  handled = result.taskId; pending.value = false
  try { if (action.value === 'zones') await loadZones(); else { await load(); emit('recordChanged') } }
  catch (cause) { error.value = presentError(cause) }
  if (result.state === 'succeeded') {
    if (!['refresh', 'zones'].includes(action.value)) { form.value = ''; hostname.value = ''; confirmation.value = '' }
  } else if (result.result?.verifyRequired === true) { form.value = '' }
  else error.value = result.error ? presentError(result.error) : '操作未完成，详情见日志。'
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
watch(busy, value => emit('busy', value), { immediate: true })
onMounted(async () => { try { await load(); await start('refresh', true) } catch (cause) { if (!disposed) error.value = presentError(cause) } })
onUnmounted(() => { disposed = true; controller.abort(); emit('busy', false) })
</script>

<template>
  <div class="worker-domain-pane">
    <div class="section-title"><h3 class="subsection-title">自定义域名</h3><div class="row">
      <button class="quiet" type="button" :disabled="busy || !managed || !!unresolved" @click="openForm('attach')"><Plus :size="17"/>绑定域名</button>
      <button class="icon-button quiet" type="button" title="刷新域名" aria-label="刷新域名" :disabled="busy" @click="start('refresh')"><RefreshCw :size="18"/></button>
    </div></div>
    <p v-if="error" class="notice error-notice" role="alert">{{ error }}</p>
    <p v-if="!managed && snapshot" class="meta">{{ snapshot.record?.accessIntent ? '请先核对路由或 workers.dev 的待核验操作。' : '接管并完成部署核验后可修改域名。' }}</p>
    <div v-if="unresolved" class="notice">
      <p>{{ unresolved.hostname }} 的{{ unresolved.action === 'attach' ? '绑定' : '解除绑定' }}结果待核验。</p>
      <button class="quiet" type="button" :disabled="busy" @click="openForm('acknowledge')"><Check :size="17"/>核对并接受当前状态</button>
    </div>
    <p v-if="!snapshot || snapshot.cacheMiss" class="meta" role="status">{{ busy ? '正在读取域名' : '域名尚未同步' }}</p>
    <ul v-else-if="snapshot.items.length" class="worker-domain-list">
      <li v-for="domain in snapshot.items" :key="domain.id">
        <div><a :href="`https://${domain.hostname}`" target="_blank" rel="noopener noreferrer" class="action-link">{{ domain.hostname }}<ExternalLink :size="15"/></a>
          <div class="meta">{{ domain.zone_name }} · {{ domain.enabled === false ? '主机名访问已停用' : '已绑定' }}<span v-if="domain.previews_enabled"> · 预览已启用</span><span v-if="domain.environment && domain.environment !== 'production'"> · {{ domain.environment }}</span></div>
        </div>
        <button class="icon-button quiet danger" type="button" :title="`解除 ${domain.hostname} 绑定`" :aria-label="`解除 ${domain.hostname} 绑定`" :disabled="busy || !managed || !!unresolved || !!domain.environment && domain.environment !== 'production'" @click="openForm('detach', domain)"><Unlink :size="18"/></button>
      </li>
    </ul>
    <p v-else class="meta">暂无自定义域名</p>
    <form v-if="form" class="worker-adopt-form" @submit.prevent="start(form as 'attach' | 'detach' | 'acknowledge')">
      <div class="section-title"><h3 class="subsection-title">{{ form === 'attach' ? '绑定域名' : form === 'detach' ? '解除域名绑定' : '接受当前状态' }}</h3><button class="icon-button quiet" type="button" title="取消" aria-label="取消域名操作" :disabled="busy" @click="form = ''"><X :size="18"/></button></div>
      <template v-if="form === 'attach'">
        <div class="worker-zone-picker"><label>区域<select v-model="zoneId" required :disabled="busy"><option value="" disabled>选择区域</option><option v-for="zone in zones?.items" :key="zone.id" :value="zone.id" :disabled="zone.status !== 'active' || zone.paused">{{ zone.name }}{{ zone.status !== 'active' || zone.paused ? '（不可用）' : '' }}</option></select></label><button class="icon-button quiet" type="button" title="刷新区域" aria-label="刷新区域" :disabled="busy" @click="start('zones')"><RefreshCw :size="18"/></button></div>
        <label>完整域名<input v-model="hostname" required maxlength="253" placeholder="app.example.com" :disabled="busy" autocomplete="off" spellcheck="false"/></label>
        <p>Cloudflare 将创建对应的 DNS 和证书。已有绑定或 DNS 记录发生冲突时，本次操作会被拒绝。</p>
        <button class="primary" :disabled="busy || !zoneId || !hostname.trim()"><Plus :size="17"/>确认绑定</button>
      </template>
      <template v-else-if="form === 'detach'">
        <p>解除 {{ selected?.hostname }} 对此 Worker 及预览的访问。保留 Worker 和数据资源；Cloudflare 可能保留关联证书。</p>
        <label>输入域名确认解除<input v-model="confirmation" :disabled="busy" :placeholder="selected?.hostname" autocomplete="off" spellcheck="false"/></label>
        <button class="quiet danger" :disabled="busy || confirmation !== selected?.hostname"><Unlink :size="17"/>确认解除绑定</button>
      </template>
      <template v-else>
        <p>重新读取当前远端域名后结束此次待核验记录，不重试原操作，也不表示原操作已成功。</p>
        <label>输入 Worker 名称确认<input v-model="confirmation" :disabled="busy" :placeholder="workerName" autocomplete="off" spellcheck="false"/></label>
        <button class="primary" :disabled="busy || confirmation !== workerName"><Check :size="17"/>确认当前状态</button>
      </template>
    </form>
  </div>
</template>
