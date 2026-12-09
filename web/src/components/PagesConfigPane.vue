<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, FileInput, Plus, RefreshCw, Save, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import { createPagesConfigDraft, pagesConfigChange, pagesServiceSourceDraft, pagesResourceSourceDraft, pagesVariableSourceDraft, validatePagesConfigDraft } from '../pagesConfig.mjs'
import WorkerResourceBindings from './WorkerResourceBindings.vue'
import WorkerServiceBindings from './WorkerServiceBindings.vue'
import type { PagesConfigDraft, PagesSnapshot } from '../appTypes'
import type { Task } from '../types'
import type { SourceBuildResult } from '../sourceBuildTypes'

const props = defineProps<{ accountId: string; projectName: string; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, message?: string]; busy: [value: boolean]; recordChanged: [] }>()
const snapshot = ref<PagesSnapshot>(), environment = ref('preview'), drafts = ref<Record<string, PagesConfigDraft>>({})
const reading = ref(false), submitting = ref(false), pending = ref(false), failed = ref(false), taskId = ref('')
const confirmation = ref(''), accepting = ref(false), acknowledged = ref(false), saved = ref(false)
const resourcesValid = ref(true)
const servicesValid = ref(true), sourceLoaded = ref(false), sourceError = ref('')
const resourceSourceLoaded = ref(false), resourceSourceError = ref('')
const variableSourceLoaded = ref(false), variableSourceError = ref(''), variableSourceReading = ref(false)
const resourcesBusy = ref(false)
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/pages/${encodeURIComponent(props.projectName)}`
const busy = computed(() => !!props.maintenance || reading.value || submitting.value || pending.value || resourcesBusy.value || variableSourceReading.value)
const record = computed(() => snapshot.value?.record), unresolved = computed(() => record.value?.pagesConfigIntent)
const env = computed(() => snapshot.value?.project?.environments[environment.value]), draft = computed(() => drafts.value[environment.value])
const editable = computed(() => record.value && ['ready', 'failed'].includes(record.value.status || '') && !record.value.pagesDomainIntent && !record.value.pagesDeleteIntent && !unresolved.value)
const source = computed(() => record.value?.buildSource)
const sourceServices = computed(() => source.value?.receipt.params.services || [])
const sourceResources = computed(() => source.value?.receipt.params.resources || [])
const sourceVariables = computed(() => source.value?.receipt.params.variables || [])
const validation = computed(() => draft.value ? validatePagesConfigDraft(draft.value) || (!resourcesValid.value ? '请读取并选择当前账号的有效资源' : '') || (!servicesValid.value ? '请读取并选择当前账号的目标 Worker' : '') : '正在读取配置')
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
let disposed = false
const finished = new Set<string>(), controller = new AbortController()
watch(() => reading.value || submitting.value || pending.value || resourcesBusy.value || variableSourceReading.value, value => emit('busy', value), { immediate: true })
watch(environment, () => { confirmation.value = ''; accepting.value = false; acknowledged.value = false; sourceLoaded.value = false; sourceError.value = ''; resourceSourceLoaded.value = false; resourceSourceError.value = ''; variableSourceLoaded.value = false; variableSourceError.value = '' })

async function load() {
  reading.value = true
  try {
    const result = await api<PagesSnapshot>(`${base}/config`, 'GET', undefined, undefined, controller.signal)
    if (disposed) return
    snapshot.value = { ...result, project: result.project || snapshot.value?.project }
    if (result.project) {
      sourceLoaded.value = false; sourceError.value = ''
      resourceSourceLoaded.value = false; resourceSourceError.value = ''
      variableSourceLoaded.value = false; variableSourceError.value = ''
      for (const [key, value] of Object.entries(result.project.environments)) drafts.value[key] = createPagesConfigDraft(value)
    }
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { reading.value = false }
}
async function finish(result: Task) {
  if (disposed || finished.has(result.taskId)) return
  finished.add(result.taskId); pending.value = false
  failed.value = result.state !== 'succeeded' && !result.result?.verifyRequired
  saved.value = result.result?.configSaved === true
  if (result.state === 'succeeded' || result.result?.verifyRequired) { await load(); emit('recordChanged') }
  if (snapshot.value?.cacheMiss) setTimeout(() => { if (!disposed) void start('refresh', true) }, 0)
}
async function start(action: 'save' | 'refresh' | 'acknowledge', automatic = false) {
  if (busy.value || action === 'save' && (!editable.value || validation.value || confirmation.value !== props.projectName)) return
  submitting.value = true; failed.value = false
  try {
    const body = action === 'refresh' ? { automatic } : {
      confirmName: confirmation.value, revision: record.value?.revision, fingerprint: snapshot.value?.project?.fingerprint,
      ...(action === 'save' ? pagesConfigChange(draft.value, environment.value) : {}),
    }
    const result = await api<Task>(action === 'refresh' ? `${base}/refresh` : action === 'save' ? `${base}/config` : `${base}/config/acknowledge`, 'POST', body)
    taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state)
    if (action === 'save') for (const row of draft.value.variables) if (row.type === 'secret_text') row.value = ''
    confirmation.value = ''; accepting.value = false; acknowledged.value = false
    emit('changed', result, automatic ? undefined : { save: '正在保存 Pages 环境配置', refresh: '正在读取 Pages 环境配置', acknowledge: '正在确认当前 Pages 配置' }[action])
    if (!pending.value) await finish(result)
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { submitting.value = false }
}
function add() {
  draft.value.variables.push({ name: '', type: env.value?.wranglerManaged ? 'secret_text' : 'plain_text', value: '', action: 'set', existing: false, editable: true })
}
function loadSourceServices() {
  if (busy.value || !editable.value || !source.value || !env.value || !draft.value) return
  sourceError.value = ''
  try {
    drafts.value[environment.value] = pagesServiceSourceDraft(draft.value, env.value, source.value, environment.value)
    sourceLoaded.value = true; confirmation.value = ''; saved.value = false
  } catch (cause) { sourceError.value = cause instanceof Error ? cause.message : '源码服务配置未载入' }
}
function loadSourceResources() {
  if (busy.value || !editable.value || !source.value || !env.value || !draft.value) return
  resourceSourceError.value = ''
  try {
    drafts.value[environment.value] = pagesResourceSourceDraft(draft.value, env.value, source.value, environment.value)
    resourceSourceLoaded.value = true; confirmation.value = ''; saved.value = false
  } catch (cause) { resourceSourceError.value = cause instanceof Error ? cause.message : '源码资源配置未载入' }
}
async function loadSourceVariables() {
  if (busy.value || !editable.value || !source.value || !env.value || !draft.value) return
  variableSourceError.value = ''
  const currentSource = source.value, currentEnvironment = environment.value
  variableSourceReading.value = true
  try {
    if (sourceVariables.value.some(item => item.type !== 'plain_text')) throw new Error('Pages 配置接口不支持 JSON 变量，未载入任何变量；不会转为普通文本')
    const result = await api<SourceBuildResult>(`apps/source-build/results/${encodeURIComponent(currentSource.receipt.buildId)}`, 'GET', undefined, undefined, AbortSignal.any([controller.signal, AbortSignal.timeout(10000)]))
    if (disposed || source.value !== currentSource || environment.value !== currentEnvironment) return
    drafts.value[currentEnvironment] = pagesVariableSourceDraft(draft.value, env.value, currentSource, currentEnvironment, result)
    variableSourceLoaded.value = true; confirmation.value = ''; saved.value = false
  } catch (cause) { if (!disposed) variableSourceError.value = cause instanceof Error ? cause.message : '源码变量缓存无法读取，请重新构建' }
  finally { variableSourceReading.value = false }
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
onMounted(async () => { await load(); if (snapshot.value?.cacheMiss) void start('refresh', true) })
onUnmounted(() => { disposed = true; controller.abort(); for (const value of Object.values(drafts.value)) for (const row of value.variables) row.value = ''; emit('busy', false) })
</script>

<template>
  <div class="form-stack pages-config-pane">
    <div class="section-title"><div class="tunnel-modes" role="group" aria-label="配置环境"><button type="button" :class="{ selected: environment === 'preview' }" :aria-pressed="environment === 'preview'" :disabled="busy" @click="environment = 'preview'">预览</button><button type="button" :class="{ selected: environment === 'production' }" :aria-pressed="environment === 'production'" :disabled="busy" @click="environment = 'production'">生产</button></div><button type="button" class="icon-button quiet" aria-label="重新读取 Pages 配置" title="重新读取配置并重置草稿" :disabled="busy" @click="start('refresh')"><RefreshCw :size="18"/></button></div>
    <p v-if="failed" class="meta">配置暂未更新，草稿已保留；详情见日志。</p>
    <p v-if="saved" class="notice" role="status">配置已保存，新部署后生效；现有部署未改变。</p>
    <p v-if="record?.pagesDomainIntent" class="notice">域名操作仍待核验，请在域名页核对当前状态。</p>
    <template v-if="unresolved">
      <p class="notice">{{ unresolved.buildWrite ? '构建设置' : unresolved.environment === 'production' ? '生产配置' : '预览配置' }}仍待核验。{{ unresolved.secretWrite && !unresolved.accepted ? 'Secret 提交响应未确认，无法从掩码证明新值已保存。' : '' }}</p>
      <button v-if="!accepting" type="button" class="quiet" :disabled="busy" @click="accepting = true"><Check :size="18"/>核对并接受当前配置</button>
      <form v-else class="form-stack" @submit.prevent="start('acknowledge')"><label class="check-label"><input v-model="acknowledged" type="checkbox" :disabled="busy"/>已核对远端配置，接受当前状态，不重新提交变更</label><label>输入 Pages 名称确认<input v-model="confirmation" :placeholder="projectName" :disabled="busy" autocomplete="off" spellcheck="false"/></label><button class="primary" :disabled="busy || !acknowledged || confirmation !== projectName"><Check :size="18"/>确认当前配置</button></form>
    </template>
    <form v-if="draft && env" class="form-stack" @submit.prevent="start('save')"><fieldset class="settings-fields form-stack" :disabled="busy || !editable">
      <p v-if="env.wranglerManaged" class="meta">Wrangler 管理的环境：兼容设置、普通变量和资源绑定保持原样，仅 Secret 可修改。</p>
      <label v-if="!env.wranglerManaged" class="check-label"><input v-model="draft.editCompatibility" type="checkbox"/>修改兼容设置</label>
      <div v-if="draft.editCompatibility" class="form-stack"><label class="check-label"><input v-model="draft.alwaysUseLatest" type="checkbox"/>自动使用最新兼容日期</label><label>兼容日期<input v-model="draft.compatibilityDate" type="date" :disabled="draft.alwaysUseLatest" :required="!draft.alwaysUseLatest"/></label><label>兼容标记<input v-model="draft.compatibilityFlags" placeholder="nodejs_compat" autocomplete="off" spellcheck="false"/></label></div>
      <div class="section-title"><h3 class="subsection-title">变量与 Secret</h3><button type="button" class="quiet" :disabled="draft.variables.length >= 100" @click="add"><Plus :size="17"/>添加变量</button></div>
      <div v-if="sourceVariables.length" class="form-stack">
        <div class="section-title"><h3 class="subsection-title">源码变量配置</h3><button type="button" class="quiet" :disabled="busy || !editable || env.wranglerManaged || source?.environment !== environment" @click="loadSourceVariables"><FileInput :size="17"/>载入源码变量草稿</button></div>
        <p class="meta">{{ source?.environment === 'production' ? '生产' : '预览' }} · {{ source?.receipt.params.config || '默认配置' }} / {{ source?.receipt.params.environment || '默认' }}</p>
        <p v-for="item in sourceVariables" :key="item.name" class="meta mono">{{ item.name }} · {{ item.type === 'json' ? 'JSON' : '普通变量' }}</p>
        <p v-if="variableSourceError" class="notice" role="status">{{ variableSourceError }}</p>
        <p v-else-if="variableSourceLoaded" class="meta" role="status">源码变量草稿已载入，尚未保存。</p>
      </div>
      <div v-for="(row, index) in draft.variables" :key="index" class="pages-variable-row">
        <label>变量名称<input v-model="row.name" :readonly="row.existing" required maxlength="64" autocomplete="off" spellcheck="false"/></label>
        <label>变量类型<select v-model="row.type" aria-label="变量类型" :disabled="!row.editable || row.action !== 'set' || env.wranglerManaged"><option v-if="!['plain_text','secret_text'].includes(row.type)" :value="row.type">{{ row.type }}</option><option value="plain_text">普通变量</option><option value="secret_text">Secret</option></select></label>
        <label>变量操作<select v-model="row.action" aria-label="变量操作" :disabled="!row.editable"><option v-if="row.existing" value="keep">保留</option><option value="set">{{ row.existing ? '替换' : '设置' }}</option><option v-if="row.existing" value="delete">删除</option></select></label>
        <button v-if="!row.existing" type="button" class="icon-button quiet danger" title="移除新增变量" :aria-label="`移除第 ${index + 1} 个变量`" @click="draft.variables.splice(index, 1)"><Trash2 :size="18"/></button>
        <label v-if="row.action === 'set'" class="pages-variable-value">新值<input v-model="row.value" :type="row.type === 'secret_text' ? 'password' : 'text'" maxlength="16384" autocomplete="off" spellcheck="false"/></label>
        <p v-else class="pages-variable-value meta">{{ row.action === 'delete' ? '将删除此变量' : row.type === 'plain_text' ? row.value : row.type === 'secret_text' ? 'Secret 原值不可读取' : '扩展变量保持原样' }}</p>
      </div>
      <p v-if="!draft.variables.length" class="meta">没有环境变量</p>
      <div v-if="sourceResources.length" class="form-stack">
        <div class="section-title"><h3 class="subsection-title">源码资源配置</h3><button type="button" class="quiet" :disabled="busy || !editable || env.wranglerManaged || source?.environment !== environment" @click="loadSourceResources"><FileInput :size="17"/>载入源码资源草稿</button></div>
        <p class="meta">{{ source?.environment === 'production' ? '生产' : '预览' }} · {{ source?.receipt.params.config || '默认配置' }} / {{ source?.receipt.params.environment || '默认' }}</p>
        <p v-for="item in sourceResources" :key="item.name" class="meta mono">{{ item.name }} · {{ item.type }} → {{ item.resource }}{{ item.jurisdiction ? ` · ${item.jurisdiction}` : '' }}</p>
        <p v-if="resourceSourceError" class="notice" role="status">{{ resourceSourceError }}</p>
        <p v-else-if="resourceSourceLoaded" class="meta" role="status">源码资源草稿已载入，尚未保存。</p>
      </div>
      <WorkerResourceBindings v-model="draft.resources" :account-id="accountId" :tasks="tasks" provider="pages" :disabled="busy || !editable || env.wranglerManaged" @valid="resourcesValid = $event" @busy="resourcesBusy = $event" @changed="(task, message) => emit('changed', task, message)"/>
      <div v-if="sourceServices.length" class="form-stack">
        <div class="section-title"><h3 class="subsection-title">源码服务配置</h3><button type="button" class="quiet" :disabled="busy || !editable || env.wranglerManaged || source?.environment !== environment" @click="loadSourceServices"><FileInput :size="17"/>载入源码服务草稿</button></div>
        <p class="meta">{{ source?.environment === 'production' ? '生产' : '预览' }} · {{ source?.receipt.params.config || '默认配置' }} / {{ source?.receipt.params.environment || '默认' }}</p>
        <p v-for="item in sourceServices" :key="item.name" class="meta mono">{{ item.name }} → {{ item.service }}{{ item.entrypoint ? ` / ${item.entrypoint}` : '' }}</p>
        <p v-if="sourceError" class="notice" role="status">{{ sourceError }}</p>
        <p v-else-if="sourceLoaded" class="meta" role="status">源码服务草稿已载入，尚未保存。</p>
      </div>
      <WorkerServiceBindings v-model="draft.services" :account-id="accountId" provider="pages" :disabled="busy || !editable || env.wranglerManaged" @valid="servicesValid = $event"/>
      <label>输入完整项目名称确认保存<input v-model="confirmation" :placeholder="projectName" autocomplete="off" spellcheck="false"/></label>
      <div class="form-actions"><button class="primary" :disabled="!!validation || confirmation !== projectName"><Save :size="18"/>保存{{ environment === 'production' ? '生产' : '预览' }}配置</button></div>
      <p v-if="validation && validation !== '未选择配置变更'" class="meta">{{ validation }}</p>
    </fieldset></form>
  </div>
</template>

<style scoped>
.pages-variable-row { display: grid; grid-template-columns: minmax(0,1.4fr) minmax(0,1fr) minmax(0,1fr) 40px; gap: 12px; align-items: end; padding-block: 12px; border-bottom: 1px solid var(--line); }
.pages-variable-row label { min-width: 0; }
.pages-variable-value { grid-column: 1 / -1; overflow-wrap: anywhere; white-space: pre-wrap; }
@media (max-width:600px) { .pages-variable-row { grid-template-columns: minmax(0,1fr) minmax(0,1fr) 40px; } .pages-variable-row > label:first-child { grid-column: 1 / -1; } }
</style>
