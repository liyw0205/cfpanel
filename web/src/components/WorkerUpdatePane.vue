<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { FileCode2, Plus, RefreshCw, Save, Trash2, Upload } from '@lucide/vue'
import { api, ApiError } from '../api'
import { presentError } from '../errors'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { WorkerBundle, WorkerEditor, WorkerModule, WorkerResourceRow, WorkerHistoryDetail, WorkerAssets, WorkerScriptSettings, WorkerTailConsumer, WorkerStreamingTailConsumer, WorkerServiceRow, WorkerDurableObjectRow, WorkerDurableObjectClass, WorkerQueueRow, WorkerNamespace } from '../appTypes'
import WorkerResourceBindings from './WorkerResourceBindings.vue'
import WorkerServiceBindings from './WorkerServiceBindings.vue'
import WorkerQueueBindings from './WorkerQueueBindings.vue'
import { workerQueueRows, workerQueueChanges } from '../workerQueues.mjs'
import WorkerDurableObjectBindings from './WorkerDurableObjectBindings.vue'
import WorkerDurableObjectClasses from './WorkerDurableObjectClasses.vue'
import { workerDurableObjectClasses } from '../workerDurableObjectClasses.mjs'
import { workerDurableObjectRows, workerDurableObjectChanges } from '../workerDurableObjects.mjs'
import { workerServiceRows, workerServiceChanges } from '../workerServices.mjs'
import { workerSourceDraft } from '../workerSourceDraft.mjs'
import { workerVariableDraftError } from '../sourceVariables.mjs'
import WorkerBundleEditor from './WorkerBundleEditor.vue'
import WorkerAssetsInput from './WorkerAssetsInput.vue'
import { encodeBytes, moduleSize, validateBundle } from '../workerBundle.mjs'
import { workerVersionDraft, type WorkerSourceMapMode } from '../workerVersionDraft.mjs'
import { createWorkerHistoryDraft, workerCompatibilityError, workerScriptSettingsError, type WorkerBindingRow, type WorkerScriptSettingsChange } from '../workerHistoryDraft.mjs'
import type { GitHubSelection, SourceBuildReceipt, SourceBuildResult } from '../sourceBuildTypes'
import SourceBuildAssociation from './SourceBuildAssociation.vue'

