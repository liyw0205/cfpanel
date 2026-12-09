<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Plus, ShieldCheck, Trash2, Upload } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import EditorDialog from './EditorDialog.vue'
import WorkerBundleEditor from './WorkerBundleEditor.vue'
import type { WorkerBundle, WorkerResourceRow, WorkerAssets, WorkerServiceRow, WorkerDurableObjectRow, WorkerDurableObjectClass, WorkerQueueRow, WorkerNamespace } from '../appTypes'
import WorkerResourceBindings from './WorkerResourceBindings.vue'
import WorkerServiceBindings from './WorkerServiceBindings.vue'
import WorkerQueueBindings from './WorkerQueueBindings.vue'
import { workerQueueChanges } from '../workerQueues.mjs'
import WorkerDurableObjectBindings from './WorkerDurableObjectBindings.vue'
import WorkerDurableObjectClasses from './WorkerDurableObjectClasses.vue'
import { workerDurableObjectClasses } from '../workerDurableObjectClasses.mjs'
import { workerDurableObjectChanges } from '../workerDurableObjects.mjs'
import { workerServiceChanges } from '../workerServices.mjs'
import { workerSourceDraft } from '../workerSourceDraft.mjs'
import { workerVariableDraftError } from '../sourceVariables.mjs'
import WorkerAssetsInput from './WorkerAssetsInput.vue'
import { validateBundle } from '../workerBundle.mjs'
import type { SourceBuildReceipt, SourceBuildResult } from '../sourceBuildTypes'
import SourceBuildAssociation from './SourceBuildAssociation.vue'

type BindingInput = { name: string; type: 'plain_text' | 'secret_text' | 'json'; value: string }
const props = defineProps<{ accountId: string; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string]; close: [] }>()

const name = ref(''), confirmName = ref(''), source = ref(''), compatibilityDate = ref(new Date().toISOString().slice(0, 10))
const flags = ref(''), bindings = ref<BindingInput[]>([]), submitting = ref(false), taskId = ref(''), error = ref('')
const fileInput = ref<HTMLInputElement>()
const pending = ref(false)
const sourceMode = ref<'source' | 'bundle'>('source'), bundleBusy = ref(false)
const sourceLoading = ref(false)
let sourceRequest: AbortController | undefined, sourceDisposed = false
const bundle = ref<WorkerBundle>({ mainModule: '', modules: [] })
const buildReceipt = ref<SourceBuildReceipt>()
watch(sourceMode, () => { buildReceipt.value = undefined }, { flush: 'sync' })
const resources = ref<WorkerResourceRow[]>([]), resourcesValid = ref(true)
const resourcesBusy = ref(false)
const services = ref<WorkerServiceRow[]>([]), servicesValid = ref(true)
const queues = ref<WorkerQueueRow[]>([]), queuesValid = ref(true)
const queueReserved = computed(() => [...bindings.value, ...resources.value, ...services.value, ...durableObjects.value, ...classes.value].map(row => row.name.trim()).concat(assets.value?.binding || '').filter(Boolean))
const durableObjects = ref<WorkerDurableObjectRow[]>([]), durableObjectsValid = ref(true)
const classes = ref<WorkerDurableObjectClass[]>([]), classesValid = ref(true)
const otherBindingNames = computed(() => [...bindings.value, ...resources.value, ...services.value, ...queues.value].map(row => row.name.trim()).concat(assets.value?.binding || '').filter(Boolean))
const durableObjectReserved = computed(() => [...otherBindingNames.value, ...classes.value.map(row => row.name.trim()).filter(Boolean)])
const classReserved = computed(() => [...otherBindingNames.value, ...durableObjects.value.map(row => row.name.trim()).filter(Boolean)])
const bindingCount = computed(() => bindings.value.length + resources.value.length + services.value.length + queues.value.length + durableObjects.value.length + (assets.value?.binding ? 1 : 0))
const assets = ref<WorkerAssets>(), assetsBusy = ref(false), assetsValid = ref(true)
const variablesError = computed(() => workerVariableDraftError(bindings.value))
const sourceValid = computed(() => sourceMode.value === 'source' ? !!source.value.trim() : !validateBundle(bundle.value))
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const busy = computed(() => props.maintenance || submitting.value || pending.value || bundleBusy.value || assetsBusy.value || resourcesBusy.value || sourceLoading.value)
let finishedTask = ''
let requestKey = '', requestBody = ''

async function loadFile(event: Event) {
  const input = event.target as HTMLInputElement, file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (file.size > 16 * 1024 * 1024) { error.value = 'JavaScript 文件不能超过 16 MiB'; return }
  try { source.value = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer()); error.value = '' }
  catch { error.value = '无法读取文件，请选择 UTF-8 JavaScript 文件' }
}

