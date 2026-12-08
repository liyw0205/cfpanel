<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, ExternalLink, RefreshCw, Unlink, Upload } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import { pagesHasFunctions, validatePagesFiles } from '../pagesArtifact.mjs'
import type { Task } from '../types'
import type { PagesArtifact, PagesSnapshot } from '../appTypes'
import EditorDialog from './EditorDialog.vue'
import PagesArtifactInput from './PagesArtifactInput.vue'
import type { GitHubSelection, SourceBuildReceipt } from '../sourceBuildTypes'
import SourceBuildAssociation from './SourceBuildAssociation.vue'
import BuildSourceDetails from './BuildSourceDetails.vue'
import PagesDomainsPane from './PagesDomainsPane.vue'
import PagesConfigPane from './PagesConfigPane.vue'
import PagesDeletePane from './PagesDeletePane.vue'
import PagesBuildPane from './PagesBuildPane.vue'
import PagesHistoryPane from './PagesHistoryPane.vue'

const props = defineProps<{ accountId: string; projectName: string; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ close: []; changed: [task?: Task, message?: string] }>()
const snapshot = ref<PagesSnapshot>(), tab = ref<'details' | 'deploy' | 'domains' | 'config' | 'delete' | 'build' | 'history'>('details'), environment = ref('preview'), branch = ref('preview')
const artifact = ref<PagesArtifact>({ files: [] }), confirmName = ref(''), acknowledge = ref(false), release = ref(false)
const buildReceipt = ref<SourceBuildReceipt>()
const upstreamSource = ref<GitHubSelection>()
const submitting = ref(false), reading = ref(false), inputBusy = ref(false), domainBusy = ref(false), failed = ref(false)
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/pages/${encodeURIComponent(props.projectName)}`
const active = computed(() => props.tasks.find(task => task.targetId === `account:${props.accountId}` && activeTaskStates.includes(task.state)))
const busy = computed(() => props.maintenance || submitting.value || reading.value || inputBusy.value || domainBusy.value || !!active.value)
const project = computed(() => snapshot.value?.project), record = computed(() => snapshot.value?.record)
const pending = computed(() => record.value?.status === 'unknown' || record.value?.status === 'deploying')
const replaced = computed(() => record.value && project.value && record.value.pages?.projectId !== project.value.id)
const canDeploy = computed(() => record.value && !pending.value && !replaced.value && !record.value.pagesDomainIntent && !record.value.pagesConfigIntent && !record.value.pagesDeleteIntent && project.value?.source === 'direct_upload')
const artifactSafe = computed(() => pagesHasFunctions(artifact.value.files) || project.value?.functionsKnown && !project.value.hasFunctions)
const deployment = computed(() => snapshot.value?.deployment || project.value?.deployment)
function selectUpstream(value: GitHubSelection) {
  if (busy.value || !canDeploy.value || artifact.value.files.length) return
  upstreamSource.value = value; tab.value = 'deploy'; confirmName.value = ''
}
const stateLabels: Record<string, string> = { success: '成功', failure: '失败', canceled: '已取消', active: '进行中', idle: '等待中' }
const status = computed(() => record.value?.pagesDeleteIntent ? '删除待核验' : replaced.value ? '远端身份已变化' : pending.value ? '操作待核验' : record.value?.status === 'failed' ? '最近操作失败' : !record.value ? '尚未接管' : record.value.ownership === 'created' ? '面板创建' : '已接管')
let disposed = false, generation = 0, automaticAt = 0, timer: ReturnType<typeof setInterval> | undefined
const handled = new Map<string, string>(), mountedAt = Date.now()
const finished = new Set<string>()
async function load() {
  const epoch = ++generation
  reading.value = true
  try {
    const result = await api<PagesSnapshot>(base)
    if (disposed || epoch !== generation) return
    snapshot.value = { ...result, project: result.project || snapshot.value?.project }
  } catch (cause) { if (!disposed && epoch === generation) { failed.value = true; reportError(cause) } }
  finally { if (epoch === generation) reading.value = false }
}
async function start(action: 'refresh' | 'adopt' | 'forget' | 'deploy', automatic = false) {
  if (disposed || busy.value) return
  submitting.value = true
  try {
    const body = action === 'refresh' ? { automatic } : action === 'forget' ? { confirmName: confirmName.value, revision: record.value?.revision }
      : action === 'adopt' ? { confirmName: confirmName.value, fingerprint: project.value?.fingerprint, acknowledge: acknowledge.value || !!replaced.value, revision: record.value?.revision || 0 }
        : { confirmName: confirmName.value, fingerprint: project.value?.fingerprint, revision: record.value?.revision, branch: environment.value === 'production' ? project.value?.productionBranch : branch.value, environment: environment.value, artifact: artifact.value, sourceBuildId: buildReceipt.value?.buildId }
    const task = await api<Task>(`${base}/${action}`, 'POST', body)
    automaticAt = Date.now() + 60000
    emit('changed', task, automatic ? undefined : { refresh: '正在刷新 Pages 状态', adopt: '正在接管 Pages 项目', forget: '正在解除本机管理', deploy: '正在上传 Pages 产物并部署' }[action])
    if (action === 'deploy') { upstreamSource.value = undefined; artifact.value = { files: [] }; buildReceipt.value = undefined; tab.value = 'details' }
    if (action === 'forget') release.value = false
    confirmName.value = ''; acknowledge.value = false
    if (!activeTaskStates.includes(task.state)) await finish(task)
  } catch (cause) { failed.value = true; reportError(cause) }
  finally { submitting.value = false }
}
async function finish(task: Task) {
  if (disposed || finished.has(task.taskId)) return
  finished.add(task.taskId)
  if (task.kind === 'apps.pages.forget' && task.state === 'succeeded') { emit('close'); return }
  if ((task.kind === 'apps.pages.delete' || task.kind.startsWith('apps.pages.deletion.')) && task.state === 'succeeded' && task.result?.deleted === true) { emit('close'); return }
  if (task.kind === 'apps.pages.delete' || task.kind.startsWith('apps.pages.deletion.')) { await load(); return }
  if (task.kind.startsWith('apps.pages.deployments.') || task.kind.startsWith('apps.pages.logs.')) return
  failed.value = !task.kind.startsWith('apps.pages.domains.') && !task.kind.startsWith('apps.pages.config.') && !task.kind.startsWith('apps.pages.build.') && !task.kind.startsWith('apps.pages.operation.') && task.state !== 'succeeded'
  await load()
  if (task.kind !== 'apps.pages.refresh' && snapshot.value?.cacheMiss) setTimeout(() => { if (!disposed) void start('refresh', true) }, 0)
}
watch(() => props.tasks, tasks => {
  for (const task of tasks) {
    const previous = handled.get(task.taskId); handled.set(task.taskId, task.state)
    if (previous === task.state || activeTaskStates.includes(task.state) || !previous && Date.parse(task.startedAt) < mountedAt || !task.kind.startsWith('apps.pages.') || task.targetId !== `account:${props.accountId}`) continue
    if (task.kind === 'apps.pages.refresh' || task.result?.name === props.projectName) void finish(task)
  }
}, { immediate: true })
watch(environment, () => { confirmName.value = '' })
function automatic() {
  const tracking = tab.value === 'history' && pending.value && record.value?.pages?.kind === 'operation' && record.value.pages.deploymentId
  if (disposed || document.visibilityState !== 'visible' || !['details', 'deploy'].includes(tab.value) && !tracking || record.value?.pagesDeleteIntent || busy.value || failed.value || Date.now() < automaticAt) return
  if (pending.value || snapshot.value?.stale || snapshot.value?.cacheMiss) void start('refresh', true)
}
onMounted(async () => { await load(); if (disposed) return; automatic(); timer = setInterval(automatic, 15000) })
onUnmounted(() => { disposed = true; generation++; clearInterval(timer) })
</script>

<template>
  <EditorDialog :title="`Pages：${projectName}`" :busy="busy" wide @close="emit('close')">
    <div class="tunnel-modes" role="tablist" aria-label="Pages 详情">
      <button role="tab" :aria-selected="tab === 'details'" :class="{ selected: tab === 'details' }" :disabled="busy" @click="tab = 'details'">项目</button>
      <button role="tab" :aria-selected="tab === 'deploy'" :class="{ selected: tab === 'deploy' }" :disabled="busy || !canDeploy" @click="tab = 'deploy'; confirmName = ''">部署</button>
      <button v-if="project?.build" role="tab" :aria-selected="tab === 'build'" :class="{ selected: tab === 'build' }" :disabled="busy || !!record?.pagesDeleteIntent || !!replaced" @click="tab = 'build'; confirmName = ''">构建</button>
      <button role="tab" :aria-selected="tab === 'history'" :class="{ selected: tab === 'history' }" :disabled="busy || !project || !!replaced" @click="tab = 'history'">部署记录</button>
      <button role="tab" :aria-selected="tab === 'domains'" :class="{ selected: tab === 'domains' }" :disabled="busy || !project || !!record?.pagesDeleteIntent || !!replaced" @click="tab = 'domains'; confirmName = ''">域名</button>
      <button role="tab" :aria-selected="tab === 'config'" :class="{ selected: tab === 'config' }" :disabled="busy || !project || !!record?.pagesDeleteIntent || !!replaced" @click="tab = 'config'; confirmName = ''">配置</button>
      <button role="tab" :aria-selected="tab === 'delete'" :class="{ selected: tab === 'delete' }" :disabled="busy || !record" @click="tab = 'delete'; confirmName = ''">删除</button>
    </div>
    <div class="worker-detail-toolbar"><span class="meta" role="status">{{ status }}</span><button v-if="tab === 'details' || tab === 'deploy'" class="icon-button quiet" title="刷新 Pages 状态" aria-label="刷新 Pages 状态" :disabled="busy" @click="failed = false; start('refresh')"><RefreshCw :size="18"/></button></div>
    <p v-if="failed && tab !== 'delete'" class="meta">状态暂未更新，可重新刷新；详情见日志。</p>
    <p v-if="!project && !failed && tab !== 'delete'" class="meta" role="status">正在读取 Pages 项目</p>
    <template v-if="project && tab === 'details'">
      <dl class="worker-detail-grid"><div><dt>项目 ID</dt><dd class="mono">{{ project.id }}</dd></div><div><dt>生产分支</dt><dd>{{ project.productionBranch }}</dd></div><div><dt>来源</dt><dd>{{ project.source === 'direct_upload' ? 'Direct Upload' : project.source }}</dd></div><div><dt>域名</dt><dd>{{ project.domains?.join('、') || '无' }}</dd></div></dl>
      <p class="meta">Pages Functions：{{ project.hasFunctions ? '已启用' : project.functionsKnown ? '无' : '状态待确认' }}</p>
      <BuildSourceDetails :source="record?.buildSource" :can-select="!!canDeploy && !artifact.files.length" :disabled="busy" @select="selectUpstream"/>
      <h3 class="subsection-title">环境配置</h3>
      <div class="table-scroll pages-environment-scroll"><table class="pages-environment-table"><thead><tr><th>环境</th><th>兼容日期</th><th>变量</th><th>资源绑定</th></tr></thead><tbody><tr v-for="key in ['production', 'preview']" :key="key"><td>{{ key === 'production' ? '生产' : '预览' }}</td><td>{{ project.environments[key]?.compatibilityDate || '未设置' }}</td><td>{{ project.environments[key]?.variables.map(item => `${item.name} (${item.type})`).join('、') || '无' }}</td><td>{{ Object.entries(project.environments[key]?.bindingCounts || {}).filter(([, count]) => count).map(([kind, count]) => `${kind}: ${count}`).join('、') || '无' }}</td></tr></tbody></table></div>
      <template v-if="deployment"><h3 class="subsection-title">{{ snapshot?.deployment ? '最近面板部署' : '当前生产部署' }}</h3><dl class="worker-detail-grid"><div><dt>部署 ID</dt><dd class="mono">{{ deployment.id }}</dd></div><div><dt>环境</dt><dd>{{ deployment.environment === 'production' ? '生产' : '预览' }}</dd></div><div><dt>阶段 / 状态</dt><dd>{{ deployment.latest_stage?.name }} / {{ stateLabels[deployment.latest_stage?.status] || deployment.latest_stage?.status }}</dd></div><div v-if="deployment.url"><dt>部署地址</dt><dd><a class="action-link" :href="deployment.url" target="_blank" rel="noopener noreferrer"><ExternalLink :size="17"/>访问部署</a></dd></div></dl></template>
      <p v-if="record?.pagesDeleteIntent" class="notice">删除结果仍待核验，请在删除页核对当前远端状态。</p>
      <form v-else-if="!record || pending || replaced" class="form-stack worker-adopt-form" @submit.prevent="start('adopt')">
        <label v-if="pending" class="check-label"><input v-model="acknowledge" type="checkbox" :disabled="busy"/>已核对远端状态，接受当前状态并解除本地待核验保护</label>
        <label>输入完整名称确认接管<input v-model="confirmName" :disabled="busy" :placeholder="projectName" autocomplete="off" spellcheck="false"/></label>
        <button class="primary" :disabled="busy || confirmName !== projectName || pending && !acknowledge"><Check :size="18"/>{{ pending ? '接受当前状态' : '接管项目' }}</button>
      </form>
      <p v-else-if="record.pagesDomainIntent" class="notice">域名操作仍待核验，请在域名页核对当前状态。</p>
      <p v-else-if="record.pagesConfigIntent" class="notice">{{ record.pagesConfigIntent.buildWrite ? '构建设置仍待核验，请在构建页核对当前状态。' : '环境配置仍待核验，请在配置页核对当前状态。' }}</p>
      <div v-else class="worker-adopt-form"><button v-if="!release" type="button" class="quiet" :disabled="busy" @click="release = true; confirmName = ''"><Unlink :size="18"/>解除本机管理</button><form v-else class="form-stack" @submit.prevent="start('forget')"><label>输入完整名称确认解除<input v-model="confirmName" :disabled="busy" :placeholder="projectName" autocomplete="off" spellcheck="false"/></label><button class="danger" :disabled="busy || confirmName !== projectName"><Unlink :size="18"/>解除本机管理</button></form></div>
    </template>
    <form v-if="tab === 'deploy' && project" class="form-stack" @submit.prevent="start('deploy')">
      <div class="tunnel-modes" role="group" aria-label="部署环境"><button type="button" :class="{ selected: environment === 'preview' }" :aria-pressed="environment === 'preview'" :disabled="busy" @click="environment = 'preview'">预览</button><button type="button" :class="{ selected: environment === 'production' }" :aria-pressed="environment === 'production'" :disabled="busy" @click="environment = 'production'">生产</button></div>
      <label v-if="environment === 'preview'">预览分支<input v-model="branch" required maxlength="128" :disabled="busy" autocomplete="off" spellcheck="false"/></label>
      <p v-else class="meta">生产分支：{{ project.productionBranch }}</p>
      <PagesArtifactInput v-model="artifact" :tasks="tasks" :initial-git-hub="upstreamSource" :disabled="busy" @source-closed="upstreamSource = undefined" @update:model-value="buildReceipt = undefined" @built="buildReceipt = $event" @busy="inputBusy = $event" @changed="(task, message) => emit('changed', task, message)"/>
      <SourceBuildAssociation :receipt="buildReceipt" :disabled="busy" @clear="buildReceipt = undefined"/>
      <p v-if="artifact.files.length && !artifactSafe" class="notice" role="status">此产物不包含 Functions，不能覆盖当前项目。</p>
      <label>输入完整名称确认部署<input v-model="confirmName" :disabled="busy" :placeholder="projectName" autocomplete="off" spellcheck="false"/></label>
      <button class="primary" :disabled="busy || !canDeploy || !artifactSafe || !!validatePagesFiles(artifact.files) || confirmName !== projectName || environment === 'preview' && (!branch || branch === project.productionBranch)"><Upload :size="18"/>{{ environment === 'production' ? '部署到生产' : '部署到预览' }}</button>
    </form>
    <PagesDomainsPane v-if="tab === 'domains' && project" :account-id="accountId" :project-name="projectName" :project="project" :tasks="tasks" :maintenance="maintenance || reading || submitting || !!active" @busy="domainBusy = $event" @changed="(task, message) => emit('changed', task, message)" @record-changed="load"/>
    <PagesConfigPane v-if="tab === 'config' && project" :account-id="accountId" :project-name="projectName" :tasks="tasks" :maintenance="maintenance || reading || submitting || !!active" @busy="domainBusy = $event" @changed="(task, message) => emit('changed', task, message)" @record-changed="load"/>
    <PagesDeletePane v-if="tab === 'delete'" :account-id="accountId" :project-name="projectName" :tasks="tasks" :maintenance="maintenance || reading || submitting || !!active" @busy="domainBusy = $event" @changed="(task, message) => emit('changed', task, message)" @record-changed="load" @deleted="emit('close')"/>
    <PagesBuildPane v-if="tab === 'build' && project" :account-id="accountId" :project-name="projectName" :tasks="tasks" :maintenance="maintenance || reading || submitting || !!active" @busy="domainBusy = $event" @changed="(task, message) => emit('changed', task, message)" @record-changed="load"/>
    <PagesHistoryPane v-if="tab === 'history' && project" :account-id="accountId" :project-name="projectName" :project="project" :record="record" :tasks="tasks" :maintenance="maintenance || reading || submitting || !!active" @busy="domainBusy = $event" @changed="(task, message) => emit('changed', task, message)" @verify="failed = false; start('refresh')"/>
  </EditorDialog>
</template>
