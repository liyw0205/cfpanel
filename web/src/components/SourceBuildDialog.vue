<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, Download, FileArchive, Hammer, RefreshCw, X } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { SourceBuildParams, SourceImport, SourceInspection, SourceBuildResult, SourceBuildStatus } from '../sourceBuildTypes'
import EditorDialog from './EditorDialog.vue'

const props = defineProps<{ target: 'workers' | 'pages'; tasks: Task[]; disabled?: boolean }>()
const emit = defineEmits<{ close: []; built: [result: SourceBuildResult]; changed: [task?: Task, message?: string]; busy: [value: boolean] }>()
const source = ref<SourceImport>(), inspection = ref<SourceInspection>(), params = ref<SourceBuildParams>(), status = ref<SourceBuildStatus>()
const loading = ref(false), submitting = ref(false), pending = ref(false), taskId = ref(''), recentId = ref(''), review = ref(false)
const root = ref('.'), config = ref(''), environment = ref(''), flags = ref(''), result = ref<SourceBuildResult>()
const sourceMode = ref<'zip' | 'github'>('zip'), repository = ref(''), githubRef = ref('')
const fileInput = ref<HTMLInputElement>()
const controller = new AbortController(), handled = new Set<string>()
let disposed = false, requestKey = '', requestBody = ''
const busy = computed(() => loading.value || submitting.value || pending.value)
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const configs = computed(() => source.value?.configs.filter(name => root.value === '.' || name.startsWith(root.value + '/')).map(name => root.value === '.' ? name : name.slice(root.value.length + 1)) || [])
const recent = computed(() => props.tasks.filter(item => item.kind === 'apps.source.build' && item.state === 'succeeded' && (item.result?.sourceBuild as SourceBuildResult['receipt'] | undefined)?.params.target === props.target && item.result?.artifactReady))
const phaseLabels: Record<string, string> = { queued: '等待任务', preparing: '准备任务', resolving_github_source: '正在解析 GitHub 版本', downloading_github_source: '正在下载固定 commit 源码', validating_github_source: '正在校验源码 ZIP', checking_source_build: '检查源码与执行器', building_source_container: '正在独立构建', validating_build_artifact: '正在校验产物' }
const valid = computed(() => !!params.value && !!status.value?.ready && !inspection.value?.blocked.length && (props.target === 'workers' ? !!params.value.entry.trim() : !!params.value.output.trim()) && !!params.value.compatibilityDate)
watch(busy, value => emit('busy', value), { immediate: true })

