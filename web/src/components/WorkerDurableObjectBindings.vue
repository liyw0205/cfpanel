<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Plus, RefreshCw, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { validWorkerDurableObject } from '../workerDurableObjects.mjs'
import type { WorkerDurableObjectRow, WorkerNamespace } from '../appTypes'

const props = defineProps<{ modelValue: WorkerDurableObjectRow[]; accountId: string; workerName: string; reserved: string[]; disabled?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [rows: WorkerDurableObjectRow[]]; valid: [value: boolean] }>()
const items = ref<WorkerNamespace[]>([]), loading = ref(false), failed = ref(false), loaded = ref(false)
const active = computed(() => props.modelValue.some(row => row.action === 'set'))
const nameConflict = computed(() => {
  const names = props.modelValue.filter(row => row.action !== 'delete').map(row => row.name.trim()).filter(Boolean)
  return new Set(names).size !== names.length || names.some(name => props.reserved.includes(name))
})
const valid = computed(() => {
  const names = props.modelValue.filter(row => row.action !== 'delete').map(row => row.name.trim())
  return props.modelValue.length <= 100 && new Set(names).size === names.length && !names.some(name => props.reserved.includes(name)) && props.modelValue.every(row => row.action === 'keep' || row.editable && /^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(row.name.trim()) && (row.action === 'delete' || loaded.value && !loading.value && !failed.value && validWorkerDurableObject(row.namespaceId, row.className, row.scriptName) && items.value.some(item => item.id === row.namespaceId && item.class === row.className && item.script === (row.scriptName || props.workerName))))
})
let request: AbortController | undefined
watch(valid, value => emit('valid', value), { immediate: true })
function change(index: number, patch: Partial<WorkerDurableObjectRow>) { emit('update:modelValue', props.modelValue.map((row, i) => i === index ? { ...row, ...patch } : row)) }
function select(index: number, id: string) {
  const item = items.value.find(item => item.id === id)
  change(index, { namespaceId: id, className: item?.class || '', scriptName: item?.script === props.workerName ? '' : item?.script || '' })
}
function add() { emit('update:modelValue', [...props.modelValue, { name: '', namespaceId: '', className: '', scriptName: '', action: 'set', existing: false, editable: true }]) }
async function load() {
  if (request) return
  const controller = new AbortController(), account = props.accountId
  request = controller; loading.value = true; failed.value = false
  try {
    const result = await api<{ items: WorkerNamespace[] }>(`apps/accounts/${encodeURIComponent(account)}/worker-durable-objects`, 'GET', undefined, undefined, controller.signal)
    if (!controller.signal.aborted && account === props.accountId) { items.value = result.items; loaded.value = true }
  } catch (cause) { if (!controller.signal.aborted && account === props.accountId) { failed.value = true; reportError(cause) } }
  finally { if (request === controller) { request = undefined; loading.value = false } }
}
watch(active, value => { if (value && !loaded.value && !failed.value) void load() }, { immediate: true })
watch(() => props.accountId, () => { request?.abort(); request = undefined; items.value = []; loaded.value = false; failed.value = false; loading.value = false; if (active.value) void load() })
onUnmounted(() => { request?.abort() })
</script>

<template>
  <div class="form-stack worker-durable-object-bindings">
    <div class="section-title"><h3 class="subsection-title">Durable Objects</h3><div class="row"><button type="button" class="icon-button quiet" title="刷新命名空间" aria-label="刷新命名空间" :disabled="disabled || loading" @click="load"><RefreshCw :size="18"/></button><button type="button" class="quiet" :disabled="disabled || modelValue.length >= 100" @click="add"><Plus :size="17"/>添加 DO 绑定</button></div></div>
    <div v-for="(row, index) in modelValue" :key="index" class="durable-object-row">
      <label>DO 绑定名称<input :value="row.name" :readonly="row.existing" :disabled="disabled" required maxlength="64" pattern="[A-Za-z_][A-Za-z0-9_]{0,63}" autocomplete="off" spellcheck="false" @input="change(index, { name: ($event.target as HTMLInputElement).value })"/></label>
      <label>DO 绑定操作<select :value="row.action" aria-label="DO 绑定操作" :disabled="disabled || !row.editable" @change="change(index, { action: ($event.target as HTMLSelectElement).value as WorkerDurableObjectRow['action'] })"><option v-if="row.existing" value="keep">保留</option><option value="set">{{ row.existing ? '更换命名空间' : '绑定' }}</option><option v-if="row.existing" value="delete">解除绑定</option></select></label>
      <button v-if="!row.existing" type="button" class="icon-button quiet danger" title="移除新增 DO 绑定" :aria-label="`移除第 ${index + 1} 个 DO 绑定`" :disabled="disabled" @click="emit('update:modelValue', modelValue.filter((_, i) => i !== index))"><Trash2 :size="18"/></button>
      <label v-if="row.action === 'set'" class="durable-object-target">DO 命名空间<select :value="row.namespaceId" aria-label="DO 命名空间" :disabled="disabled || loading || failed" required @change="select(index, ($event.target as HTMLSelectElement).value)"><option value="">{{ loading ? '正在读取命名空间' : '选择已有命名空间' }}</option><option v-if="row.namespaceId && !items.some(item => item.id === row.namespaceId)" :value="row.namespaceId" disabled>{{ row.namespaceId }}（未在列表中）</option><option v-for="item in items" :key="item.id" :value="item.id" :disabled="!validWorkerDurableObject(item.id, item.class, item.script)">{{ item.script }} / {{ item.class }} · {{ item.id }}</option></select></label>
      <p class="durable-object-summary meta mono">{{ row.scriptName || workerName || '当前 Worker' }}{{ row.className ? ` / ${row.className}` : '' }}{{ row.namespaceId ? ` · ${row.namespaceId}` : '' }}{{ row.editable ? '' : ' · 扩展配置保持原样' }}</p>
    </div>
    <p v-if="!modelValue.length" class="meta">没有 Durable Object 绑定</p>
    <p v-if="nameConflict" class="notice error-notice" role="status">DO 绑定名称重复或与其他配置冲突</p>
    <p v-if="loading" class="meta" role="status">正在读取命名空间</p>
    <p v-else-if="failed" class="meta" role="status">命名空间列表尚未更新</p>
    <p v-else-if="active && loaded && !items.length" class="meta">当前账号没有可用的命名空间</p>
    <p v-if="modelValue.some(row => row.action === 'delete')" class="notice">解除绑定保留命名空间及其中的数据。</p>
  </div>
</template>

<style scoped>
.worker-durable-object-bindings, .durable-object-row label { min-width: 0; }
.durable-object-row { display: grid; grid-template-columns: minmax(0,1fr) minmax(0,1fr) 40px; align-items: end; gap: 12px; padding: 12px; border: 1px solid var(--line); border-radius: 8px; }
.durable-object-target, .durable-object-summary { grid-column: 1 / -1; }
.durable-object-target select { width: 100%; min-width: 0; }
.durable-object-summary { overflow-wrap: anywhere; }
@media (max-width: 600px) { .durable-object-row > label:first-child { grid-column: 1 / -1; } }
</style>