function addBinding() { bindings.value.push({ name: '', type: 'plain_text', value: '' }) }
async function acceptBuild(result: SourceBuildResult, includeServices = false, includeQueues = false, includeResources = false, includeVariables = false, includeDurableObjects = false) {
  if (sourceLoading.value || sourceDisposed || props.maintenance) return
  const controller = new AbortController(), account = props.accountId, workerName = name.value.trim()
  sourceRequest = controller; sourceLoading.value = true
  const timeout = setTimeout(() => controller.abort(), 10000)
  try {
    const namespaces = includeDurableObjects && result.receipt.params.durableObjects?.length ? (await api<{ items: WorkerNamespace[] }>(`apps/accounts/${encodeURIComponent(account)}/worker-durable-objects`, 'GET', undefined, undefined, controller.signal)).items : []
    if (sourceDisposed || controller.signal.aborted) return
    if (account !== props.accountId || workerName !== name.value.trim()) throw new Error('目标账号或 Worker 名称已变化，请重新载入源码草稿')
    const draft = workerSourceDraft(result, includeServices, { services: services.value, queues: queues.value, resources: resources.value, variables: bindings.value.map(row => ({ ...row, action: 'set', existing: false })), bindings: [], durableObjects: durableObjects.value, classes: classes.value, namespaces, workerName, assetsBinding: assets.value?.binding }, includeQueues, includeResources, includeVariables, includeDurableObjects)
    bundle.value = draft.bundle
    services.value = draft.services
    queues.value = draft.queues
    resources.value = draft.resources
    durableObjects.value = draft.durableObjects
    bindings.value = draft.variables.map(({ name, type, value }) => ({ name, type, value }))
    if (draft.assets) assets.value = draft.assets
    buildReceipt.value = draft.receipt
    compatibilityDate.value = draft.receipt.params.compatibilityDate
    flags.value = (draft.receipt.params.compatibilityFlags || []).join(', ')
  } catch (cause) { if (!sourceDisposed) reportError(controller.signal.aborted ? new Error('读取 DO 命名空间超时，原草稿未改变，请稍后重试') : cause) }
  finally { clearTimeout(timeout); if (sourceRequest === controller) sourceRequest = undefined; sourceLoading.value = false }
}
function close() { if (!busy.value) emit('close') }

async function submit() {
  if (busy.value || variablesError.value || !resourcesValid.value || !servicesValid.value || !queuesValid.value || !durableObjectsValid.value || !classesValid.value || !assetsValid.value) return
  submitting.value = true
  error.value = ''
  const body = {
    name: name.value.trim(), confirmName: confirmName.value,
    ...(sourceMode.value === 'bundle' ? { bundle: bundle.value, sourceBuildId: buildReceipt.value?.buildId } : { source: source.value }),
    compatibilityDate: compatibilityDate.value,
    compatibilityFlags: flags.value.split(',').map(value => value.trim()).filter(Boolean),
    bindings: [...bindings.value.map(binding => ({ ...binding, name: binding.name.trim() })), ...resources.value.map(row=>({name:row.name.trim(),type:row.type,resource:row.resource,jurisdiction:row.jurisdiction})), ...workerServiceChanges(services.value).map(({ action, ...binding }) => ({ ...binding, type: 'service' })), ...workerQueueChanges(queues.value).map(({ action, ...binding }) => ({ ...binding, type: 'queue' })), ...workerDurableObjectChanges(durableObjects.value).map(({ action, ...binding }) => ({ ...binding, type: 'durable_object_namespace' }))],
    ...(assets.value ? { assets: assets.value } : {}),
    ...(classes.value.length ? { durableObjectClasses: workerDurableObjectClasses(classes.value) } : {}),
  }
  try {
    if ('source' in body && new TextEncoder().encode(body.source).length > 16 * 1024 * 1024) throw new Error('JavaScript 文件不能超过 16 MiB')
    if ('bundle' in body && validateBundle(body.bundle)) throw new Error(validateBundle(body.bundle))
    const serialized = JSON.stringify(body)
    if (!requestKey || serialized !== requestBody) { requestBody = serialized; requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('') }
    const result = await api<Task>(`apps/accounts/${encodeURIComponent(props.accountId)}/workers`, 'POST', body, requestKey)
    taskId.value = result.taskId
    pending.value = activeTaskStates.includes(result.state)
    for (const binding of bindings.value) if (binding.type === 'secret_text') binding.value = ''
    requestKey = ''; requestBody = ''
    emit('changed', result, 'Worker 部署任务已创建')
    if (!activeTaskStates.includes(result.state)) finish(result)
  } catch (cause) {
    error.value = presentError(cause)
  } finally {
    submitting.value = false
  }
}

function finish(result: Task) {
  if (!result.taskId || finishedTask === result.taskId) return
  finishedTask = result.taskId
  pending.value = false
  if (result.state === 'succeeded') {
    emit('changed', result)
    emit('close')
  } else if (result.result?.verifyRequired === true) {
    emit('close')
  } else {
    error.value = result.error ? presentError(result.error) : '操作未完成，请查看日志。'
  }
}

watch(task, result => {
  if (result && !activeTaskStates.includes(result.state)) finish(result)
})

onUnmounted(() => { sourceDisposed = true; sourceRequest?.abort(); for (const binding of bindings.value) binding.value = ''; assets.value = undefined; requestBody = '' })
</script>

