<script setup lang="ts">
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import { Database, Plus, RefreshCw, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import { reportError } from '../feedback'
import type { WorkerResource, WorkerResourceRow } from '../appTypes'
import type { Task } from '../types'
import ResourceCreateDialog from './ResourceCreateDialog.vue'
import ResourceManagerDialog from './ResourceManagerDialog.vue'

const props = defineProps<{ modelValue: WorkerResourceRow[]; accountId: string; tasks: Task[]; disabled?: boolean; provider?: 'workers' | 'pages' }>()
const emit = defineEmits<{ 'update:modelValue': [rows: WorkerResourceRow[]]; valid: [valid: boolean]; busy: [value: boolean]; changed: [task?: Task, message?: string] }>()
const creating = ref(false), creatingIndex = ref(-1), creatingType = ref('kv_namespace'), creatingScope = ref('')
const managing = ref(false)
const lists = reactive<Record<string, WorkerResource[]>>({}), errors = reactive<Record<string, string>>({}), loading = reactive<Record<string, boolean>>({})
const requests = new Map<string, AbortController>()
let disposed = false
const types = [{value:'kv_namespace',label:'KV'}, {value:'d1',label:'D1'}, {value:'r2_bucket',label:'R2'}]
const key = (row: WorkerResourceRow) => `${row.type}:${row.jurisdiction}`
const active = computed(() => [...new Set(props.modelValue.filter(row => row.action === 'set').map(key))])
const valid = computed(() => props.modelValue.every(row => row.action !== 'set' || !loading[key(row)] && !errors[key(row)] && lists[key(row)]?.some(item => item.id === row.resource)))
watch(valid, value => emit('valid', value), { immediate: true })

function change(index: number, patch: Partial<WorkerResourceRow>) {
  emit('update:modelValue', props.modelValue.map((row, i) => i === index ? {...row,...patch} : row))
}
function add() {
  emit('update:modelValue', [...props.modelValue, {name:'',type:'kv_namespace',resource:'',jurisdiction:'',action:'set',existing:false,editable:true}])
}
function openCreate(index = -1) {
  const row = props.modelValue[index]
  creatingIndex.value = index; creatingType.value = row?.type || 'kv_namespace'; creatingScope.value = row?.jurisdiction || ''; creating.value = true
}
async function created(resource: WorkerResource) {
  const account = props.accountId, provider = props.provider
  const scope = `${resource.type}:${resource.jurisdiction || ''}`
  requests.get(scope)?.abort(); requests.delete(scope)
  await load(scope)
  if (disposed || props.accountId !== account || props.provider !== provider) return
  const row = props.modelValue[creatingIndex.value]
  if (row && row.action === 'set' && row.type === resource.type && row.jurisdiction === (resource.jurisdiction || '')) change(creatingIndex.value, {resource: resource.id})
}
async function load(scope: string) {
  if (requests.has(scope)) return
  const controller = new AbortController(), account = props.accountId, provider = props.provider || 'workers'
  requests.set(scope, controller); loading[scope] = true; errors[scope] = ''
  const [type = '', jurisdiction = ''] = scope.split(':')
  const query = new URLSearchParams({ type, jurisdiction, provider })
  try {
    const result = await api<{items:WorkerResource[]}>(`apps/accounts/${encodeURIComponent(account)}/resources?${query}`, 'GET', undefined, undefined, controller.signal)
    if (!controller.signal.aborted && props.accountId === account && (props.provider || 'workers') === provider) lists[scope] = result.items
  } catch (cause) { if (!controller.signal.aborted && props.accountId === account && (props.provider || 'workers') === provider) { errors[scope] = presentError(cause); reportError(cause) } }
  finally { if (requests.get(scope) === controller) { requests.delete(scope); loading[scope] = false } }
}
watch(() => [props.accountId, props.provider], () => {
  managing.value = false
  creating.value = false
  for (const controller of requests.values()) controller.abort()
  requests.clear()
  for (const state of [lists, errors, loading]) for (const name of Object.keys(state)) delete state[name]
  for (const scope of active.value) void load(scope)
})
watch(active, scopes => { for (const scope of scopes) if (!lists[scope] && !errors[scope]) void load(scope) }, { immediate: true })
onUnmounted(() => { disposed = true; for (const controller of requests.values()) controller.abort() })
</script>

<template>
  <div class="form-stack worker-resource-bindings">
    <div class="section-title"><h3 class="subsection-title">资源绑定</h3><div class="row"><button type="button" class="icon-button quiet" title="云端资源管理" aria-label="云端资源管理" :disabled="disabled" @click="managing = true"><Database :size="18"/></button><button type="button" class="quiet" :disabled="disabled" @click="openCreate()"><Plus :size="17"/>新建资源</button><button type="button" class="quiet" :disabled="disabled || modelValue.length >= 100" @click="add"><Plus :size="17"/>添加资源绑定</button></div></div>
    <div v-for="(row,index) in modelValue" :key="index" class="resource-binding-row">
      <label>绑定名称<input :value="row.name" :readonly="row.existing" :disabled="disabled" required maxlength="64" pattern="[A-Za-z_][A-Za-z0-9_]{0,63}" autocomplete="off" spellcheck="false" @input="change(index,{name:($event.target as HTMLInputElement).value})"/></label>
      <label>资源类型<select :value="row.type" aria-label="资源类型" :disabled="disabled || row.existing" @change="change(index,{type:($event.target as HTMLSelectElement).value,resource:'',jurisdiction:''})"><option v-for="type in types" :key="type.value" :value="type.value">{{ type.label }}</option></select></label>
      <label>操作<select :value="row.action" aria-label="操作" :disabled="disabled || !row.editable" @change="change(index,{action:($event.target as HTMLSelectElement).value as WorkerResourceRow['action']})"><option v-if="row.existing" value="keep">保留</option><option value="set">{{ row.existing ? '更换资源' : '绑定' }}</option><option v-if="row.existing" value="delete">解除绑定</option></select></label>
      <button v-if="!row.existing" type="button" class="icon-button quiet danger" :disabled="disabled" :aria-label="`移除第 ${index+1} 个资源绑定`" title="移除新增绑定" @click="emit('update:modelValue',modelValue.filter((_,i)=>i!==index))"><Trash2 :size="18"/></button>
      <div v-if="row.action === 'set'" class="resource-selection form-stack">
        <label v-if="row.type === 'r2_bucket'">R2 管辖区域<select :value="row.jurisdiction" aria-label="R2 管辖区域" :disabled="disabled" @change="change(index,{jurisdiction:($event.target as HTMLSelectElement).value,resource:''})"><option value="">默认</option><option value="eu">欧盟 (eu)</option><option value="us">美国 (us)</option><option value="fedramp">FedRAMP</option><option value="fedramp-high">FedRAMP High</option></select></label>
        <div class="resource-choice">
          <label>选择资源<select :value="row.resource" aria-label="选择资源" :disabled="disabled || loading[key(row)] || !!errors[key(row)]" required @change="change(index,{resource:($event.target as HTMLSelectElement).value})"><option value="">{{ loading[key(row)] ? '正在读取资源' : '选择资源' }}</option><option v-if="row.resource && !lists[key(row)]?.some(item=>item.id===row.resource)" :value="row.resource" disabled>{{ row.resource }}（未在列表中）</option><option v-for="item in lists[key(row)] || []" :key="item.id" :value="item.id">{{ item.name }}{{ item.name === item.id ? '' : ` · ${item.id}` }}</option></select></label>
          <button type="button" class="icon-button quiet" title="刷新资源列表" aria-label="刷新资源列表" :disabled="disabled || loading[key(row)]" @click="load(key(row))"><RefreshCw :size="18"/></button>
          <button type="button" class="icon-button quiet" title="新建此类资源" aria-label="新建此类资源" :disabled="disabled" @click="openCreate(index)"><Plus :size="18"/></button>
        </div>
        <p v-if="errors[key(row)]" class="meta">资源列表尚未更新</p>
        <p v-else-if="!loading[key(row)] && lists[key(row)]?.length === 0" class="meta">此账号与区域没有可用资源</p>
      </div>
      <p v-else class="resource-selection meta mono">{{ row.resource || '未知资源' }}{{ row.jurisdiction ? ` · ${row.jurisdiction}` : '' }}{{ row.editable ? '' : ' · 扩展配置保持原样' }}</p>
    </div>
    <p v-if="!modelValue.length" class="meta">没有 KV、D1 或 R2 绑定</p>
    <p v-if="modelValue.some(row=>row.action==='delete')" class="notice">解除绑定保留资源及其中的数据。</p>
    <ResourceCreateDialog v-if="creating" :account-id="accountId" :provider="provider || 'workers'" :tasks="tasks" :disabled="disabled" :type="creatingType" :jurisdiction="creatingScope" @close="creating = false" @busy="emit('busy', $event)" @changed="(task, message) => emit('changed', task, message)" @created="created"/>
    <ResourceManagerDialog v-if="managing" :key="`${accountId}:${provider}`" :account-id="accountId" :provider="provider || 'workers'" :tasks="tasks" :disabled="disabled" @close="managing = false" @busy="emit('busy',$event)" @changed="(task,message) => emit('changed',task,message)"/>
  </div>
</template>

<style scoped>
.resource-binding-row { display: grid; grid-template-columns: minmax(0,1.4fr) minmax(0,1fr) minmax(0,1fr) 40px; gap: 12px; align-items: end; padding-block: 12px; border-bottom: 1px solid var(--line); }
.resource-binding-row label { min-width: 0; }
.resource-selection { grid-column: 1 / -1; overflow-wrap: anywhere; }
.resource-choice { display: grid; grid-template-columns: minmax(0,1fr) 40px 40px; gap: 12px; align-items: end; }
@media (max-width:600px) { .resource-binding-row { grid-template-columns: minmax(0,1fr) minmax(0,1fr) 40px; } .resource-binding-row > label:first-child { grid-column:1 / -1; } }
</style>
