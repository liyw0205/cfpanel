<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Plus, RefreshCw, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { validWorkerService } from '../workerServices.mjs'
import type { CloudApplication, WorkerServiceRow } from '../appTypes'

const props = withDefaults(defineProps<{ modelValue: WorkerServiceRow[]; accountId: string; provider?: 'workers' | 'pages'; disabled?: boolean }>(), { provider: 'workers' })
const emit = defineEmits<{ 'update:modelValue': [rows: WorkerServiceRow[]]; valid: [value: boolean] }>()
const items = ref<CloudApplication[]>([]), loading = ref(false), failed = ref(false), loaded = ref(false)
const active = computed(() => props.modelValue.some(row => row.action === 'set'))
const valid = computed(() => props.modelValue.length <= 100 && props.modelValue.every(row => row.action === 'keep' || row.editable && /^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(row.name.trim()) && (row.action === 'delete' || loaded.value && !loading.value && !failed.value && validWorkerService(row.service, row.entrypoint) && items.value.some(item => item.name === row.service))))
let request: AbortController | undefined
watch(valid, value => emit('valid', value), { immediate: true })
function change(index: number, patch: Partial<WorkerServiceRow>) { emit('update:modelValue', props.modelValue.map((row, i) => i === index ? { ...row, ...patch } : row)) }
function add() { emit('update:modelValue', [...props.modelValue, { name: '', service: '', entrypoint: '', action: 'set', existing: false, editable: true }]) }
async function load() {
  if (request) return
  const controller = new AbortController(), account = props.accountId, provider = props.provider
  request = controller; loading.value = true; failed.value = false
  try {
    const query = provider === 'pages' ? '?provider=pages' : ''
    const result = await api<{ items: CloudApplication[] }>(`apps/accounts/${encodeURIComponent(account)}/worker-services${query}`, 'GET', undefined, undefined, controller.signal)
    if (!controller.signal.aborted && account === props.accountId && provider === props.provider) { items.value = result.items; loaded.value = true }
  } catch (cause) { if (!controller.signal.aborted && account === props.accountId && provider === props.provider) { failed.value = true; reportError(cause) } }
  finally { if (request === controller) { request = undefined; loading.value = false } }
}
watch(active, value => { if (value && !loaded.value && !failed.value) void load() }, { immediate: true })
watch(() => `${props.accountId}:${props.provider}`, () => { request?.abort(); request = undefined; items.value = []; loaded.value = false; failed.value = false; loading.value = false; if (active.value) void load() })
onUnmounted(() => { request?.abort() })
</script>

<template>
  <div class="form-stack worker-service-bindings">
    <div class="section-title"><h3 class="subsection-title">服务绑定</h3><div class="row"><button type="button" class="icon-button quiet" title="刷新目标 Worker" aria-label="刷新目标 Worker" :disabled="disabled || loading" @click="load"><RefreshCw :size="18"/></button><button type="button" class="quiet" :disabled="disabled || modelValue.length >= 100" @click="add"><Plus :size="17"/>添加服务绑定</button></div></div>
    <div v-for="(row, index) in modelValue" :key="index" class="service-binding-row">
      <label>服务绑定名称<input :value="row.name" :readonly="row.existing" :disabled="disabled" required maxlength="64" pattern="[A-Za-z_][A-Za-z0-9_]{0,63}" autocomplete="off" spellcheck="false" @input="change(index, { name: ($event.target as HTMLInputElement).value })"/></label>
      <label>服务绑定操作<select :value="row.action" aria-label="服务绑定操作" :disabled="disabled || !row.editable" @change="change(index, { action: ($event.target as HTMLSelectElement).value as WorkerServiceRow['action'] })"><option v-if="row.existing" value="keep">保留</option><option value="set">{{ row.existing ? '更换服务' : '绑定' }}</option><option v-if="row.existing" value="delete">解除绑定</option></select></label>
      <button v-if="!row.existing" type="button" class="icon-button quiet danger" title="移除新增服务绑定" :aria-label="`移除第 ${index + 1} 个服务绑定`" :disabled="disabled" @click="emit('update:modelValue', modelValue.filter((_, i) => i !== index))"><Trash2 :size="18"/></button>
      <template v-if="row.action === 'set'">
        <label class="service-target">目标 Worker<select :value="row.service" aria-label="目标 Worker" :disabled="disabled || loading || failed" required @change="change(index, { service: ($event.target as HTMLSelectElement).value })"><option value="">{{ loading ? '正在读取目标' : '选择目标 Worker' }}</option><option v-if="row.service && !items.some(item => item.name === row.service)" :value="row.service" disabled>{{ row.service }}（未在列表中）</option><option v-for="item in items" :key="item.name" :value="item.name">{{ item.name }}</option></select></label>
        <label class="service-entrypoint">命名入口<input :value="row.entrypoint" :disabled="disabled" maxlength="64" pattern="[A-Za-z_][A-Za-z0-9_]{0,63}" placeholder="默认入口" autocomplete="off" spellcheck="false" @input="change(index, { entrypoint: ($event.target as HTMLInputElement).value })"/></label>
      </template>
      <p v-else class="service-summary meta mono">{{ row.service || '未知目标' }}{{ row.entrypoint ? ` · ${row.entrypoint}` : '' }}{{ row.environment ? ` · ${row.environment}` : '' }}{{ row.editable ? '' : ' · 扩展配置保持原样' }}</p>
    </div>
    <p v-if="!modelValue.length" class="meta">没有服务绑定</p>
    <p v-if="failed" class="meta" role="status">目标列表尚未更新</p>
    <p v-else-if="active && loaded && !loading && !items.length" class="meta">当前账号没有可用的目标 Worker</p>
    <p v-if="modelValue.some(row => row.action === 'delete')" class="notice">解除绑定不会删除目标 Worker。</p>
  </div>
</template>

<style scoped>
.worker-service-bindings, .service-binding-row label { min-width: 0; }
.service-binding-row { display: grid; grid-template-columns: minmax(0,1fr) minmax(0,1fr) 40px; align-items: end; gap: 12px; padding-block: 12px; border-bottom: 1px solid var(--line); }
.service-target { grid-column: 1; }
.service-entrypoint { grid-column: 2 / -1; }
.service-summary { grid-column: 1 / -1; overflow-wrap: anywhere; }
@media (max-width: 600px) { .service-binding-row > label:first-child { grid-column: 1 / -1; } .service-target, .service-entrypoint { grid-column: 1 / -1; } }
</style>