<template>
  <EditorDialog title="新建 Worker" :busy="busy" wide @close="close">
    <form @submit.prevent="submit"><fieldset class="settings-fields form-stack" :disabled="busy">
      <div class="worker-create-grid">
        <label>Worker 名称<input v-model="name" required maxlength="63" pattern="[A-Za-z0-9_][A-Za-z0-9_\-]{0,62}" autocomplete="off" spellcheck="false"/></label>
        <label>兼容日期<input v-model="compatibilityDate" type="date" required/></label>
      </div>
      <label>再次输入名称确认<input v-model="confirmName" required maxlength="63" autocomplete="off" spellcheck="false"/></label>
      <div class="tunnel-modes" role="tablist" aria-label="Worker 代码来源"><button type="button" role="tab" :aria-selected="sourceMode === 'source'" :class="{ selected: sourceMode === 'source' }" @click="sourceMode = 'source'">单文件代码</button><button type="button" role="tab" :aria-selected="sourceMode === 'bundle'" :class="{ selected: sourceMode === 'bundle' }" @click="sourceMode = 'bundle'">多模块产物</button></div>
      <WorkerBundleEditor v-if="sourceMode === 'bundle'" v-model="bundle" :tasks="tasks" :disabled="busy" @update:model-value="buildReceipt = undefined" @busy="bundleBusy = $event" @changed="(task, message) => emit('changed', task, message)" @built="acceptBuild"/>
      <template v-else>
      <div class="row"><input ref="fileInput" type="file" accept=".js,.mjs,text/javascript,application/javascript" hidden @change="loadFile"/><button type="button" class="quiet" @click="fileInput?.click()"><Upload :size="17"/>选择 JavaScript 文件</button></div>
      <label>Module JavaScript<textarea v-model="source" required maxlength="16777216" rows="14" class="mono worker-source" spellcheck="false" autocomplete="off"></textarea></label>
      </template>
      <SourceBuildAssociation :receipt="buildReceipt" :disabled="busy" @clear="buildReceipt = undefined"/>
      <label>兼容标记<input v-model="flags" placeholder="nodejs_compat" autocomplete="off" spellcheck="false"/></label>
      <WorkerAssetsInput v-model="assets" :disabled="busy" @update:model-value="buildReceipt?.params.assets && (buildReceipt = undefined)" @busy="assetsBusy = $event" @valid="assetsValid = $event"/>
      <div class="section-title"><h3 class="subsection-title">环境变量与 Secret</h3><button type="button" class="quiet" @click="addBinding"><Plus :size="17"/>添加</button></div>
      <div v-for="(binding, index) in bindings" :key="index" class="worker-binding-editor">
        <label>名称<input v-model="binding.name" required maxlength="64" pattern="[A-Za-z_][A-Za-z0-9_]{0,63}" autocomplete="off" spellcheck="false"/></label>
        <label>类型<select v-model="binding.type"><option value="plain_text">普通变量</option><option value="secret_text">Secret</option><option value="json">JSON</option></select></label>
        <label v-if="binding.type === 'json'">JSON 值<textarea v-model="binding.value" rows="3" maxlength="16384" class="mono" autocomplete="off" spellcheck="false"/></label>
        <label v-else>值<input v-model="binding.value" :type="binding.type === 'secret_text' ? 'password' : 'text'" maxlength="16384" autocomplete="off" spellcheck="false"/></label>
        <button class="icon-button quiet danger" type="button" title="移除变量" :aria-label="`移除第 ${index + 1} 个变量`" @click="bindings.splice(index, 1)"><Trash2 :size="18"/></button>
      </div>
      <p v-if="error" class="notice error-notice" role="alert">{{ error }}</p>
      <p v-if="variablesError" class="meta" role="status">{{ variablesError }}</p>
      <WorkerResourceBindings v-model="resources" :account-id="accountId" :tasks="tasks" :disabled="busy" @valid="resourcesValid = $event" @busy="resourcesBusy = $event" @changed="(task, message) => emit('changed', task, message)"/>
      <WorkerServiceBindings v-model="services" :account-id="accountId" :disabled="busy" @valid="servicesValid = $event"/>
      <WorkerQueueBindings v-model="queues" :account-id="accountId" :reserved="queueReserved" :disabled="busy" @valid="queuesValid = $event"/>
      <WorkerDurableObjectBindings v-model="durableObjects" :account-id="accountId" :worker-name="name.trim()" :reserved="durableObjectReserved" :disabled="busy" @valid="durableObjectsValid = $event"/>
      <WorkerDurableObjectClasses v-model="classes" :reserved="classReserved" :binding-count="bindingCount" :disabled="busy" @valid="classesValid = $event"/>
      <div class="form-actions"><button class="primary" :disabled="busy || !!variablesError || !resourcesValid || !servicesValid || !queuesValid || !durableObjectsValid || !classesValid || !assetsValid || !name.trim() || confirmName !== name.trim() || !sourceValid"><ShieldCheck :size="18"/>创建并部署</button></div>
    </fieldset></form>
  </EditorDialog>
</template>