const props = defineProps<{ accountId: string; workerName: string; tasks: Task[]; maintenance?: boolean; snapshotId?: string; restoreConfig?: boolean; initialGitHub?: GitHubSelection }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string]; busy: [value: boolean]; finished: [] }>()
const state = ref<WorkerEditor>(), source = ref(''), bindings = ref<WorkerBindingRow[]>([]), confirmName = ref('')
const historyVersion = ref('')
const skipped = ref<string[]>([]), editCompatibility = ref(false), compatibilityDate = ref(''), compatibilityFlags = ref('')
const compatibility = computed(() => ({ date: compatibilityDate.value, flags: compatibilityFlags.value.split(',').map(value => value.trim()).filter(Boolean) }))
const compatibilityError = computed(() => editCompatibility.value ? workerCompatibilityError(compatibility.value) : '')
const compatibilityChanged = computed(() => editCompatibility.value && !!state.value && (compatibility.value.date !== state.value.worker.compatibilityDate || JSON.stringify([...compatibility.value.flags].sort()) !== JSON.stringify([...(state.value.worker.compatibilityFlags || [])].sort())))
const editLogpush = ref(false), editTags = ref(false), editTailConsumers = ref(false), editObservability = ref(false)
const logpush = ref(false), tagsText = ref(''), tailConsumers = ref<WorkerTailConsumer[]>([])
const editStreamingTailConsumers = ref(false), streamingTailConsumers = ref<WorkerStreamingTailConsumer[]>([])
const observabilityEnabled = ref(false), headSamplingRate = ref(1), logsEnabled = ref(false), invocationLogs = ref(false)
const scriptSettingsPatch = computed(() => {
  const current: WorkerScriptSettings = state.value?.worker.scriptSettings || {}
  const patch: WorkerScriptSettingsChange = {}
  if (editLogpush.value && logpush.value !== (current.logpush ?? false)) patch.logpush = logpush.value
  const tags = tagsText.value.split(/\r?\n/).map(value => value.trim()).filter(Boolean)
  if (editTags.value && JSON.stringify(tags) !== JSON.stringify(current.tags || [])) patch.tags = tags
  const consumers = tailConsumers.value.map(item => ({ service: item.service.trim(), ...(item.environment?.trim() ? { environment: item.environment.trim() } : {}), ...(item.namespace?.trim() ? { namespace: item.namespace.trim() } : {}) }))
  if (editTailConsumers.value && JSON.stringify(consumers) !== JSON.stringify(current.tail_consumers || [])) patch.tailConsumers = consumers
  const streaming = streamingTailConsumers.value.map(item => ({ service: item.service.trim() }))
  if (editStreamingTailConsumers.value && JSON.stringify(streaming) !== JSON.stringify(current.streaming_tail_consumers || [])) patch.streamingTailConsumers = streaming
  if (editObservability.value) {
    const currentObservability = current.observability || {}
    const currentLogs = currentObservability.logs || {}
    const change: NonNullable<typeof patch.observability> = {}
    if (observabilityEnabled.value !== (currentObservability.enabled ?? false)) change.enabled = observabilityEnabled.value
    if (headSamplingRate.value !== (currentObservability.head_sampling_rate ?? 1)) change.headSamplingRate = headSamplingRate.value
    const logs: NonNullable<typeof change.logs> = {}
    if (logsEnabled.value !== (currentLogs.enabled ?? false)) logs.enabled = logsEnabled.value
    if (invocationLogs.value !== (currentLogs.invocation_logs ?? false)) logs.invocationLogs = invocationLogs.value
    if (Object.keys(logs).length) change.logs = { enabled: logsEnabled.value, invocationLogs: invocationLogs.value }
    if (Object.keys(change).length) patch.observability = { ...change, enabled: observabilityEnabled.value }
  }
  return Object.keys(patch).length ? patch : undefined
})
const scriptSettingsError = computed(() => workerScriptSettingsError(scriptSettingsPatch.value || {}))
const bundle = ref<WorkerBundle>({ mainModule: '', modules: [] }), bundleBusy = ref(false)
const sourceMode = ref<'source' | 'bundle'>('source')
const fixedVersion = ref(false), versionReadAvailable = ref(false), sourceMapsBusy = ref(false)
const sourceMapMode = ref<WorkerSourceMapMode>('keep'), sourceMaps = ref<WorkerModule[]>([]), sourceMapInput = ref<HTMLInputElement>()
const sourceLoading = ref(false)
let sourceRequest: AbortController | undefined, sourceDisposed = false
const buildReceipt = ref<SourceBuildReceipt>()
watch(sourceMode, () => { buildReceipt.value = undefined }, { flush: 'sync' })
const mode = ref<'source' | 'bindings' | 'resources' | 'services' | 'queues' | 'durableObjects' | 'assets' | 'compatibility' | 'runtime'>('source'), error = ref(''), loading = ref(false), submitting = ref(false), pending = ref(false), taskId = ref('')
const resources = ref<WorkerResourceRow[]>([]), resourcesValid = ref(true)
const resourcesBusy = ref(false)
const services = ref<WorkerServiceRow[]>([]), servicesValid = ref(true)
const queues = ref<WorkerQueueRow[]>([]), queuesValid = ref(true)
const queueChanges = computed(() => workerQueueChanges(queues.value))
const queueReserved = computed(() => [...bindings.value, ...resources.value, ...services.value, ...durableObjects.value, ...newClasses.value, ...extensions.value].map(row => row.name.trim()).concat(assets.value?.binding || state.value?.worker.bindings.find(row => row.type === 'assets')?.name || '').filter(Boolean))
const serviceChanges = computed(() => workerServiceChanges(services.value))
const durableObjects = ref<WorkerDurableObjectRow[]>([]), durableObjectsValid = ref(true)
const newClasses = ref<WorkerDurableObjectClass[]>([]), newClassesValid = ref(true)
const durableObjectChanges = computed(() => workerDurableObjectChanges(durableObjects.value))
const liveExports = computed(() => Object.entries(state.value?.liveExports || {}).sort(([a], [b]) => a.localeCompare(b)))
const extensions = computed(() => state.value?.worker.bindings.filter(binding => !['plain_text', 'secret_text', 'json', 'kv_namespace', 'd1', 'r2_bucket', 'service', 'queue', 'durable_object_namespace', 'assets'].includes(binding.type)) || [])
const durableObjectReserved = computed(() => [...bindings.value, ...resources.value, ...services.value, ...queues.value, ...extensions.value, ...newClasses.value].filter(row => !('action' in row) || row.action !== 'delete').map(row => row.name.trim()).concat(assets.value?.binding || state.value?.worker.bindings.find(binding => binding.type === 'assets')?.name || '').filter(Boolean))
const classBindingRows = computed(() => [...bindings.value, ...resources.value, ...services.value, ...queues.value, ...durableObjects.value, ...extensions.value])
const classReserved = computed(() => [...(state.value?.worker.bindings.map(row => row.name) || []), ...classBindingRows.value.map(row => row.name.trim()), assets.value?.binding || ''].filter(Boolean))
const classBindingCount = computed(() => new Set(classBindingRows.value.filter(row => !('action' in row) || row.action !== 'delete').map(row => row.name.trim()).concat(assets.value?.binding || state.value?.worker.bindings.find(row => row.type === 'assets')?.name || '').filter(Boolean)).size)
const classNamesReserved = computed(() => [...liveExports.value.map(([name]) => name), ...(state.value?.worker.bindings.filter(row => row.type === 'durable_object_namespace' && (!row.scriptName || row.scriptName === props.workerName)).map(row => row.className || '') || [])])
const assets = ref<WorkerAssets>(), assetsBusy = ref(false), assetsValid = ref(true)
const resourceChanges = computed(()=>resources.value.filter(row=>row.action!=='keep'))
const fileInput = ref<HTMLInputElement>()
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const busy = computed(() => Boolean(props.maintenance || loading.value || submitting.value || pending.value || bundleBusy.value || assetsBusy.value || resourcesBusy.value || sourceLoading.value || sourceMapsBusy.value))
const changes = computed(() => bindings.value.filter(binding => binding.action !== 'keep'))
const variablesError = computed(() => workerVariableDraftError(bindings.value))
const codeChanged = computed(() => !!state.value && (sourceMode.value === 'bundle' ? JSON.stringify(bundle.value) !== originalBundle : source.value !== state.value.source))
const mapsChanged = computed(() => !!state.value?.versioned && sourceMapMode.value !== 'keep' && JSON.stringify(sourceMapMode.value === 'remove' ? [] : sourceMaps.value) !== JSON.stringify(state.value.sourceMaps || []))
const versionDraft = computed(() => {
  if (!state.value) return { payload: {}, error: '' }
  const currentBundle = sourceMode.value === 'bundle' ? bundle.value : { ...bundle.value, modules: bundle.value.modules.map(file => file.name === bundle.value.mainModule ? { ...file, content: encodeBytes(new TextEncoder().encode(source.value)) } : file) }
  try { return { payload: workerVersionDraft(state.value, currentBundle, sourceMapMode.value, sourceMaps.value, codeChanged.value), error: '' } }
  catch (cause) { return { payload: {}, error: presentError(cause) } }
})
const changed = computed(() => codeChanged.value || mapsChanged.value || !!buildReceipt.value || changes.value.length > 0 || resourceChanges.value.length > 0 || serviceChanges.value.length > 0 || queueChanges.value.length > 0 || durableObjectChanges.value.length > 0 || newClasses.value.length > 0 || !!assets.value || compatibilityChanged.value || !!scriptSettingsPatch.value)
const removed = computed(() => changes.value.filter(binding => binding.action === 'delete').map(binding => binding.name))
const resourceCount = computed(() => extensions.value.length)
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/workers/${encodeURIComponent(props.workerName)}`
let finishedTask = '', requestKey = '', requestBody = ''
let originalBundle = ''

function openBundle() {
  if (sourceMode.value === 'source' && state.value && source.value !== state.value.source) {
    bundle.value = { ...bundle.value, modules: bundle.value.modules.map(file => file.name === bundle.value.mainModule ? { ...file, content: encodeBytes(new TextEncoder().encode(source.value)) } : file) }
  }
  sourceMode.value = 'bundle'
}

async function acceptBuild(result: SourceBuildResult, includeServices = false, includeQueues = false, includeResources = false, includeVariables = false, includeDurableObjects = false) {
  if (sourceLoading.value || sourceDisposed || props.maintenance) return
  const controller = new AbortController(), account = props.accountId, workerName = props.workerName
  sourceRequest = controller; sourceLoading.value = true
  const timeout = setTimeout(() => controller.abort(), 10000)
  try {
    const namespaces = includeDurableObjects && result.receipt.params.durableObjects?.length ? (await api<{ items: WorkerNamespace[] }>(`apps/accounts/${encodeURIComponent(account)}/worker-durable-objects`, 'GET', undefined, undefined, controller.signal)).items : []
    if (sourceDisposed || controller.signal.aborted) return
    if (account !== props.accountId || workerName !== props.workerName) throw new Error('目标账号或 Worker 名称已变化，请重新载入源码草稿')
    const draft = workerSourceDraft(result, includeServices, { services: services.value, queues: queues.value, resources: resources.value, variables: bindings.value, bindings: extensions.value, durableObjects: durableObjects.value, classes: newClasses.value, namespaces, workerName, assetsBinding: assets.value?.binding || state.value?.worker.bindings.find(binding => binding.type === 'assets')?.name }, includeQueues, includeResources, includeVariables, includeDurableObjects)
    bundle.value = draft.bundle
    services.value = draft.services
    queues.value = draft.queues
    resources.value = draft.resources
    durableObjects.value = draft.durableObjects
    bindings.value = draft.variables
    if (draft.assets) assets.value = draft.assets
    buildReceipt.value = draft.receipt
    editCompatibility.value = true
    compatibilityDate.value = draft.receipt.params.compatibilityDate
    compatibilityFlags.value = (draft.receipt.params.compatibilityFlags || []).join(', ')
  } catch (cause) { if (!sourceDisposed) reportError(controller.signal.aborted ? new Error('读取 DO 命名空间超时，原草稿未改变，请稍后重试') : cause) }
  finally { clearTimeout(timeout); if (sourceRequest === controller) sourceRequest = undefined; sourceLoading.value = false }
}

async function load(versioned = fixedVersion.value) {
  if (busy.value) return
  loading.value = true
  error.value = ''
  try {
    const result = await api<WorkerEditor>(`${base}/edit${versioned ? '?mode=version' : ''}`)
    if (versioned && result.versioned !== true) throw new Error('服务器未返回固定版本信息，请重新读取')
    state.value = result
    fixedVersion.value = !!result.versioned
    versionReadAvailable.value = result.worker.hasModules
    sourceMapMode.value = 'keep'; sourceMaps.value = []
    buildReceipt.value = undefined
    source.value = result.source
    bundle.value = result.bundle || { mainModule: result.moduleName, modules: [{ name: result.moduleName, type: 'esm', content: encodeBytes(new TextEncoder().encode(result.source)) }] }
    originalBundle = JSON.stringify(bundle.value)
    sourceMode.value = props.initialGitHub || bundle.value.modules.length > 1 ? 'bundle' : 'source'
    bindings.value = result.worker.bindings.filter(binding => ['plain_text', 'secret_text', 'json'].includes(binding.type))
      .map(binding => ({ name: binding.name, type: binding.type as WorkerBindingRow['type'], action: 'keep', value: binding.type === 'plain_text' ? binding.text || '' : '', existing: true, editable: binding.type !== 'json' || !!binding.variableEditable }))
    services.value = workerServiceRows(result.worker.bindings)
    queues.value = workerQueueRows(result.worker.bindings)
    durableObjects.value = workerDurableObjectRows(result.worker.bindings)
    compatibilityDate.value = result.worker.compatibilityDate
    compatibilityFlags.value = (result.worker.compatibilityFlags || []).join(', ')
    editCompatibility.value = false; historyVersion.value = ''; skipped.value = []
    const currentSettings = result.worker.scriptSettings || {}
    editLogpush.value = editTags.value = editTailConsumers.value = editObservability.value = false
    editStreamingTailConsumers.value = false
    logpush.value = currentSettings.logpush ?? false
    tagsText.value = (currentSettings.tags || []).join('\n')
    tailConsumers.value = (currentSettings.tail_consumers || []).map(item => ({ ...item }))
    streamingTailConsumers.value = (currentSettings.streaming_tail_consumers || []).map(item => ({ service: item.service }))
    observabilityEnabled.value = currentSettings.observability?.enabled ?? false
    headSamplingRate.value = currentSettings.observability?.head_sampling_rate ?? 1
    logsEnabled.value = currentSettings.observability?.logs?.enabled ?? false
    invocationLogs.value = currentSettings.observability?.logs?.invocation_logs ?? false
    if (props.snapshotId) {
      const historical = await api<WorkerHistoryDetail>(`${base}/history/${encodeURIComponent(props.snapshotId)}`)
      if (props.restoreConfig) {
        const draft = createWorkerHistoryDraft(result.worker.bindings, historical.settings)
        bindings.value = draft.bindings
        services.value = draft.services
        queues.value = draft.queues
        durableObjects.value = draft.durableObjects
        compatibilityDate.value = draft.compatibility.date
        compatibilityFlags.value = draft.compatibility.flags.join(', ')
        editCompatibility.value = true
        const oldSettings = draft.scriptSettings
        if (Object.hasOwn(oldSettings, 'logpush')) { logpush.value = oldSettings.logpush!; editLogpush.value = true }
        if (Object.hasOwn(oldSettings, 'tags')) { tagsText.value = oldSettings.tags!.join('\n'); editTags.value = true }
        if (Object.hasOwn(oldSettings, 'tailConsumers')) {
          if (currentSettings.tailConsumersEditable === false) draft.skipped.push('Tail Consumer')
          else { tailConsumers.value = oldSettings.tailConsumers!.map(item => ({ ...item })); editTailConsumers.value = true }
        }
        if (Object.hasOwn(oldSettings, 'streamingTailConsumers')) {
          if (currentSettings.streamingTailConsumersEditable === false) draft.skipped.push('Streaming Tail Consumer')
          else { streamingTailConsumers.value = oldSettings.streamingTailConsumers!.map(item => ({ ...item })); editStreamingTailConsumers.value = true }
        }
        if (oldSettings.observability) {
          if (Object.hasOwn(oldSettings.observability, 'enabled')) observabilityEnabled.value = oldSettings.observability.enabled!
          if (Object.hasOwn(oldSettings.observability, 'headSamplingRate')) headSamplingRate.value = oldSettings.observability.headSamplingRate!
          if (oldSettings.observability.logs) {
            if (Object.hasOwn(oldSettings.observability.logs, 'enabled')) logsEnabled.value = oldSettings.observability.logs.enabled!
            if (Object.hasOwn(oldSettings.observability.logs, 'invocationLogs')) invocationLogs.value = oldSettings.observability.logs.invocationLogs!
          }
          editObservability.value = true
        }
        skipped.value = draft.skipped
      }
      bundle.value = historical.bundle
      if (result.versioned && historical.version) { sourceMaps.value = historical.version.sourceMaps.map(map => ({ ...map })); sourceMapMode.value = sourceMaps.value.length ? 'replace' : 'remove' }
      sourceMode.value = 'bundle'
      historyVersion.value = historical.entry.versionId || '删除前快照'
    }
    resources.value = result.worker.bindings.filter(binding=>['kv_namespace','d1','r2_bucket'].includes(binding.type)).map(binding=>({name:binding.name,type:binding.type,resource:binding.resource || '',jurisdiction:binding.jurisdiction || '',action:'keep',existing:true,editable:!!binding.resourceEditable}))
    confirmName.value = ''
    assets.value = undefined; assetsValid.value = true
    requestBody = ''; requestKey = ''
  } catch (cause) { state.value = undefined; if (cause instanceof ApiError && cause.code === 'worker_update_conflict') versionReadAvailable.value = true; error.value = presentError(cause) }
  finally { loading.value = false }
}

async function readSourceMaps(event: Event) {
  const input = event.target as HTMLInputElement, files = Array.from(input.files || [])
  input.value = ''
  if (!files.length || sourceDisposed) return
  sourceMapsBusy.value = true
  try {
    if (files.length + bundle.value.modules.length > 128 || files.reduce((size, file) => size + file.size, 0) > 16 * 1024 * 1024) throw new Error('源码映射超出文件数量或大小限制')
    const maps = await Promise.all(files.map(async file => ({ name: file.name, type: 'sourcemap', content: encodeBytes(new Uint8Array(await file.arrayBuffer())) })))
    if (sourceDisposed) return
    sourceMaps.value = maps; sourceMapMode.value = 'replace'; error.value = ''; mode.value = 'source'
  } catch (cause) { if (!sourceDisposed) error.value = presentError(cause) }
  finally { sourceMapsBusy.value = false }
}

async function loadFile(event: Event) {
  const input = event.target as HTMLInputElement, file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (file.size > 16 * 1024 * 1024) { error.value = 'JavaScript 文件不能超过 16 MiB'; return }
  try { source.value = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer()); error.value = '' }
  catch { error.value = '无法读取文件，请选择 UTF-8 JavaScript 文件' }
}

function showInvalid(event: Event) {
  const element = event.target as HTMLElement
  if (element.closest('.worker-update-binding')) mode.value = 'bindings'
  else if (element.closest('.worker-resource-bindings')) mode.value = 'resources'
  else if (element.closest('.worker-service-bindings')) mode.value = 'services'
  else if (element.closest('.worker-queue-bindings')) mode.value = 'queues'
  else if (element.closest('.worker-durable-object-bindings') || element.closest('.worker-do-classes')) mode.value = 'durableObjects'
  else if (element.closest('.worker-assets-input')) mode.value = 'assets'
  else if (element.closest('.worker-compatibility')) mode.value = 'compatibility'
  else if (element.closest('.worker-runtime-settings')) mode.value = 'runtime'
  else if (element.closest('.worker-source-maps')) mode.value = 'source'
  else if (element.classList.contains('worker-source')) mode.value = 'source'
}

async function submit() {
  if (busy.value || versionDraft.value.error || variablesError.value || !resourcesValid.value || !servicesValid.value || !queuesValid.value || !durableObjectsValid.value || !newClassesValid.value || !assetsValid.value || !!compatibilityError.value || !!scriptSettingsError.value || !state.value || !changed.value || confirmName.value !== props.workerName) return
  submitting.value = true
  error.value = ''
  const body = {
    confirmName: confirmName.value, revision: state.value.revision, fingerprint: state.value.fingerprint,
    ...versionDraft.value.payload,
    ...(codeChanged.value || buildReceipt.value ? sourceMode.value === 'bundle' ? { bundle: bundle.value, sourceBuildId: buildReceipt.value?.buildId } : { source: source.value } : {}),
    bindings: changes.value.map(binding => binding.action === 'delete'
      ? { name: binding.name, action: 'delete' }
      : { name: binding.name.trim(), action: 'set', type: binding.type, value: binding.value }),
    resources: resourceChanges.value.map(row=>row.action==='delete' ? {name:row.name,type:row.type,action:'delete'} : {name:row.name.trim(),type:row.type,action:'set',resource:row.resource,jurisdiction:row.jurisdiction}),
    ...(serviceChanges.value.length ? { services: serviceChanges.value } : {}),
    ...(queueChanges.value.length ? { queues: queueChanges.value } : {}),
    ...(durableObjectChanges.value.length ? { durableObjects: durableObjectChanges.value } : {}),
    ...(newClasses.value.length ? { durableObjectClasses: workerDurableObjectClasses(newClasses.value) } : {}),
    ...(assets.value ? { assets: assets.value } : {}),
    ...(compatibilityChanged.value ? { compatibility: compatibility.value } : {}),
    ...(scriptSettingsPatch.value ? { scriptSettings: scriptSettingsPatch.value } : {}),
  }
  try {
    if ('source' in body && new TextEncoder().encode(body.source).length > 16 * 1024 * 1024) throw new Error('JavaScript 文件不能超过 16 MiB')
    if ('bundle' in body && body.bundle && validateBundle(body.bundle)) throw new Error(validateBundle(body.bundle))
    const serialized = JSON.stringify(body)
    if (!requestKey || serialized !== requestBody) {
      requestBody = serialized
      requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
    }
    const result = await api<Task>(`${base}/update`, 'POST', body, requestKey)
    taskId.value = result.taskId
    pending.value = activeTaskStates.includes(result.state)
    for (const binding of bindings.value) if (binding.type === 'secret_text') binding.value = ''
    requestBody = ''; requestKey = ''
    emit('changed', result, 'Worker 更新任务已创建')
    if (!pending.value) finish(result)
  } catch (cause) { error.value = presentError(cause) }
  finally { submitting.value = false }
}

function finish(result: Task) {
  if (!result.taskId || finishedTask === result.taskId) return
  finishedTask = result.taskId
  pending.value = false
  if (result.state === 'succeeded' || result.result?.verifyRequired === true) {
    emit('finished')
  } else {
    error.value = result.error ? presentError(result.error) : '操作未完成，请查看日志。'
    // A failed task may have persisted a new revision. Read again before allowing another write.
    state.value = undefined
    source.value = ''
    bindings.value = []
    resources.value = []
    assets.value = undefined
    resourcesValid.value = true
  }
}

watch(task, result => { if (result && !activeTaskStates.includes(result.state)) finish(result) })
watch(busy, value => emit('busy', value), { immediate: true })
onMounted(() => load())
onUnmounted(() => { sourceDisposed = true; sourceRequest?.abort(); source.value = ''; sourceMaps.value = []; bundle.value = {mainModule: '', modules: []}; originalBundle = ''; assets.value = undefined; bindings.value = []; newClasses.value = []; compatibilityFlags.value = ''; skipped.value = []; requestBody = ''; emit('busy', false) })
</script>

<template>
  <div class="worker-detail-toolbar">
    <p class="meta">{{ loading ? '正在读取线上代码和配置' : state ? `${state.versioned ? '已部署版本' : '当前版本'} ${state.versionId}` : '尚未读取可编辑配置' }}</p>
    <div class="row">
      <button v-if="versionReadAvailable && !state?.versioned" class="quiet" type="button" title="读取当前单版本部署的代码与配置" :disabled="busy || !!state && changed" @click="load(true)"><FileCode2 :size="17"/>读取已部署版本</button>
      <button class="icon-button quiet" type="button" title="重新读取代码与配置" aria-label="重新读取代码与配置" :disabled="busy || !!state && changed" @click="load()"><RefreshCw :size="18"/></button>
    </div>
  </div>
  <p v-if="error" class="notice error-notice" role="alert">{{ error }}</p>
  <p v-if="state && historyVersion" class="notice">代码草稿来自历史版本 {{ historyVersion }}；{{ restoreConfig ? '普通变量、服务、队列及 DO 绑定、兼容配置和支持的脚本设置已载入历史值，请核对更改。队列需重新核对当前账号，Secret、其他资源绑定及未支持字段保留当前线上值。' : '变量、Secret、服务、队列及 DO 绑定、资源绑定和其他配置默认使用当前线上值。' }}</p>
  <p v-if="state && skipped.length" class="notice" role="status">{{ skipped.join('、') }} 未自动恢复，已保留当前配置，请单独核对。</p>
  <form v-if="state" @submit.prevent="submit" @invalid.capture="showInvalid"><fieldset class="settings-fields form-stack" :disabled="busy">
    <div class="tunnel-modes" role="tablist" aria-label="编辑内容">
      <button type="button" role="tab" :aria-selected="mode === 'source'" :class="{ selected: mode === 'source' }" @click="mode = 'source'">代码</button>
      <button type="button" role="tab" :aria-selected="mode === 'bindings'" :class="{ selected: mode === 'bindings' }" @click="mode = 'bindings'">环境变量与 Secret</button>
      <button type="button" role="tab" :aria-selected="mode === 'resources'" :class="{ selected: mode === 'resources' }" @click="mode = 'resources'">资源绑定</button>
      <button type="button" role="tab" :aria-selected="mode === 'services'" :class="{ selected: mode === 'services' }" @click="mode = 'services'">服务绑定</button>
      <button type="button" role="tab" :aria-selected="mode === 'queues'" :class="{ selected: mode === 'queues' }" @click="mode = 'queues'">Queues</button>
      <button type="button" role="tab" :aria-selected="mode === 'durableObjects'" :class="{ selected: mode === 'durableObjects' }" @click="mode = 'durableObjects'">Durable Objects</button>
      <button type="button" role="tab" :aria-selected="mode === 'assets'" :class="{ selected: mode === 'assets' }" @click="mode = 'assets'">静态资源</button>
      <button type="button" role="tab" :aria-selected="mode === 'compatibility'" :class="{ selected: mode === 'compatibility' }" @click="mode = 'compatibility'">兼容配置</button>
      <button type="button" role="tab" :aria-selected="mode === 'runtime'" :class="{ selected: mode === 'runtime' }" @click="mode = 'runtime'">运行与日志</button>
    </div>
    <div v-show="mode === 'source'" class="form-stack">
      <WorkerBundleEditor v-if="sourceMode === 'bundle'" v-model="bundle" :initial-git-hub="initialGitHub" :tasks="tasks" :disabled="busy" @update:model-value="buildReceipt = undefined" @busy="bundleBusy = $event" @changed="(task, message) => emit('changed', task, message)" @built="acceptBuild"/>
      <template v-else>
      <div class="row"><input ref="fileInput" type="file" accept=".js,.mjs,text/javascript,application/javascript" hidden @change="loadFile"/><button type="button" class="quiet" @click="fileInput?.click()"><Upload :size="17"/>选择 JavaScript 文件</button></div>
      <label>{{ state.moduleName }}<textarea v-model="source" required maxlength="16777216" rows="14" class="mono worker-source" spellcheck="false" autocomplete="off"></textarea></label>
      <button type="button" class="quiet" @click="openBundle"><Plus :size="17"/>管理模块文件</button>
      </template>
      <SourceBuildAssociation :receipt="buildReceipt" :disabled="busy" @clear="buildReceipt = undefined"/>
      <div v-if="state.versioned" class="form-stack worker-source-maps">
        <label>源码映射<select v-model="sourceMapMode" aria-label="源码映射"><option value="keep">保留现有映射</option><option value="replace">替换映射</option><option value="remove">移除全部映射</option></select></label>
        <p class="meta">当前 {{ state.sourceMaps?.length || 0 }} 个映射{{ state.sourceMaps?.length ? `：${state.sourceMaps.map(map => map.name).join('、')}` : '' }}</p>
        <input ref="sourceMapInput" type="file" accept=".map,application/json" multiple hidden @change="readSourceMaps"/>
        <button type="button" class="quiet" @click="sourceMapInput?.click()"><Upload :size="17"/>选择源码映射</button>
        <div v-for="(map, index) in sourceMapMode === 'replace' ? sourceMaps : []" :key="index" class="worker-source-map-row">
          <label>映射相对路径<input v-model="map.name" required maxlength="240" autocomplete="off" spellcheck="false"/></label>
          <span class="meta">{{ moduleSize(map.content).toLocaleString() }} B</span>
          <button type="button" class="icon-button quiet danger" :title="`移除 ${map.name}`" :aria-label="`移除源码映射 ${map.name}`" @click="sourceMaps.splice(index, 1)"><Trash2 :size="18"/></button>
        </div>
        <p v-if="versionDraft.error" class="meta" role="status">{{ versionDraft.error }}</p>
      </div>
    </div>
    <div v-show="mode === 'bindings'" class="form-stack">
      <div class="section-title"><h3 class="subsection-title">环境变量与 Secret</h3><button type="button" class="quiet" @click="bindings.push({ name: '', type: 'plain_text', action: 'set', value: '', existing: false })"><Plus :size="17"/>添加</button></div>
      <div v-for="(binding, index) in bindings" :key="index" class="worker-update-binding">
        <label>名称<input v-model="binding.name" :readonly="binding.existing" required maxlength="64" pattern="[A-Za-z_][A-Za-z0-9_]{0,63}" autocomplete="off" spellcheck="false"/></label>
        <label>操作<select v-model="binding.action" :disabled="binding.editable === false"><option v-if="binding.existing" value="keep">保留</option><option value="set">{{ binding.existing ? '替换' : '新增' }}</option><option v-if="binding.existing" value="delete">删除</option></select></label>
        <label>类型<select v-model="binding.type" :disabled="binding.action !== 'set' || binding.existing && state.worker.bindings.find(row => row.name === binding.name)?.type === 'json'"><option value="plain_text">普通变量</option><option value="secret_text">Secret</option><option value="json">JSON</option></select></label>
        <label v-if="binding.type === 'json'">JSON 值<textarea v-model="binding.value" :disabled="binding.action !== 'set'" :placeholder="binding.action === 'keep' ? '原值不显示' : ''" rows="3" maxlength="16384" class="mono" autocomplete="off" spellcheck="false"/></label>
        <label v-else>值<input v-model="binding.value" :disabled="binding.action !== 'set'" :type="binding.type === 'secret_text' ? 'password' : 'text'" :placeholder="binding.type === 'secret_text' && binding.action === 'keep' ? '已配置' : ''" maxlength="16384" autocomplete="off" spellcheck="false"/></label>
        <button v-if="!binding.existing" type="button" class="icon-button quiet danger" title="移除新增变量" :aria-label="`移除第 ${index + 1} 个变量`" @click="bindings.splice(index, 1)"><Trash2 :size="18"/></button>
      </div>
      <p v-if="!bindings.length" class="meta">没有环境变量或 Secret</p>
      <p v-if="variablesError" class="meta" role="status">{{ variablesError }}</p>
      <p v-if="resourceCount" class="meta">{{ resourceCount }} 项其他绑定保持原配置</p>
    </div>
    <WorkerResourceBindings v-show="mode === 'resources'" v-model="resources" :account-id="accountId" :tasks="tasks" :disabled="busy" @valid="resourcesValid = $event" @busy="resourcesBusy = $event" @changed="(task, message) => emit('changed', task, message)"/>
    <WorkerServiceBindings v-show="mode === 'services'" v-model="services" :account-id="accountId" :disabled="busy" @valid="servicesValid = $event"/>
    <WorkerQueueBindings v-show="mode === 'queues'" v-model="queues" :account-id="accountId" :reserved="queueReserved" :disabled="busy" @valid="queuesValid = $event"/>
    <div v-show="mode === 'durableObjects'" class="form-stack">
      <div v-if="liveExports.length" class="worker-live-exports">
        <h3>当前导出声明</h3>
        <dl>
          <div v-for="([name, entry]) in liveExports" :key="name"><dt>{{ name }}</dt><dd>{{ entry.type === 'durable-object' ? `Durable Object · ${entry.storage === 'sqlite' ? 'SQLite' : 'Legacy KV'}` : `Worker 入口${entry.cache ? entry.cache.enabled ? ' · 缓存开启' : ' · 缓存关闭' : ''}` }}</dd></div>
        </dl>
      </div>
      <WorkerDurableObjectBindings v-model="durableObjects" :account-id="accountId" :worker-name="workerName" :reserved="durableObjectReserved" :disabled="busy" @valid="durableObjectsValid = $event"/>
      <WorkerDurableObjectClasses v-model="newClasses" :reserved="classReserved" :reserved-classes="classNamesReserved" :binding-count="classBindingCount" :exports-count="liveExports.length" :disabled="busy" @valid="newClassesValid = $event"/>
    </div>
    <WorkerAssetsInput v-show="mode === 'assets'" v-model="assets" :disabled="busy" :existing="state.worker.hasAssets" :existing-binding="state.worker.bindings.find(binding => binding.type === 'assets')?.name" @update:model-value="buildReceipt?.params.assets && (buildReceipt = undefined)" @busy="assetsBusy = $event" @valid="assetsValid = $event"/>
    <div v-show="mode === 'compatibility'" class="form-stack worker-compatibility">
      <label class="check-label"><input v-model="editCompatibility" type="checkbox"/>修改兼容配置</label>
      <label>兼容日期<input v-model="compatibilityDate" type="date" :disabled="!editCompatibility" :required="editCompatibility"/></label>
      <label>兼容标记<input v-model="compatibilityFlags" :disabled="!editCompatibility" maxlength="2100" placeholder="nodejs_compat, no_nodejs_compat_v2" autocomplete="off" spellcheck="false"/></label>
      <p v-if="compatibilityError" class="notice error-notice" role="alert">{{ compatibilityError }}</p>
    </div>
    <div v-show="mode === 'runtime'" class="form-stack worker-runtime-settings">
      <section class="worker-runtime-group">
        <label class="check-label"><input v-model="editLogpush" type="checkbox"/>修改 Logpush</label>
        <label class="check-label"><input v-model="logpush" type="checkbox" :disabled="!editLogpush"/>启用 Worker Logpush</label>
      </section>
      <section class="worker-runtime-group">
        <label class="check-label"><input v-model="editTags" type="checkbox"/>修改标签</label>
        <label>每行一个标签<textarea v-model="tagsText" :disabled="!editTags" rows="3" maxlength="1100" spellcheck="false"/></label>
      </section>
      <section class="worker-runtime-group">
        <div class="section-title"><label class="check-label"><input v-model="editTailConsumers" type="checkbox" :disabled="state.worker.scriptSettings?.tailConsumersEditable === false"/>修改 Tail Consumer</label><button class="quiet" type="button" :disabled="!editTailConsumers || tailConsumers.length >= 100" @click="tailConsumers.push({ service: '' })"><Plus :size="17"/>添加</button></div>
        <p v-if="state.worker.scriptSettings?.tailConsumersEditable === false" class="meta">当前 Tail Consumer 包含未支持的字段，保留原配置。</p>
        <div v-for="(consumer, index) in tailConsumers" :key="index" class="worker-tail-consumer">
          <label>Worker 名称<input v-model="consumer.service" :disabled="!editTailConsumers" maxlength="63" pattern="[A-Za-z0-9_][A-Za-z0-9_\-]{0,62}" autocomplete="off" spellcheck="false"/></label>
          <label>环境<input v-model="consumer.environment" :disabled="!editTailConsumers" maxlength="100" autocomplete="off" spellcheck="false"/></label>
          <label>命名空间<input v-model="consumer.namespace" :disabled="!editTailConsumers" maxlength="100" autocomplete="off" spellcheck="false"/></label>
          <button class="icon-button quiet danger" type="button" title="移除 Tail Consumer" :aria-label="`移除第 ${index + 1} 个 Tail Consumer`" :disabled="!editTailConsumers" @click="tailConsumers.splice(index, 1)"><Trash2 :size="18"/></button>
        </div>
        <p v-if="!tailConsumers.length" class="meta">没有配置 Tail Consumer</p>
      </section>
      <section class="worker-runtime-group">
        <div class="section-title"><label class="check-label"><input v-model="editStreamingTailConsumers" type="checkbox" :disabled="state.worker.scriptSettings?.streamingTailConsumersEditable === false"/>修改 Streaming Tail Consumer</label><button class="quiet" type="button" aria-label="添加 Streaming Tail Consumer" :disabled="!editStreamingTailConsumers || streamingTailConsumers.length >= 100" @click="streamingTailConsumers.push({ service: '' })"><Plus :size="17"/>添加</button></div>
        <p v-if="state.worker.scriptSettings?.streamingTailConsumersEditable === false" class="meta">当前 Streaming Tail Consumer 包含未支持的字段，保留原配置。</p>
        <div v-for="(consumer, index) in streamingTailConsumers" :key="index" class="worker-streaming-tail-consumer">
          <label>Streaming Worker 名称<input v-model="consumer.service" :disabled="!editStreamingTailConsumers" maxlength="63" pattern="[A-Za-z0-9_][A-Za-z0-9_\-]{0,62}" autocomplete="off" spellcheck="false"/></label>
          <button class="icon-button quiet danger" type="button" title="移除 Streaming Tail Consumer" :aria-label="`移除第 ${index + 1} 个 Streaming Tail Consumer`" :disabled="!editStreamingTailConsumers" @click="streamingTailConsumers.splice(index, 1)"><Trash2 :size="18"/></button>
        </div>
        <p v-if="!streamingTailConsumers.length" class="meta">没有配置 Streaming Tail Consumer</p>
      </section>
      <section class="worker-runtime-group">
        <label class="check-label"><input v-model="editObservability" type="checkbox"/>修改 Observability</label>
        <label class="check-label"><input v-model="observabilityEnabled" type="checkbox" :disabled="!editObservability"/>启用 Observability</label>
        <label>请求采样比例<input v-model.number="headSamplingRate" type="number" min="0" max="1" step="0.01" :disabled="!editObservability"/></label>
        <label class="check-label"><input v-model="logsEnabled" type="checkbox" :disabled="!editObservability"/>启用 Worker 日志</label>
        <label class="check-label"><input v-model="invocationLogs" type="checkbox" :disabled="!editObservability"/>启用调用日志</label>
      </section>
      <p class="meta">脚本设置随本次更新立即部署；域名、路由、资源数据和 Secret 不会从历史恢复。</p>
      <p v-if="scriptSettingsError" class="notice error-notice" role="alert">{{ scriptSettingsError }}</p>
    </div>
    <p v-if="removed.length" class="notice">将删除：{{ removed.join('、') }}</p>
    <p v-if="serviceChanges.length" class="meta">{{ serviceChanges.length }} 项服务绑定更改</p>
    <p v-if="queueChanges.length" class="meta">{{ queueChanges.length }} 项队列生产者绑定更改</p>
    <p v-if="durableObjectChanges.length" class="meta">{{ durableObjectChanges.length }} 项 DO 绑定更改</p>
    <p v-if="newClasses.length" class="meta">{{ newClasses.length }} 个新增 SQLite DO 类</p>
    <p class="meta">{{ codeChanged ? '代码有更改' : '代码保持不变' }} · {{ changes.length }} 项变量更改 · {{ resourceChanges.length }} 项资源绑定更改 · {{ assets ? `${assets.artifact.files.length} 个静态资源` : '静态资源保持不变' }} · {{ compatibilityChanged ? `兼容配置改为 ${compatibility.date}` : `兼容日期 ${state.worker.compatibilityDate}` }} · {{ scriptSettingsPatch ? '包含脚本设置更改' : '脚本设置保持不变' }}</p>
    <p v-if="versionDraft.error && mode !== 'source'" class="meta" role="status">{{ versionDraft.error }}</p>
    <label>输入完整名称确认立即部署<input v-model="confirmName" required :placeholder="workerName" autocomplete="off" spellcheck="false"/></label>
    <div class="form-actions"><button class="primary" type="submit" :disabled="busy || !!versionDraft.error || !!variablesError || !resourcesValid || !servicesValid || !queuesValid || !durableObjectsValid || !newClassesValid || !assetsValid || !!compatibilityError || !!scriptSettingsError || !changed || confirmName !== workerName || sourceMode === 'bundle' && !!validateBundle(bundle)"><Save :size="18"/>更新并部署</button></div>
  </fieldset></form>
</template>

<style scoped>
.worker-update-binding { display: grid; grid-template-columns: minmax(0, 1.2fr) minmax(0, .7fr) minmax(0, .8fr) minmax(0, 1.4fr) 40px; gap: 12px; align-items: end; }
.worker-update-binding > label { min-width: 0; }
.worker-detail-toolbar > p { overflow-wrap: anywhere; min-width: 0; }
.worker-detail-toolbar { flex-wrap: wrap; }
.worker-detail-toolbar > .row { flex-wrap: wrap; }
.worker-source-maps .meta { overflow-wrap: anywhere; }
.worker-source-map-row { display: grid; grid-template-columns: minmax(0, 1fr) auto 40px; align-items: end; gap: 12px; }
.worker-source-map-row > label { min-width: 0; }
.worker-runtime-group { display: grid; gap: 12px; border-bottom: 1px solid var(--line); padding-bottom: 12px; }
.worker-tail-consumer { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)) 40px; gap: 12px; align-items: end; }
.worker-tail-consumer > label { min-width: 0; }
.worker-streaming-tail-consumer { display: grid; grid-template-columns: minmax(0, 1fr) 40px; gap: 12px; align-items: end; }
.worker-streaming-tail-consumer > label { min-width: 0; }
.worker-live-exports h3 { font-size: 16px; line-height: 24px; }
.worker-live-exports dl { display: grid; gap: 12px; margin: 12px 0 0; }
.worker-live-exports dl > div { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 12px; }
.worker-live-exports dt, .worker-live-exports dd { min-width: 0; margin: 0; overflow-wrap: anywhere; }
.worker-live-exports dd { color: var(--muted); }
@media (max-width: 600px) { .worker-update-binding { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); } .worker-tail-consumer { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); } }
</style>
