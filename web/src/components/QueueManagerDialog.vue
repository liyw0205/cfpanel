<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ArrowLeft, Eye, Plus, RefreshCw, Save, Search, Settings2, ShieldCheck, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import type { Queue, QueueConsumer, QueuesSnapshot, QueueOperation, QueueOperationFile, QueueDeletePreview } from '../queueTypes'
import type { Task } from '../types'
import { activeTaskStates } from '../taskFeedback'
import { queueSettingsDraft, queueSettingsPatch, queueRetentionRisk, queueDeleteReady } from '../queueSettings.mjs'
import EditorDialog from './EditorDialog.vue'
import QueueConsumersPane from './QueueConsumersPane.vue'
import type { SourceBuildQueueConsumer } from '../sourceBuildTypes'

const props = defineProps<{ accountId: string; provider: 'workers' | 'pages'; tasks?: Task[]; disabled?: boolean; initialQueue?: Queue; workerName?: string; sourceDraft?: SourceBuildQueueConsumer }>()
const emit = defineEmits<{ close: []; changed: [task?: Task, message?: string] }>()
const items = ref<Queue[]>([]), selected = ref<Queue>(), query = ref(''), loading = ref(false), loaded = ref(false), checkedAt = ref('')
const filtered = computed(() => items.value.filter(item => `${item.queue_name} ${item.queue_id}`.toLowerCase().includes(query.value.trim().toLowerCase())))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/queues`
const mode = ref<'browse' | 'create' | 'edit' | 'delete' | 'resolve'>('browse'), name = ref(''), jurisdiction = ref(''), confirmation = ref('')
const draft = ref(queueSettingsDraft()), retentionConfirmed = ref(false), dataLossConfirmed = ref(false), abandonConfirmed = ref(false)
const operations = ref<QueueOperation[]>([]), operationID = ref(''), candidates = ref<Queue[]>([]), candidateID = ref(''), preview = ref<QueueDeletePreview>()
const consumerCandidates = ref<QueueConsumer[]>([]), consumerBusy = ref(false), consumerEpoch = ref(0)
const submitting = ref(false), pending = ref(false), taskID = ref(''), handled = new Set<string>(), lifetime = new AbortController()
const task = computed(() => props.tasks?.find(item => item.taskId === taskID.value))
const busy = computed(() => loading.value || submitting.value || pending.value || consumerBusy.value)
const operation = computed(() => operations.value.find(item => item.taskId === operationID.value))
const settingsResult = computed(() => { try { return { patch: queueSettingsPatch(mode.value === 'edit' ? selected.value : undefined, draft.value), error: '' } } catch (cause) { return { patch: {}, error: (cause as Error).message } } })
const retentionRisk = computed(() => mode.value === 'edit' && queueRetentionRisk(selected.value, settingsResult.value.patch))
let requestKey = '', requestBody = ''
const operationLabels: Record<string, string> = { create: '新建队列', update: '更新队列', delete: '删除队列', consumer_create: '创建消费者', consumer_update: '更新消费者', consumer_delete: '解除消费者' }
let controller: AbortController | undefined, disposed = false, epoch = 0

async function load(queueID = '', manual = false) {
  if (loading.value) return
  const generation = ++epoch, abort = new AbortController()
  controller = abort; loading.value = true
  const timeout = setTimeout(() => abort.abort(), 65000)
  try {
    const result = await api<QueuesSnapshot>(`${base}${queueID ? `/${encodeURIComponent(queueID)}` : ''}?provider=${props.provider}`, 'GET', undefined, undefined, abort.signal)
    if (disposed || generation !== epoch) return
    if (queueID) selected.value = result.items[0]
    else { items.value = result.items; loaded.value = true }
    checkedAt.value = result.checkedAt
    if (manual) notify('Queues 刷新成功')
  } catch (cause) { if (!disposed && generation === epoch) reportError(cause) }
  finally { clearTimeout(timeout); if (!disposed && generation === epoch) loading.value = false }
}
async function loadOperations() {
  try {
    const file = await api<QueueOperationFile>(`${base}/operations?provider=${props.provider}`, 'GET', undefined, undefined, lifetime.signal)
    if (disposed) return
    operations.value = file.items.filter(item => item.status === 'pending')
    if (!operations.value.some(item => item.taskId === operationID.value)) operationID.value = operations.value[0]?.taskId || ''
  } catch (cause) { if (!disposed) reportError(cause) }
}
function open(action: 'create' | 'edit' | 'resolve') {
  mode.value = action; confirmation.value = ''; retentionConfirmed.value = dataLossConfirmed.value = abandonConfirmed.value = false
  candidates.value = []; consumerCandidates.value = []; candidateID.value = ''; preview.value = undefined
  draft.value = queueSettingsDraft(action === 'edit' ? selected.value : undefined)
  if (action === 'create') { name.value = ''; jurisdiction.value = '' }
}
async function deletePreview() {
  if (!selected.value || busy.value) return
  loading.value = true; preview.value = undefined
  const abort = new AbortController(), stop = () => abort.abort()
  lifetime.signal.addEventListener('abort', stop, { once: true })
  const timeout = setTimeout(stop, 95000)
  try {
    const value = await api<QueueDeletePreview>(`${base}/${encodeURIComponent(selected.value.queue_id)}/delete-preview?provider=${props.provider}`, 'GET', undefined, undefined, abort.signal)
    if (!disposed) { preview.value = value; mode.value = 'delete'; confirmation.value = ''; dataLossConfirmed.value = false }
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { clearTimeout(timeout); lifetime.signal.removeEventListener('abort', stop); loading.value = false }
}
async function finish(value: Task) {
  if (disposed || handled.has(value.taskId)) return
  const wasConsumer = !!operation.value?.consumer || value.kind.startsWith('apps.queues.consumer.')
  handled.add(value.taskId); pending.value = false
  await loadOperations()
  if (value.result?.verifyRequired) { mode.value = 'resolve'; operationID.value = String(value.result.intentId || operationID.value); candidates.value = Array.isArray(value.result.candidates) ? value.result.candidates as Queue[] : []; consumerCandidates.value = Array.isArray(value.result.consumerCandidates) ? value.result.consumerCandidates as QueueConsumer[] : []; candidateID.value = ''; confirmation.value = operation.value?.name || '' }
  else if (value.result?.queueVerified || value.result?.queueDeleted || value.result?.consumerVerified || value.result?.consumerDeleted) {
    if (value.result.consumerVerified || value.result.consumerDeleted) consumerEpoch.value++
    const queue = value.result?.queue as Queue | undefined
    if (value.result.queueDeleted) selected.value = undefined
    else if (queue) selected.value = queue
    mode.value = 'browse'; await load(selected.value?.queue_id)
  } else if (value.result?.abandoned) { mode.value = 'browse'; if (wasConsumer) consumerEpoch.value++ }
}
async function consumerChanged(value: Task, message: string) {
  taskID.value = value.taskId; pending.value = activeTaskStates.includes(value.state)
  emit('changed', value, message)
  const observed = props.tasks?.find(item => item.taskId === value.taskId) || value
  if (!activeTaskStates.includes(observed.state)) await finish(observed)
}
async function submit(action: 'create' | 'update' | 'delete' | 'resolve' | 'accept' | 'abandon') {
  if (busy.value || props.disabled) return
  let path = base, body: Record<string, unknown>
  if (action === 'create' || action === 'update') {
    if (settingsResult.value.error || confirmation.value !== (action === 'create' ? name.value.trim() : selected.value?.queue_name) || retentionRisk.value && !retentionConfirmed.value) return
    if (action === 'update' && (!selected.value?.settingsEditable || !Object.keys(settingsResult.value.patch).length)) return
    body = { provider: props.provider, confirmName: confirmation.value, settings: settingsResult.value.patch }
    if (action === 'create') Object.assign(body, { name: name.value.trim(), jurisdiction: jurisdiction.value })
    else { path += `/${encodeURIComponent(selected.value!.queue_id)}/update`; Object.assign(body, { fingerprint: selected.value!.fingerprint, confirmRetentionLoss: retentionConfirmed.value }) }
  } else if (action === 'delete') {
    if (!queueDeleteReady(preview.value) || !dataLossConfirmed.value || confirmation.value !== preview.value?.queue.queue_name) return
    path += `/${encodeURIComponent(preview.value!.queue.queue_id)}/delete`
    body = { provider: props.provider, confirmName: confirmation.value, fingerprint: preview.value!.fingerprint, confirmDataLoss: true }
  } else {
    if (!operation.value || confirmation.value !== operation.value.name || action === 'accept' && !candidateID.value || action === 'abandon' && !abandonConfirmed.value) return
    path += '/operations/resolve'
    body = { intentId: operationID.value, confirmName: confirmation.value, candidateId: action === 'accept' ? candidateID.value : '', abandon: action === 'abandon' }
  }
  submitting.value = true
  try {
    const serialized = JSON.stringify(body)
    if (!requestKey || serialized !== requestBody) { requestBody = serialized; requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('') }
    const value = await api<Task>(path, 'POST', body, requestKey, lifetime.signal)
    if (disposed) return
    taskID.value = value.taskId; pending.value = activeTaskStates.includes(value.state); requestKey = requestBody = ''
    emit('changed', value, action === 'resolve' || action === 'accept' ? '正在只读核验队列' : '队列任务已创建')
    const observed = props.tasks?.find(item => item.taskId === value.taskId)
    if (observed && !activeTaskStates.includes(observed.state)) await finish(observed)
    else if (!pending.value) await finish(value)
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { submitting.value = false }
}
watch(task, value => { if (value && !activeTaskStates.includes(value.state)) void finish(value) })
watch(operationID, () => { candidates.value = []; consumerCandidates.value = []; candidateID.value = ''; confirmation.value = ''; abandonConfirmed.value = false }, { flush: 'sync' })
onMounted(async () => { await load(props.initialQueue?.queue_id); await loadOperations() })
onUnmounted(() => { disposed = true; epoch++; controller?.abort(); lifetime.abort(); requestBody = '' })
</script>

<template>
  <Teleport to="body">
    <EditorDialog :title="mode === 'create' ? '新建队列' : mode === 'resolve' ? '队列待核验操作' : selected ? `Queues · ${selected.queue_name}` : 'Cloudflare Queues'" :busy="submitting || pending || consumerBusy" wide @close="emit('close')">
      <div class="form-stack">
        <div class="section-title"><button v-if="selected || mode !== 'browse'" class="quiet" :disabled="busy" @click="mode !== 'browse' ? mode = 'browse' : selected = undefined"><ArrowLeft :size="17"/>{{ mode === 'browse' ? '返回列表' : '返回' }}</button><label v-else class="search-input"><Search :size="18"/><input v-model="query" placeholder="搜索队列" aria-label="搜索队列"/></label><div class="row"><button v-if="mode === 'browse' && !selected" type="button" class="quiet" :disabled="busy || disabled" @click="open('create')"><Plus :size="17"/>新建队列</button><button v-if="operations.length" type="button" class="quiet" :disabled="busy" @click="open('resolve')"><ShieldCheck :size="17"/>待核验 {{ operations.length }}</button><button v-if="mode === 'browse' || mode === 'resolve'" class="icon-button quiet" title="刷新 Queues" aria-label="刷新 Queues" :disabled="busy" @click="mode === 'browse' && load(selected?.queue_id, true); loadOperations()"><RefreshCw :size="18"/></button></div></div>
        <p v-if="loading" class="meta" role="status">正在读取 Queues</p>
        <p v-if="checkedAt" class="meta">读取时间：{{ new Date(checkedAt).toLocaleString() }}</p>
        <form v-if="mode === 'create' || mode === 'edit'" class="form-stack" @submit.prevent="submit(mode === 'create' ? 'create' : 'update')">
          <fieldset class="settings-fields form-stack" :disabled="busy || disabled">
            <template v-if="mode === 'create'"><label>队列名称<input v-model="name" required maxlength="256" autocomplete="off" spellcheck="false"/></label><label>管辖区域<select v-model="jurisdiction"><option value="">默认</option><option value="eu">欧盟 (eu)</option><option value="us">美国 (us)</option><option value="fedramp">FedRAMP</option></select></label></template>
            <label>投递延迟（秒）<input v-model="draft.delay" type="number" min="0" max="86400" step="1"/></label>
            <label>消息保留时间（秒）<input v-model="draft.retention" type="number" min="60" max="1209600" step="1"/></label>
            <label v-if="mode === 'edit'">投递状态<select v-model="draft.paused"><option value="keep">保持不变</option><option value="pause">暂停投递</option><option value="resume">恢复投递</option></select></label>
            <p v-if="settingsResult.error" class="notice" role="status">{{ settingsResult.error }}</p>
            <label v-if="retentionRisk" class="check-label"><input v-model="retentionConfirmed" type="checkbox"/>确认缩短或重设保留时间可能使已有消息过期</label>
            <label>输入完整队列名称确认<input v-model="confirmation" required autocomplete="off" spellcheck="false"/></label>
            <div class="form-actions"><button type="submit" class="primary" :disabled="!!settingsResult.error || confirmation !== (mode === 'create' ? name.trim() : selected?.queue_name) || retentionRisk && !retentionConfirmed || mode === 'edit' && !Object.keys(settingsResult.patch).length"><Save :size="18"/>{{ mode === 'create' ? '创建队列' : '保存队列配置' }}</button></div>
          </fieldset>
        </form>
        <form v-else-if="mode === 'delete'" class="form-stack" @submit.prevent="submit('delete')">
          <button type="button" class="quiet" :disabled="busy" @click="deletePreview"><RefreshCw :size="17"/>重新扫描引用</button>
          <p v-for="item in preview?.blockers" :key="item" class="notice" role="status">{{ item }}</p>
          <p v-for="item in preview?.references" :key="`${item.provider}:${item.application}:${item.binding}:${item.versionId}`" class="meta mono">{{ item.provider }} · {{ item.application }} · {{ item.binding }}{{ item.versionId ? ` · ${item.versionId}` : '' }}</p>
          <fieldset class="settings-fields form-stack" :disabled="busy || disabled || !queueDeleteReady(preview)"><p class="notice">删除队列会永久丢失其中的消息，不删除关联的 Worker、Pages 或存储资源。</p><label class="check-label"><input v-model="dataLossConfirmed" type="checkbox"/>确认删除队列及全部消息</label><label>输入完整队列名称确认<input v-model="confirmation" required autocomplete="off" spellcheck="false"/></label><button type="submit" class="danger" :disabled="!dataLossConfirmed || confirmation !== preview?.queue.queue_name"><Trash2 :size="18"/>删除队列</button></fieldset>
        </form>
        <form v-else-if="mode === 'resolve'" class="form-stack" @submit.prevent="submit('resolve')">
          <fieldset class="settings-fields form-stack" :disabled="busy || disabled">
            <label>待核验操作<select v-model="operationID" aria-label="待核验操作"><option v-for="item in operations" :key="item.taskId" :value="item.taskId">{{ operationLabels[item.action] || item.action }} · {{ item.name }} · {{ item.provider }}</option></select></label>
            <p v-if="!operations.length" class="meta">没有待核验操作</p>
            <template v-else>
              <label>输入完整队列名称确认<input v-model="confirmation" required autocomplete="off" spellcheck="false"/></label>
              <button type="submit" class="primary" :disabled="confirmation !== operation?.name"><ShieldCheck :size="18"/>只读核验</button>
              <template v-if="candidates.length">
                <p class="notice">同名队列不能证明由本次操作创建，接受后不授予删除归属。</p>
                <label>选择接受的队列<select v-model="candidateID" aria-label="选择接受的队列"><option value="">选择队列</option><option v-for="item in candidates" :key="item.queue_id" :value="item.queue_id">{{ item.queue_name }} · {{ item.queue_id }}</option></select></label>
                <button type="button" class="quiet" :disabled="!candidateID || confirmation !== operation?.name" @click="submit('accept')"><ShieldCheck :size="18"/>接受所选队列</button>
              </template>
              <template v-if="consumerCandidates.length">
                <p class="notice">配置匹配不能证明由本次操作创建；仅核验并接受关联，不重复创建。</p>
                <label>选择接受的消费者<select v-model="candidateID" aria-label="选择接受的消费者"><option value="">选择消费者</option><option v-for="item in consumerCandidates" :key="item.consumer_id" :value="item.consumer_id">{{ item.script_name || item.type }} · {{ item.consumer_id }}</option></select></label>
                <button type="button" class="quiet" :disabled="!candidateID || confirmation !== operation?.name" @click="submit('accept')"><ShieldCheck :size="18"/>接受所选消费者</button>
              </template>
              <label class="check-label"><input v-model="abandonConfirmed" type="checkbox"/>放弃本地核验，不撤销已提交的云端操作</label>
              <button type="button" class="quiet danger" :disabled="!abandonConfirmed || confirmation !== operation?.name" @click="submit('abandon')"><Trash2 :size="18"/>放弃核验</button>
            </template>
          </fieldset>
        </form>
        <template v-else-if="selected">
          <div class="row"><button type="button" class="quiet" :disabled="busy || disabled || !selected.settingsEditable" @click="open('edit')"><Settings2 :size="17"/>队列设置</button><button type="button" class="quiet danger" :disabled="busy || disabled" @click="deletePreview"><Trash2 :size="17"/>删除预览</button></div>
          <dl class="details"><div><dt>Queue ID</dt><dd class="mono">{{ selected.queue_id }}</dd></div><div><dt>区域</dt><dd>{{ selected.jurisdiction || '默认' }}</dd></div><div><dt>投递状态</dt><dd>{{ selected.settings.delivery_paused === undefined ? '未知' : selected.settings.delivery_paused ? '已暂停' : '正常' }}</dd></div><div><dt>投递延迟</dt><dd>{{ selected.settings.delivery_delay === undefined ? '未知' : `${selected.settings.delivery_delay} 秒` }}</dd></div><div><dt>消息保留时间</dt><dd>{{ selected.settings.message_retention_period === undefined ? '未知' : `${selected.settings.message_retention_period} 秒` }}</dd></div></dl>
          <div class="section-title"><h3>生产者</h3><span class="meta">已返回 {{ selected.producers?.length || 0 }} / {{ selected.producers_total_count ?? '未知' }}</span></div>
          <div class="table-scroll"><table><thead><tr><th>类型</th><th>目标</th></tr></thead><tbody><tr v-for="(item, index) in selected.producers || []" :key="index"><td>{{ item.type }}</td><td class="mono">{{ item.script || item.bucket_name || '未知' }}</td></tr><tr v-if="!selected.producers?.length"><td colspan="2" class="meta">{{ selected.producers_total_count === 0 ? '暂无生产者' : '未返回生产者详情' }}</td></tr></tbody></table></div>
        </template>
        <div v-else class="table-scroll"><table class="application-table"><thead><tr><th>队列</th><th>投递状态</th><th>生产者</th><th>消费者</th><th>操作</th></tr></thead><tbody><tr v-for="item in filtered" :key="item.queue_id"><td><span class="mono">{{ item.queue_name }}</span><div class="meta">{{ item.queue_id }}</div></td><td>{{ item.settings.delivery_paused === undefined ? '未知' : item.settings.delivery_paused ? '已暂停' : '正常' }}</td><td>{{ item.producers_total_count ?? '未知' }}</td><td>{{ item.consumers_total_count ?? '未知' }}</td><td><button class="icon-button quiet" :title="`查看 ${item.queue_name}`" :aria-label="`查看队列 ${item.queue_name}`" :disabled="loading" @click="load(item.queue_id)"><Eye :size="18"/></button></td></tr><tr v-if="!filtered.length && !loading"><td colspan="5" class="meta">{{ loaded ? query ? '没有匹配的队列' : '当前账号暂无队列' : '队列列表尚未同步' }}</td></tr></tbody></table></div>
        <QueueConsumersPane v-if="selected" v-show="mode === 'browse'" :key="`${selected.queue_id}:${consumerEpoch}`" :account-id="accountId" :provider="provider" :queue="selected" :tasks="tasks" :worker-name="workerName" :source-draft="sourceDraft?.queueName === selected.queue_name ? sourceDraft : undefined" :disabled="disabled || submitting || pending" @busy="consumerBusy = $event" @changed="consumerChanged"/>
      </div>
    </EditorDialog>
  </Teleport>
</template>
