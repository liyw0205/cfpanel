<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, Download, FileArchive, Hammer, Plus, RefreshCw, Trash2, X } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { workerQueueDelayLabel } from '../workerQueues.mjs'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { GitHubSelection, SourceBuildParams, SourceBuildSecret, SourceImport, SourceInspection, SourceBuildResult, SourceBuildStatus } from '../sourceBuildTypes'
import EditorDialog from './EditorDialog.vue'

const props = defineProps<{ target: 'workers' | 'pages'; tasks: Task[]; disabled?: boolean; initialGitHub?: GitHubSelection }>()
const emit = defineEmits<{ close: []; built: [result: SourceBuildResult, includeServices: boolean, includeQueues: boolean, includeResources: boolean, includeVariables: boolean, includeDurableObjects: boolean]; changed: [task?: Task, message?: string]; busy: [value: boolean] }>()
const source = ref<SourceImport>(), inspection = ref<SourceInspection>(), params = ref<SourceBuildParams>(), status = ref<SourceBuildStatus>()
const loading = ref(false), submitting = ref(false), pending = ref(false), taskId = ref(''), recentId = ref(''), review = ref(false)
const root = ref('.'), config = ref(''), environment = ref(''), flags = ref(''), result = ref<SourceBuildResult>()
const includeServices = ref(false)
const includeQueues = ref(false)
const includeResources = ref(false)
const includeVariables = ref(false)
const includeDurableObjects = ref(false)
const sourceMode = ref<'zip' | 'github'>(props.initialGitHub ? 'github' : 'zip'), repository = ref(props.initialGitHub?.repository || ''), githubRef = ref(props.initialGitHub?.ref || '')
const fileInput = ref<HTMLInputElement>()
const buildSecrets = ref<SourceBuildSecret[]>([])
const controller = new AbortController(), handled = new Set<string>()
let disposed = false, requestKey = '', requestBody = ''
const busy = computed(() => loading.value || submitting.value || pending.value)
const assetsEnabled = computed({ get: () => !!params.value?.assets, set: (enabled: boolean) => { if (params.value) params.value.assets = enabled ? { directory: 'public', binding: 'ASSETS', config: { html_handling: 'auto-trailing-slash', not_found_handling: 'none', run_worker_first: false } } : undefined } })
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const configs = computed(() => source.value?.configs.filter(name => root.value === '.' || name.startsWith(root.value + '/')).map(name => root.value === '.' ? name : name.slice(root.value.length + 1)) || [])
const recent = computed(() => props.tasks.filter(item => item.kind === 'apps.source.build' && item.state === 'succeeded' && (item.result?.sourceBuild as SourceBuildResult['receipt'] | undefined)?.params.target === props.target && item.result?.artifactReady))
const phaseLabels: Record<string, string> = { queued: '等待任务', preparing: '准备任务', resolving_github_source: '正在解析 GitHub 版本', downloading_github_source: '正在下载固定 commit 源码', validating_github_source: '正在校验源码 ZIP', checking_source_build: '检查源码与执行器', building_source_container: '正在独立构建', validating_build_artifact: '正在校验产物' }
const secretsValid = computed(() => {
  const names = new Set<string>(), encoder = new TextEncoder()
  let total = 0
  return buildSecrets.value.length <= 32 && buildSecrets.value.every(secret => {
    const length = encoder.encode(secret.value).length, name = secret.name.toUpperCase()
    total += length
    if (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(secret.name) || names.has(secret.name) || /^(?:PATH|HOME|CI|ENV|BASH_ENV|NODE_OPTIONS|NODE_PATH|WRANGLER_SEND_METRICS|CLOUDFLARE_(?:API_TOKEN|API_KEY|EMAIL|ACCOUNT_ID)|CF_(?:API_TOKEN|API_KEY|API_EMAIL|ACCOUNT_ID))$/.test(name) || /^(?:LD_|DYLD_|NPM_CONFIG_)/.test(name) || length < 8 || length > 4096 || !secret.value.trim() || secret.value.includes('\0')) return false
    names.add(secret.name); return total <= 32 * 1024
  })
})
const valid = computed(() => secretsValid.value && !!params.value && !!status.value?.ready && !inspection.value?.blocked.length && (!params.value.assets || !!params.value.assets.directory.trim()) && (props.target === 'workers' ? !!params.value.entry.trim() : !!params.value.output.trim()) && !!params.value.compatibilityDate)
watch(busy, value => emit('busy', value), { immediate: true })
watch(buildSecrets, () => { requestKey = ''; requestBody = '' }, { deep: true, flush: 'sync' })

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
  loading.value = true; result.value = undefined; review.value = false; includeServices.value = false; includeQueues.value = false; includeResources.value = false; includeVariables.value = false; includeDurableObjects.value = false
  try {
    const value = await api<SourceBuildResult>(`apps/source-build/results/${encodeURIComponent(id)}`, 'GET', undefined, undefined, controller.signal)
    if (!disposed) {
      if (value.receipt.params.target !== props.target || props.target === 'workers' && !value.bundle || props.target === 'pages' && !value.artifact) throw new Error('构建产物类型不匹配')
      if (!!value.receipt.params.assets !== !!value.assets) throw new Error('静态资源构建产物不完整，请重新构建')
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
    const value = await api<Task>('apps/source-build/build', 'POST', { ...body, secrets: buildSecrets.value.map(secret => ({ ...secret })) }, requestKey, controller.signal)
    buildSecrets.value = []
    await observe(value, '源码构建任务已创建')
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
function accept() { if (result.value && !busy.value && (!result.value.receipt.review.length || review.value)) { emit('built', result.value, props.target === 'workers' && includeServices.value, props.target === 'workers' && includeQueues.value, props.target === 'workers' && includeResources.value, props.target === 'workers' && includeVariables.value, props.target === 'workers' && includeDurableObjects.value); emit('close') } }
watch(task, value => { if (value && !activeTaskStates.includes(value.state)) void finish(value) })
onMounted(loadStatus)
onUnmounted(() => { disposed = true; controller.abort(); buildSecrets.value = []; requestKey = ''; requestBody = ''; emit('busy', false) })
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
            <div class="form-stack source-build-secrets">
              <div class="section-title"><h3 class="subsection-title">构建 Secret</h3><button type="button" class="icon-button quiet" title="添加构建 Secret" aria-label="添加构建 Secret" :disabled="buildSecrets.length >= 32" @click="buildSecrets.push({ name: '', value: '' })"><Plus :size="18"/></button></div>
              <div v-for="(secret, index) in buildSecrets" :key="index" class="source-build-secret-row">
                <label>名称<input v-model="secret.name" :aria-label="`构建 Secret ${index + 1} 名称`" maxlength="64" required autocomplete="off" spellcheck="false"/></label>
                <label>值<input v-model="secret.value" :aria-label="`构建 Secret ${index + 1} 值`" type="password" maxlength="4096" required autocomplete="new-password" spellcheck="false"/></label>
                <button type="button" class="icon-button quiet danger" :title="`移除构建 Secret ${index + 1}`" :aria-label="`移除构建 Secret ${index + 1}`" @click="buildSecrets.splice(index, 1)"><Trash2 :size="18"/></button>
              </div>
              <p v-if="buildSecrets.length && !secretsValid" class="notice" role="status">请填写不重复的环境变量名称和 8 至 4096 字节的密钥；不能覆盖执行器或 Cloudflare 授权环境。</p>
            </div>
            <label v-if="target === 'workers'">源码入口（相对配置文件目录）<input v-model="params.entry" required maxlength="240" autocomplete="off" spellcheck="false"/></label>
            <label v-else>产物目录（相对项目根目录）<input v-model="params.output" required maxlength="240" autocomplete="off" spellcheck="false"/></label>
            <template v-if="target === 'workers'">
              <label class="check-label"><input v-model="assetsEnabled" type="checkbox"/>同时构建静态资源</label>
              <template v-if="params.assets">
                <div class="source-build-grid">
                  <label>静态资源目录（相对配置文件目录）<input v-model="params.assets.directory" required maxlength="240" autocomplete="off" spellcheck="false"/></label>
                  <label>资源绑定名称<input v-model="params.assets.binding" maxlength="64" pattern="[A-Za-z_][A-Za-z0-9_]{0,63}" placeholder="留空不创建代码绑定" autocomplete="off" spellcheck="false"/></label>
                  <label>HTML 路径<select v-model="params.assets.config.html_handling"><option value="auto-trailing-slash">自动处理尾斜线</option><option value="force-trailing-slash">始终保留尾斜线</option><option value="drop-trailing-slash">移除尾斜线</option><option value="none">保持原始路径</option></select></label>
                  <label>未找到资源<select v-model="params.assets.config.not_found_handling"><option value="none">默认 404</option><option value="404-page">使用 404 页面</option><option value="single-page-application">SPA 首页回退</option></select></label>
                </div>
                <label class="check-label"><input v-model="params.assets.config.run_worker_first" type="checkbox"/>优先运行 Worker</label>
              </template>
            </template>
            <div class="source-build-grid"><label>兼容日期<input v-model="params.compatibilityDate" type="date" required/></label><label>兼容标记<input v-model="flags" autocomplete="off" spellcheck="false"/></label></div>
            <div v-if="params.variables?.length" class="form-stack"><h3 class="subsection-title">源码变量</h3><p v-for="item in params.variables" :key="item.name" class="meta">{{ item.name }} · {{ item.type === 'json' ? 'JSON' : '普通变量' }}</p></div>
            <div v-if="params.services?.length" class="form-stack"><h3 class="subsection-title">源码服务绑定</h3><p v-for="item in params.services" :key="item.name" class="meta">{{ item.name }} → {{ item.service }}{{ item.entrypoint ? ` / ${item.entrypoint}` : '' }}</p></div>
            <div v-if="params.resources?.length" class="form-stack"><h3 class="subsection-title">源码资源绑定</h3><p v-for="item in params.resources" :key="item.name" class="meta">{{ item.name }} · {{ item.type }} → {{ item.resource }}{{ item.jurisdiction ? ` · ${item.jurisdiction}` : '' }}</p></div>
            <div v-if="params.durableObjects?.length" class="form-stack"><h3 class="subsection-title">源码 DO 绑定</h3><p v-for="item in params.durableObjects" :key="item.name" class="meta">{{ item.name }} → {{ item.scriptName || '当前 Worker' }} / {{ item.className }}{{ item.environment ? ` · 目标环境 ${item.environment}` : '' }}</p></div>
            <div v-if="params.queues?.length" class="form-stack"><h3 class="subsection-title">源码队列绑定</h3><p v-for="item in params.queues" :key="item.name" class="meta">{{ item.name }} → {{ item.queueName }} · {{ workerQueueDelayLabel(item.deliveryDelay) }}</p></div>
            <div v-if="params.queueConsumers?.length" class="form-stack"><h3 class="subsection-title">源码队列消费者草稿</h3><p v-for="item in params.queueConsumers" :key="item.queueName" class="meta">{{ item.queueName }}{{ item.deadLetterQueue ? ` · 死信 ${item.deadLetterQueue}` : '' }}</p></div>
            <div v-if="target === 'workers' && params.cronTriggers" class="form-stack"><h3 class="subsection-title">源码 Cron 草稿 · UTC</h3><p v-for="cron in params.cronTriggers.crons" :key="cron" class="mono">{{ cron }}</p><p v-if="!params.cronTriggers.crons.length" class="meta">明确清空全部 Cron</p></div>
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
        <p v-if="result.assets" class="meta">{{ result.assets.artifact.files.length }} 个静态资源文件 · {{ result.assets.binding || '无代码绑定' }}</p>
        <div v-if="target === 'workers' && result.receipt.params.cronTriggers" class="form-stack"><h3 class="subsection-title">源码 Cron 草稿 · UTC</h3><p v-for="cron in result.receipt.params.cronTriggers.crons" :key="cron" class="mono">{{ cron }}</p><p v-if="!result.receipt.params.cronTriggers.crons.length" class="meta">明确清空全部 Cron</p><p class="meta">未应用于云端，仅保留来源草稿；代码部署不会修改 Cron。</p></div>
        <p class="meta mono">SHA256 {{ result.receipt.artifactSha256 }}</p>
        <div v-if="target === 'workers' && result.receipt.params.durableObjects?.length" class="form-stack">
          <h3 class="subsection-title">源码 DO 绑定</h3>
          <p v-for="item in result.receipt.params.durableObjects" :key="item.name" class="meta">{{ item.name }} → {{ item.scriptName || '当前 Worker' }} / {{ item.className }}{{ item.environment ? ` · 目标环境 ${item.environment}` : '' }}</p>
          <label class="check-label"><input v-model="includeDurableObjects" type="checkbox" :disabled="busy"/>同时载入 DO 绑定草稿</label>
        </div>
        <div v-if="result.receipt.params.variables?.length" class="form-stack">
          <h3 class="subsection-title">源码变量</h3>
          <p v-for="item in result.receipt.params.variables" :key="item.name" class="meta">{{ item.name }} · {{ item.type === 'json' ? 'JSON' : '普通变量' }}</p>
          <label v-if="target === 'workers'" class="check-label"><input v-model="includeVariables" type="checkbox" :disabled="busy"/>同时载入源码变量草稿</label>
        </div>
        <div v-if="result.receipt.params.services?.length" class="form-stack">
          <h3 class="subsection-title">源码服务绑定</h3>
          <p v-for="item in result.receipt.params.services" :key="item.name" class="meta">{{ item.name }} → {{ item.service }}{{ item.entrypoint ? ` / ${item.entrypoint}` : '' }}</p>
          <label v-if="target === 'workers'" class="check-label"><input v-model="includeServices" type="checkbox" :disabled="busy"/>同时载入服务绑定配置</label>
        </div>
        <div v-if="target === 'workers' && result.receipt.params.queues?.length" class="form-stack">
          <h3 class="subsection-title">源码队列绑定</h3>
          <p v-for="item in result.receipt.params.queues" :key="item.name" class="meta">{{ item.name }} → {{ item.queueName }} · {{ workerQueueDelayLabel(item.deliveryDelay) }}</p>
          <label class="check-label"><input v-model="includeQueues" type="checkbox" :disabled="busy"/>同时载入队列生产者绑定</label>
        </div>
        <div v-if="result.receipt.params.resources?.length" class="form-stack">
          <h3 class="subsection-title">源码资源绑定</h3>
          <p v-for="item in result.receipt.params.resources" :key="item.name" class="meta">{{ item.name }} · {{ item.type }} → {{ item.resource }}{{ item.jurisdiction ? ` · ${item.jurisdiction}` : '' }}</p>
          <label v-if="target === 'workers'" class="check-label"><input v-model="includeResources" type="checkbox" :disabled="busy"/>同时载入资源绑定草稿</label>
        </div>
        <ul v-if="result.receipt.review.length"><li v-for="item in result.receipt.review" :key="item">{{ item }}</li></ul>
        <label v-if="result.receipt.review.length" class="check-label"><input v-model="review" type="checkbox" :disabled="busy"/>已核对这些差异，部署前单独配置</label>
        <button type="button" class="primary" :disabled="busy || !!result.receipt.review.length && !review" @click="accept"><Check :size="18"/>{{ result.assets ? '载入代码、静态资源与兼容配置' : target === 'workers' ? '载入产物与兼容配置' : '载入产物' }}</button>
      </div>
    </div>
  </EditorDialog></Teleport>
</template>

<style scoped>
.source-build-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px; }
.source-build-result { border-top: 1px solid var(--line); padding-top: 16px; }
.source-build-review ul, .source-build-result ul { margin: 0; padding-left: 24px; font-size: 14px; line-height: 20px; }
.source-build-review, .source-build-result, .source-build-origin { overflow-wrap: anywhere; }
.source-build-secrets { border-top: 1px solid var(--line); padding-top: 16px; }
.source-build-secret-row { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr) 40px; gap: 12px; align-items: end; }
.source-build-secret-row label { min-width: 0; }
@media (max-width: 600px) { .source-build-grid { grid-template-columns: minmax(0, 1fr); } }
</style>