async function loadStatus() {
  loading.value = true
  try { const value = await api<SourceBuildStatus>('apps/source-build/status', 'GET', undefined, undefined, controller.signal); if (!disposed) status.value = value }
  catch (cause) { if (!disposed) reportError(cause) }
  finally { loading.value = false }
}
async function recognize() {
  if (!source.value || disposed) return
  loading.value = true; inspection.value = undefined; params.value = undefined; result.value = undefined; review.value = false
  try {
    const value = await api<SourceInspection>('apps/source-build/inspect', 'POST', { sourceId: source.value.sourceId, target: props.target, root: root.value, config: config.value, environment: environment.value }, undefined, controller.signal)
    if (!disposed) { inspection.value = value; params.value = value.params; flags.value = (value.params.compatibilityFlags || []).join(', ') }
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { loading.value = false }
}
async function readSource(event: Event) {
  const input = event.target as HTMLInputElement, file = input.files?.[0]; input.value = ''
  if (!file || busy.value) return
  loading.value = true
  try {
    if (file.size > 16 * 1024 * 1024) throw new Error('源码 ZIP 不能超过 16 MiB')
    const body = new FormData(); body.append('file', file)
    const value = await api<SourceImport>('apps/source-build/import', 'POST', body, undefined, controller.signal)
    if (disposed) return
    await acceptSource(value)
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { loading.value = false }
}
async function acceptSource(value: SourceImport) {
  source.value = value
  const first = value.configs[0] || value.roots.find(name => name !== '.') || '.'
  root.value = value.configs.length ? first.includes('/') ? first.slice(0, first.lastIndexOf('/')) : '.' : first
  config.value = value.configs.length ? first.split('/').pop() || '' : ''
  environment.value = ''; await recognize()
}
async function observe(value: Task, message: string) {
  if (disposed) return
  taskId.value = value.taskId; pending.value = activeTaskStates.includes(value.state)
  requestKey = ''; requestBody = ''
  emit('changed', value, message)
  const observed = props.tasks.find(item => item.taskId === value.taskId)
  if (observed && !activeTaskStates.includes(observed.state)) await finish(observed)
  else if (!pending.value) await finish(value)
}
async function importGitHub() {
  if (busy.value || props.disabled || !repository.value.trim()) return
  submitting.value = true; source.value = undefined; inspection.value = undefined; params.value = undefined; result.value = undefined
  const body = { repository: repository.value.trim(), ref: githubRef.value.trim() }
  try {
    const serialized = JSON.stringify(body)
    if (!requestKey || requestBody !== serialized) { requestBody = serialized; requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('') }
    await observe(await api<Task>('apps/source-build/github', 'POST', body, requestKey, controller.signal), 'GitHub 源码导入任务已创建')
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { submitting.value = false }
}
function changeRoot() { config.value = configs.value[0] || ''; environment.value = ''; void recognize() }
async function readResult(id: string) {
  loading.value = true; result.value = undefined; review.value = false
  try {
    const value = await api<SourceBuildResult>(`apps/source-build/results/${encodeURIComponent(id)}`, 'GET', undefined, undefined, controller.signal)
    if (!disposed) {
      if (value.receipt.params.target !== props.target || props.target === 'workers' && !value.bundle || props.target === 'pages' && !value.artifact) throw new Error('构建产物类型不匹配')
      result.value = value
    }
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { loading.value = false }
}
async function finish(value: Task) {
  if (disposed || handled.has(value.taskId)) return
  handled.add(value.taskId); pending.value = false
  if (value.state === 'succeeded' && value.kind === 'apps.source.github' && value.result?.source) await acceptSource(value.result.source as SourceImport)
  else if (value.state === 'succeeded' && value.result?.artifactReady) await readResult(value.taskId)
}
async function start() {
  if (busy.value || props.disabled || !valid.value || !params.value) return
  submitting.value = true; result.value = undefined
  const body = { ...params.value, compatibilityFlags: flags.value.split(',').map(value => value.trim()).filter(Boolean) }
  try {
    const serialized = JSON.stringify(body)
    if (!requestKey || requestBody !== serialized) { requestBody = serialized; requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('') }
    await observe(await api<Task>('apps/source-build/build', 'POST', body, requestKey, controller.signal), '源码构建任务已创建')
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { submitting.value = false }
}
async function cancel() {
  if (!task.value?.canCancel || submitting.value) return
  submitting.value = true
  try { await api(`tasks/${taskId.value}/cancel`, 'POST'); emit('changed', undefined, '正在取消源码任务') }
  catch (cause) { reportError(cause) }
  finally { submitting.value = false }
}
function accept() { if (result.value && !busy.value && (!result.value.receipt.review.length || review.value)) { emit('built', result.value); emit('close') } }
watch(task, value => { if (value && !activeTaskStates.includes(value.state)) void finish(value) })
onMounted(loadStatus)
onUnmounted(() => { disposed = true; controller.abort(); emit('busy', false) })
</script>

<template>
  <Teleport to="body"><EditorDialog title="源码导入与构建" :busy="busy" wide @close="emit('close')">
    <div class="form-stack">
      <div class="section-title"><span class="meta" role="status">{{ status?.message || '正在检查独立构建执行器' }}</span><button type="button" class="icon-button quiet" title="重新检查构建执行器" aria-label="重新检查构建执行器" :disabled="busy" @click="loadStatus"><RefreshCw :size="18"/></button></div>
      <input ref="fileInput" type="file" accept=".zip,application/zip" hidden @change="readSource"/>
      <div class="tunnel-modes" role="tablist" aria-label="源码来源"><button type="button" role="tab" :aria-selected="sourceMode === 'zip'" :class="{ selected: sourceMode === 'zip' }" :disabled="busy" @click="sourceMode = 'zip'">源码 ZIP</button><button type="button" role="tab" :aria-selected="sourceMode === 'github'" :class="{ selected: sourceMode === 'github' }" :disabled="busy" @click="sourceMode = 'github'">GitHub 仓库</button></div>
      <div v-if="sourceMode === 'zip'" class="form-actions"><button type="button" class="quiet" :disabled="busy" @click="fileInput?.click()"><FileArchive :size="18"/>导入源码 ZIP</button></div>
      <form v-else class="form-stack" @submit.prevent="importGitHub"><fieldset class="settings-fields form-stack" :disabled="busy || disabled"><label>公开 GitHub 仓库<input v-model="repository" required maxlength="180" placeholder="owner/repo 或 https://github.com/owner/repo" autocomplete="off" spellcheck="false"/></label><label>分支、Tag 或 Commit<input v-model="githubRef" maxlength="256" placeholder="留空使用默认分支" autocomplete="off" spellcheck="false"/></label><button type="submit" class="quiet" :disabled="!repository.trim()"><Download :size="18"/>导入 GitHub 源码</button></fieldset></form>
      <form v-if="source" class="form-stack" @submit.prevent="start">
        <fieldset class="settings-fields form-stack" :disabled="busy">
          <p class="meta">{{ source.files }} 个源码文件 · {{ source.bytes.toLocaleString() }} B</p>
          <p v-if="source.origin?.type === 'github'" class="meta source-build-origin">{{ source.origin.repository }} · {{ source.origin.ref }}<br/><span class="mono">Commit {{ source.origin.commit }}</span></p>
          <div class="source-build-grid">
            <label>项目根目录<input v-model="root" list="source-build-roots" maxlength="240" autocomplete="off" spellcheck="false" @change="changeRoot"/><datalist id="source-build-roots"><option v-for="name in source.roots" :key="name" :value="name"/></datalist></label>
            <label>Wrangler 配置<select v-model="config" @change="environment = ''; recognize()"><option value="">不使用配置文件</option><option v-for="name in configs" :key="name" :value="name">{{ name }}</option></select></label>
          </div>
          <label v-if="inspection?.environments.length">配置环境<select v-model="environment" @change="recognize"><option value="">默认配置</option><option v-for="name in inspection.environments" :key="name" :value="name">{{ name }}</option></select></label>
          <template v-if="params">
            <label>构建命令<input v-model="params.command" maxlength="2048" autocomplete="off" spellcheck="false"/></label>
            <label class="check-label"><input v-model="params.install" type="checkbox"/>使用 package-lock.json 执行 npm ci</label>
            <label v-if="target === 'workers'">源码入口（相对配置文件目录）<input v-model="params.entry" required maxlength="240" autocomplete="off" spellcheck="false"/></label>
            <label v-else>产物目录（相对项目根目录）<input v-model="params.output" required maxlength="240" autocomplete="off" spellcheck="false"/></label>
            <div class="source-build-grid"><label>兼容日期<input v-model="params.compatibilityDate" type="date" required/></label><label>兼容标记<input v-model="flags" autocomplete="off" spellcheck="false"/></label></div>
            <p v-for="item in inspection?.blocked" :key="item" class="notice" role="status">{{ item }}</p>
            <div v-if="inspection?.review.length" class="source-build-review"><h3 class="subsection-title">部署配置待核对</h3><ul><li v-for="item in inspection.review" :key="item">{{ item }}</li></ul></div>
            <button type="submit" class="primary" :disabled="!valid || disabled"><Hammer :size="18"/>开始独立构建</button>
          </template>
        </fieldset>
      </form>
      <div v-if="pending" class="section-title"><p class="meta" role="status">{{ phaseLabels[task?.phase || 'queued'] || '正在处理源码任务' }}</p><button type="button" class="quiet" :disabled="!task?.canCancel || submitting" @click="cancel"><X :size="18"/>{{ task?.kind === 'apps.source.github' ? '取消导入' : '取消构建' }}</button></div>
      <label v-if="recent.length && !pending">最近构建<select v-model="recentId" :disabled="busy" @change="recentId && readResult(recentId)"><option value="">选择已完成的构建</option><option v-for="item in recent" :key="item.taskId" :value="item.taskId">{{ new Date(item.startedAt).toLocaleString() }} · {{ item.taskId.slice(0, 8) }}</option></select></label>
      <div v-if="result" class="form-stack source-build-result">
        <h3 class="subsection-title">构建产物已校验</h3>
        <p class="meta">{{ result.bundle ? `${result.bundle.modules.length} 个模块 · ${result.bundle.mainModule}` : `${result.artifact?.files.length} 个产物文件` }}</p>
        <p class="meta mono">SHA256 {{ result.receipt.artifactSha256 }}</p>
        <ul v-if="result.receipt.review.length"><li v-for="item in result.receipt.review" :key="item">{{ item }}</li></ul>
        <label v-if="result.receipt.review.length" class="check-label"><input v-model="review" type="checkbox" :disabled="busy"/>已核对这些差异，部署前单独配置</label>
        <button type="button" class="primary" :disabled="busy || !!result.receipt.review.length && !review" @click="accept"><Check :size="18"/>{{ target === 'workers' ? '载入产物与兼容配置' : '载入产物' }}</button>
      </div>
    </div>
  </EditorDialog></Teleport>
</template>

<style scoped>
.source-build-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px; }
.source-build-result { border-top: 1px solid var(--line); padding-top: 16px; }
.source-build-review ul, .source-build-result ul { margin: 0; padding-left: 24px; font-size: 14px; line-height: 20px; }
.source-build-review, .source-build-result, .source-build-origin { overflow-wrap: anywhere; }
@media (max-width: 600px) { .source-build-grid { grid-template-columns: minmax(0, 1fr); } }
</style>
