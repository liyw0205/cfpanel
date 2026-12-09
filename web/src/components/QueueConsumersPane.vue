<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { ArrowLeft, FileInput, Plus, RefreshCw, Save, Settings2, Unplug } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import { consumerNumberFields, queueConsumerDraft, queueConsumerConfiguration, queueConsumerMessageRisk, queueConsumerSourceConflict, queueConsumerSourceDraft } from '../queueConsumers.mjs'
import type { Queue, QueueConsumer, QueueConsumersSnapshot, QueueConsumerTargets } from '../queueTypes'
import type { SourceBuildQueueConsumer } from '../sourceBuildTypes'
import type { Task } from '../types'

const props = defineProps<{ accountId: string; provider: 'workers' | 'pages'; queue: Queue; tasks?: Task[]; disabled?: boolean; workerName?: string; sourceDraft?: SourceBuildQueueConsumer }>()
const emit = defineEmits<{ changed: [task: Task, message: string]; busy: [value: boolean] }>()
const snapshot = ref<QueueConsumersSnapshot>(), targets = ref<QueueConsumerTargets>(), selected = ref<QueueConsumer>()
const mode = ref<'browse' | 'create' | 'edit' | 'delete'>('browse'), draft = ref(queueConsumerDraft())
const confirmation = ref(''), impact = ref(false), messageLoss = ref(false), loading = ref(false), targetLoading = ref(false), submitting = ref(false), pending = ref(false)
const taskId = ref(''), handled = new Set<string>(), lifetime = new AbortController()
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/queues`
const task = computed(() => props.tasks?.find(value => value.taskId === taskId.value))
const settingsLabels: Record<string, string> = { ...Object.fromEntries(consumerNumberFields.map(field => [field.key, field.label])), max_concurrency: '最大并发' }
const busy = computed(() => loading.value || targetLoading.value || submitting.value || pending.value)
const sourceConflict = computed(() => queueConsumerSourceConflict(props.sourceDraft, props.workerName, snapshot.value))
const canManage = (consumer: QueueConsumer) => !props.workerName || consumer.type === 'worker' && consumer.script_name === props.workerName
const configuration = computed(() => { try { return { value: queueConsumerConfiguration(draft.value, targets.value, props.queue.queue_id), error: '' } } catch (cause) { return { value: undefined, error: (cause as Error).message } } })
const risk = computed(() => !!configuration.value.value && queueConsumerMessageRisk(configuration.value.value, mode.value === 'edit' ? selected.value : undefined))
const ready = computed(() => !!snapshot.value && confirmation.value === snapshot.value.queue.queue_name && impact.value && (mode.value === 'delete' || !!configuration.value.value && (!risk.value || messageLoss.value)))
let disposed = false, requestKey = '', requestBody = ''

async function read<T>(path: string): Promise<T> {
  const controller = new AbortController(), stop = () => controller.abort()
  lifetime.signal.addEventListener('abort', stop, { once: true })
  const timeout = setTimeout(stop, 65000)
  try { return await api<T>(path, 'GET', undefined, undefined, controller.signal) }
  finally { clearTimeout(timeout); lifetime.signal.removeEventListener('abort', stop) }
}
async function load(manual = false) {
  if (loading.value) return
  loading.value = true
  try {
    const result = await read<QueueConsumersSnapshot>(`${base}/${props.queue.queue_id}/consumers?provider=${props.provider}`)
    if (disposed) return
    snapshot.value = result
    if (manual) notify('消费者刷新成功')
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { loading.value = false }
}
async function loadTargets(type = draft.value.type, source = false): Promise<QueueConsumerTargets | undefined> {
  if (targetLoading.value || !source && (mode.value === 'browse' || mode.value === 'delete')) return
  targetLoading.value = true
  try {
    const result = await read<QueueConsumerTargets>(`${base}/consumer-targets?provider=${props.provider}&type=${type}`)
    if (!disposed) targets.value = result
    return result
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { targetLoading.value = false }
}
async function open(action: 'create' | 'edit' | 'delete', consumer?: QueueConsumer) {
  if (busy.value || props.disabled || !snapshot.value || consumer && !canManage(consumer)) return
  mode.value = action; selected.value = consumer; confirmation.value = ''; impact.value = messageLoss.value = false
  targets.value = undefined
  draft.value = queueConsumerDraft(consumer)
  if (props.workerName && action === 'create') draft.value.script = props.workerName
  if (action !== 'delete') {
    const result = await loadTargets()
    if (!disposed && consumer?.dead_letter_queue) draft.value.deadLetterId = result?.queues.find(queue => queue.queue_name === consumer.dead_letter_queue)?.queue_id || ''
  }
}
async function loadSource() {
  if (busy.value || props.disabled || mode.value !== 'browse' || sourceConflict.value) return
  const result = await loadTargets('worker', true)
  if (!result || disposed) return
  try {
    const loaded = queueConsumerSourceDraft(props.sourceDraft, props.workerName, snapshot.value, result)
    selected.value = loaded.consumer; draft.value = loaded.draft
    confirmation.value = ''; impact.value = messageLoss.value = false
    mode.value = loaded.consumer ? 'edit' : 'create'
  } catch (cause) { reportError(cause) }
}
async function finish(value: Task) {
  if (disposed || handled.has(value.taskId)) return
  handled.add(value.taskId); pending.value = false
  if (value.result?.consumerVerified || value.result?.consumerDeleted) { mode.value = 'browse'; selected.value = undefined; await load() }
}
async function submit() {
  if (busy.value || props.disabled || !ready.value) return
  const action = mode.value === 'create' ? 'create' : mode.value === 'edit' ? 'update' : 'delete'
  if (mode.value === 'browse' || action !== 'create' && !selected.value) return
  const path = `${base}/${props.queue.queue_id}/consumers${action === 'create' ? '' : `/${selected.value!.consumer_id}/${action}`}`
  const body = { provider: props.provider, confirmName: confirmation.value, queueFingerprint: snapshot.value!.queue.fingerprint,
    fingerprint: action === 'create' ? '' : selected.value!.fingerprint, confirmImpact: impact.value, confirmMessageLoss: messageLoss.value,
    ...(action === 'delete' ? {} : { configuration: configuration.value.value, deadLetterId: draft.value.deadLetterId }) }
  submitting.value = true
  try {
    const serialized = JSON.stringify(body)
    if (!requestKey || requestBody !== serialized) { requestBody = serialized; requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('') }
    const value = await api<Task>(path, 'POST', body, requestKey, lifetime.signal)
    if (disposed) return
    taskId.value = value.taskId; pending.value = activeTaskStates.includes(value.state); requestKey = requestBody = ''
    emit('changed', value, '消费者任务已创建')
    const observed = props.tasks?.find(item => item.taskId === value.taskId) || value
    if (!activeTaskStates.includes(observed.state)) await finish(observed)
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { submitting.value = false }
}
watch(busy, value => emit('busy', value))
watch(task, value => { if (value && !activeTaskStates.includes(value.state)) void finish(value) })
watch(() => props.queue, () => { if (mode.value === 'browse' && !busy.value) void load() }, { immediate: true })
watch(() => draft.value.type, () => { if (mode.value !== 'browse') { targets.value = undefined; void loadTargets() } })
onUnmounted(() => { disposed = true; lifetime.abort(); emit('busy', false) })
</script>

<template>
  <section class="form-stack queue-consumers" aria-label="队列消费者">
    <div class="section-title"><h3>消费者</h3><div class="row"><template v-if="mode === 'browse'"><button v-if="sourceDraft" type="button" class="quiet" :disabled="busy || disabled || !!sourceConflict" @click="loadSource"><FileInput :size="17"/>载入源码消费者</button><button type="button" class="quiet" :disabled="busy || disabled || !snapshot || !!snapshot.items.length" @click="open('create')"><Plus :size="17"/>添加消费者</button></template><button v-else type="button" class="quiet" :disabled="busy" @click="mode = 'browse'"><ArrowLeft :size="17"/>返回消费者</button><button v-if="mode === 'browse'" type="button" class="icon-button quiet" aria-label="刷新消费者" title="刷新消费者" :disabled="busy" @click="load(true)"><RefreshCw :size="18"/></button></div></div>
    <p v-if="sourceDraft && sourceConflict && snapshot && mode === 'browse'" class="meta" role="status">{{ sourceConflict }}</p>
    <p v-if="loading || targetLoading || pending" class="meta" role="status">{{ pending ? '消费者任务处理中' : targetLoading ? '正在读取目标列表' : '正在读取消费者' }}</p>
    <template v-if="mode === 'browse'">
      <div class="table-scroll"><table class="application-table"><thead><tr><th>类型与目标</th><th>配置</th><th>操作</th></tr></thead><tbody>
        <tr v-for="item in snapshot?.items || []" :key="item.consumer_id"><td>{{ item.type === 'worker' ? 'Worker' : item.type === 'http_pull' ? 'HTTP 拉取' : item.type }}<div class="mono">{{ item.script_name || item.consumer_id }}</div></td><td><span v-if="item.dead_letter_queue">死信：{{ item.dead_letter_queue }}</span><div v-for="(value,key) in item.settings" :key="key" class="meta">{{ settingsLabels[key] || key }}：{{ value === null ? '自动' : value }}</div></td><td><div class="row"><button type="button" class="icon-button quiet" :aria-label="`编辑消费者 ${item.consumer_id}`" title="编辑消费者" :disabled="busy || disabled || !item.editable || !canManage(item)" @click="open('edit', item)"><Settings2 :size="18"/></button><button type="button" class="icon-button quiet danger" :aria-label="`解除消费者 ${item.consumer_id}`" title="解除消费者" :disabled="busy || disabled || !canManage(item)" @click="open('delete', item)"><Unplug :size="18"/></button></div></td></tr>
        <tr v-if="!snapshot?.items.length && !loading"><td colspan="3" class="meta">{{ snapshot ? '暂无消费者' : '消费者列表尚未更新' }}</td></tr>
      </tbody></table></div>
    </template>
    <form v-else class="form-stack" @submit.prevent="submit">
      <fieldset class="settings-fields form-stack" :disabled="busy || disabled">
        <template v-if="mode !== 'delete'">
          <label>消费者类型<select v-model="draft.type" aria-label="消费者类型" :disabled="!!workerName"><option value="worker">Worker</option><option v-if="!workerName" value="http_pull">HTTP 拉取</option></select></label>
          <div class="section-title"><span class="meta">{{ mode === 'edit' ? '完整替换消费者配置' : '新建消费者配置' }}</span><button type="button" class="icon-button quiet" aria-label="刷新消费者目标" title="刷新目标列表" @click="loadTargets()"><RefreshCw :size="18"/></button></div>
          <label v-if="draft.type === 'worker'">消费 Worker<select v-model="draft.script" aria-label="消费 Worker" :disabled="!!workerName"><option value="">选择 Worker</option><option v-for="worker in targets?.workers || []" :key="worker.name" :value="worker.name">{{ worker.name }}</option></select></label>
          <label>死信队列<select v-model="draft.deadLetterId" aria-label="死信队列"><option value="">不设置</option><option v-for="target in targets?.queues.filter(item => item.queue_id !== queue.queue_id) || []" :key="target.queue_id" :value="target.queue_id">{{ target.queue_name }}</option></select></label>
          <label v-for="field in consumerNumberFields.filter(item => !item.type || item.type === draft.type)" :key="field.key">{{ field.label }}<input v-model="draft.settings[field.key]" type="number" :min="field.min" :max="field.max" step="1" placeholder="默认"/></label>
          <template v-if="draft.type === 'worker'"><label>并发模式<select v-model="draft.concurrency" aria-label="并发模式"><option value="default">默认</option><option value="automatic">自动</option><option value="fixed">固定上限</option></select></label><label v-if="draft.concurrency === 'fixed'">最大并发<input v-model="draft.maxConcurrency" type="number" min="1" max="250" step="1" required/></label></template>
          <p v-if="configuration.error && targets" class="meta" role="status">{{ configuration.error }}</p>
          <label v-if="risk" class="check-label"><input v-model="messageLoss" type="checkbox"/>确认无死信队列、更换死信或减少重试可能丢失失败消息</label>
        </template>
        <p v-else class="notice">解除消费者会停止此关联的消息投递，保留 Worker、队列及消息。</p>
        <label class="check-label"><input v-model="impact" type="checkbox"/>确认消费者变更影响消息投递，已暂停其他配置修改</label>
        <label>输入完整队列名称确认消费者操作<input v-model="confirmation" required autocomplete="off" spellcheck="false"/></label>
        <button type="submit" :class="mode === 'delete' ? 'danger' : 'primary'" :disabled="!ready"><Unplug v-if="mode === 'delete'" :size="18"/><Save v-else :size="18"/>{{ mode === 'create' ? '创建消费者' : mode === 'edit' ? '保存消费者配置' : '确认解除消费者' }}</button>
      </fieldset>
    </form>
  </section>
</template>

<style scoped>
.queue-consumers h3, .queue-consumers p { margin: 0; overflow-wrap: anywhere; }
.queue-consumers table { table-layout: fixed; }
.queue-consumers th:last-child { width: 100px; }
.queue-consumers td { overflow-wrap: anywhere; }
</style>
