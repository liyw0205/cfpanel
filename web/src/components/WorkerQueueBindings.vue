<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Plus, RefreshCw, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import { validWorkerQueueName, validWorkerQueueDelay, workerQueueDelayLabel } from '../workerQueues.mjs'
import type { WorkerQueueRow } from '../appTypes'
import type { Queue, QueuesSnapshot } from '../queueTypes'

const props = defineProps<{ modelValue: WorkerQueueRow[]; accountId: string; reserved: string[]; disabled?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [rows: WorkerQueueRow[]]; valid: [value: boolean] }>()
const items = ref<Queue[]>([]), loaded = ref(false), loading = ref(false), failed = ref(false)
const active = computed(() => props.modelValue.some(row => row.action === 'set'))
const nameConflict = computed(() => {
  const names = props.modelValue.map(row => row.name.trim()).filter(Boolean)
  return new Set(names).size !== names.length || names.some(name => props.reserved.includes(name))
})
const valid = computed(() => !nameConflict.value && props.modelValue.length <= 100 && props.modelValue.every(row => row.action === 'keep' || row.editable && /^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(row.name.trim()) && (row.action === 'delete' || loaded.value && !loading.value && !failed.value && validWorkerQueueName(row.queueName) && validWorkerQueueDelay(row.deliveryDelay) && items.value.some(item => item.queue_id === row.queueId && item.queue_name === row.queueName))))
let request: AbortController | undefined
watch(valid, value => emit('valid', value), { immediate: true })
function change(index: number, patch: Partial<WorkerQueueRow>) { emit('update:modelValue', props.modelValue.map((row, i) => i === index ? { ...row, ...patch } : row)) }
function select(index: number, id: string) { change(index, { queueId: id, queueName: items.value.find(item => item.queue_id === id)?.queue_name || '' }) }
function resolveNames() {
  const rows = props.modelValue.map(row => {
    if (row.action !== 'set' || row.queueId || !row.queueName) return row
    const matches = items.value.filter(item => item.queue_name === row.queueName)
    return matches.length === 1 ? { ...row, queueId: matches[0]!.queue_id } : row
  })
  if (rows.some((row, i) => row !== props.modelValue[i])) emit('update:modelValue', rows)
}
async function load(manual = false) {
  if (request) return
  const controller = new AbortController(), account = props.accountId
  request = controller; loading.value = true; failed.value = false
  try {
    const result = await api<QueuesSnapshot>(`apps/accounts/${encodeURIComponent(account)}/queues?provider=workers`, 'GET', undefined, undefined, controller.signal)
    if (!controller.signal.aborted && account === props.accountId) { items.value = result.items; loaded.value = true; resolveNames(); if (manual) notify('队列列表刷新成功') }
  } catch (cause) { if (!controller.signal.aborted && account === props.accountId) { failed.value = true; reportError(cause) } }
  finally { if (request === controller) { request = undefined; loading.value = false } }
}
watch(() => props.modelValue, () => { if (loaded.value && !failed.value && !loading.value) resolveNames() }, { deep: true })
watch(active, value => { if (value && !loaded.value && !failed.value) void load() }, { immediate: true })
watch(() => props.accountId, () => { request?.abort(); request = undefined; items.value = []; loaded.value = failed.value = loading.value = false; if (active.value) void load() })
onUnmounted(() => { request?.abort() })
</script>

<template>
  <div class="form-stack worker-queue-bindings">
    <div class="section-title"><h3 class="subsection-title">队列生产者绑定</h3><div class="row"><button type="button" class="icon-button quiet" title="刷新队列列表" aria-label="刷新队列列表" :disabled="disabled || loading" @click="load(true)"><RefreshCw :size="18"/></button><button type="button" class="quiet" :disabled="disabled || modelValue.length >= 100" @click="emit('update:modelValue', [...modelValue, { name: '', queueName: '', queueId: '', action: 'set', existing: false, editable: true }])"><Plus :size="17"/>添加队列绑定</button></div></div>
    <div v-for="(row, index) in modelValue" :key="index" class="queue-binding-row">
      <label>队列绑定名称<input :value="row.name" :readonly="row.existing" :disabled="disabled" required maxlength="64" pattern="[A-Za-z_][A-Za-z0-9_]{0,63}" autocomplete="off" spellcheck="false" @input="change(index, { name: ($event.target as HTMLInputElement).value })"/></label>
      <label>队列绑定操作<select :value="row.action" aria-label="队列绑定操作" :disabled="disabled || !row.editable" @change="change(index, { action: ($event.target as HTMLSelectElement).value as WorkerQueueRow['action'] })"><option v-if="row.existing" value="keep">保留</option><option value="set">{{ row.existing ? '修改绑定' : '绑定' }}</option><option v-if="row.existing" value="delete">解除绑定</option></select></label>
      <button v-if="!row.existing" type="button" class="icon-button quiet danger" title="移除新增队列绑定" :aria-label="`移除第 ${index + 1} 个队列绑定`" :disabled="disabled" @click="emit('update:modelValue', modelValue.filter((_, i) => i !== index))"><Trash2 :size="18"/></button>
      <label v-if="row.action === 'set'" class="queue-binding-target">目标队列<select :value="row.queueId" aria-label="目标队列" :disabled="disabled || loading || failed" required @change="select(index, ($event.target as HTMLSelectElement).value)"><option value="">{{ loading ? '正在读取队列' : row.queueName ? `${row.queueName}（待选择）` : '选择已有队列' }}</option><option v-if="row.queueId && !items.some(item => item.queue_id === row.queueId && item.queue_name === row.queueName)" :value="row.queueId" disabled>{{ row.queueName }}（已变化）</option><option v-for="item in items" :key="item.queue_id" :value="item.queue_id" :disabled="!validWorkerQueueName(item.queue_name)">{{ item.queue_name }} · {{ item.queue_id }}</option></select></label>
      <template v-if="row.action === 'set'">
        <label>投递延迟<select :value="row.deliveryDelay === undefined ? 'default' : 'override'" aria-label="队列投递延迟模式" :disabled="disabled" @change="change(index, { deliveryDelay: ($event.target as HTMLSelectElement).value === 'default' ? undefined : 0 })"><option value="default">使用队列默认值</option><option value="override">覆盖延迟</option></select></label>
        <label v-if="row.deliveryDelay !== undefined">延迟秒数<input :value="row.deliveryDelay" type="number" min="0" max="86400" step="1" required aria-label="队列投递延迟秒数" :disabled="disabled" @input="change(index, { deliveryDelay: ($event.target as HTMLInputElement).valueAsNumber })"/></label>
      </template>
      <p class="queue-binding-summary meta mono">{{ row.queueName || '未选择队列' }} · {{ workerQueueDelayLabel(row.deliveryDelay) }}{{ row.editable ? '' : ' · 扩展配置保持原样' }}</p>
    </div>
    <p v-if="!modelValue.length" class="meta">没有队列生产者绑定</p>
    <p v-if="nameConflict" class="notice error-notice" role="status">队列绑定名称重复或与其他配置冲突</p>
    <p v-if="loading" class="meta" role="status">正在读取队列列表</p>
    <p v-else-if="failed" class="meta" role="status">队列列表尚未更新</p>
    <p v-else-if="active && loaded && !items.length" class="meta">当前账号没有可用的队列</p>
    <p v-if="modelValue.some(row => row.action === 'delete')" class="notice">解除绑定保留队列及其中的消息。</p>
  </div>
</template>

<style scoped>
.worker-queue-bindings, .queue-binding-row label { min-width: 0; }
.queue-binding-row { display: grid; grid-template-columns: minmax(0,1fr) minmax(0,1fr) 40px; align-items: end; gap: 12px; padding: 12px; border: 1px solid var(--line); border-radius: 8px; }
.queue-binding-target, .queue-binding-summary { grid-column: 1 / -1; }
.queue-binding-target select { width: 100%; min-width: 0; }
.queue-binding-summary { overflow-wrap: anywhere; }
@media (max-width: 600px) { .queue-binding-row > label:first-child { grid-column: 1 / -1; } }
</style>
