<script setup lang="ts">
import BuildSourceDetails from './BuildSourceDetails.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { Check, RefreshCw, Trash2, Unlink } from '@lucide/vue'
import { api } from '../api'
import { workerQueueDelayLabel } from '../workerQueues.mjs'
import { presentError } from '../errors'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { WorkerSnapshot } from '../appTypes'
import type { GitHubSelection, SourceBuildQueueConsumer } from '../sourceBuildTypes'
import type { Queue } from '../queueTypes'
import EditorDialog from './EditorDialog.vue'
import WorkerDomainsPane from './WorkerDomainsPane.vue'
import WorkerAccessPane from './WorkerAccessPane.vue'
import WorkerUpdatePane from './WorkerUpdatePane.vue'
import WorkerDeletePane from './WorkerDeletePane.vue'
import WorkerHistoryPane from './WorkerHistoryPane.vue'
import WorkerDeploymentsPane from './WorkerDeploymentsPane.vue'
import WorkerAnalyticsPane from './WorkerAnalyticsPane.vue'
import WorkerQueueConsumersPane from './WorkerQueueConsumersPane.vue'
import WorkerCronsPane from './WorkerCronsPane.vue'
import QueueManagerDialog from './QueueManagerDialog.vue'

const props = defineProps<{
  accountId: string
  workerName: string
  tasks: Task[]
  maintenance?: boolean
}>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string]; close: [] }>()

const snapshot = ref<WorkerSnapshot>()
const tab = ref<'configuration' | 'domains' | 'routes' | 'workers-dev' | 'update' | 'deletion' | 'history' | 'deployments' | 'analytics' | 'consumers' | 'crons'>('configuration')
const cronBusy = ref(false), cronHistory = ref('')
const consumerBusy = ref(false), consumerQueue = ref<Queue>(), consumerSource = ref<SourceBuildQueueConsumer>()
function selectConsumerQueue(queue: Queue, source?: SourceBuildQueueConsumer) { consumerQueue.value = queue; consumerSource.value = source }
const domainBusy = ref(false)
const accessBusy = ref(false)
const updateBusy = ref(false)
const deleteBusy = ref(false)
const deploymentsBusy = ref(false)
const editorOpen = ref(false)
const historyBusy = ref(false), historySource = ref(''), editorGeneration = ref(0)
const historyConfig = ref(false)
const upstreamSource = ref<GitHubSelection>()
const deleted = ref(false)
const confirmName = ref('')
const releaseName = ref('')
const release = ref(false)
const action = ref<'refresh' | 'adopt' | 'forget'>('refresh')
const taskId = ref('')
const submitting = ref(false)
const pending = ref(false)
const error = ref('')
const handled = ref('')
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const busy = computed(() => props.maintenance || submitting.value || pending.value || domainBusy.value || accessBusy.value || updateBusy.value || deleteBusy.value || historyBusy.value || deploymentsBusy.value || consumerBusy.value || cronBusy.value)
const rollbackPending = computed(() => snapshot.value?.record?.rollback?.status === 'unknown')
const cronPending = computed(() => !!snapshot.value?.record?.cronIntent)
const canEdit = computed(() => !deleted.value && !rollbackPending.value && !cronPending.value && snapshot.value?.record?.status === 'ready' && !snapshot.value.record.domainIntent && !snapshot.value.record.accessIntent && !snapshot.value.record.deleteIntent)
function handleDeleted() { deleted.value = true; editorOpen.value = false; snapshot.value = undefined }

function loadHistoryCrons(id: string) {
  if (busy.value || !canEdit.value || editorOpen.value) return
  cronHistory.value = id
  tab.value = 'crons'
}

function loadHistoryCode(id: string, restoreConfig: boolean) {
  if (busy.value || !canEdit.value) return
  upstreamSource.value = undefined
  historySource.value = id
  historyConfig.value = restoreConfig
  editorGeneration.value++
  editorOpen.value = true
  tab.value = 'update'
}
function selectUpstream(value: GitHubSelection) {
  if (busy.value || !canEdit.value || editorOpen.value) return
  upstreamSource.value = value
  historySource.value = ''; historyConfig.value = false
  editorGeneration.value++; editorOpen.value = true; tab.value = 'update'
}
const drifted = computed(() => snapshot.value?.worker && snapshot.value.record?.status === 'ready' && snapshot.value.record.fingerprint !== snapshot.value.worker.fingerprint)
const recordLabel = computed(() => {
  const record = snapshot.value?.record
  if (!record) return '尚未接管'
  if (cronPending.value) return 'Cron 修改结果待核验'
  if (rollbackPending.value) return '回滚结果待核验'
  if (record.deleteIntent) return '删除结果待核验'
  if (record.status === 'unknown') return '部署结果待核验'
  if (record.status === 'deploying') return 'Worker 正在部署'
  if (record.status === 'failed') return '最近部署失败'
  return record.ownership === 'created' ? '由 CFPanel 创建' : '已接管'
})

async function load() {
  if (deleted.value) return
  error.value = ''
  try {
    snapshot.value = await api<WorkerSnapshot>(`apps/accounts/${encodeURIComponent(props.accountId)}/workers/${encodeURIComponent(props.workerName)}`)
  } catch (cause) {
    error.value = presentError(cause)
  }
}

async function start(kind: 'refresh' | 'adopt' | 'forget') {
  if (busy.value || kind !== 'refresh' && cronPending.value) return
  submitting.value = true
  error.value = ''
  action.value = kind
  try {
    const path = `apps/accounts/${encodeURIComponent(props.accountId)}/workers/${encodeURIComponent(props.workerName)}`
    const body = kind === 'refresh' ? { automatic: false }
      : kind === 'forget' ? { confirmName: releaseName.value, revision: snapshot.value?.record?.revision }
        : { confirmName: confirmName.value, fingerprint: snapshot.value?.worker?.fingerprint || '' }
    const result = await api<Task>(`${path}/${kind}`, 'POST', body)
    taskId.value = result.taskId
    pending.value = activeTaskStates.includes(result.state)
    emit('changed', result, { refresh: '正在读取 Worker 配置', adopt: '正在接管 Worker', forget: '正在解除本机管理' }[kind])
    if (!pending.value) await finish(result)
  } catch (cause) {
    error.value = presentError(cause)
  } finally {
    submitting.value = false
  }
}

async function finish(result: Task) {
  if (!result.taskId || handled.value === result.taskId) return
  handled.value = result.taskId
  pending.value = false
  await load()
  if (result.state === 'succeeded') {
    confirmName.value = ''
    if (action.value === 'forget') { emit('close'); return }
  } else {
    error.value = result.error ? presentError(result.error) : '操作未完成，请查看日志。'
  }
}

watch(task, result => {
  if (!result || activeTaskStates.includes(result.state)) return
  void finish(result)
})

onMounted(async () => {
  await load()
  if (snapshot.value?.record?.deleteIntent) tab.value = 'deletion'
  else if (rollbackPending.value) tab.value = 'deployments'
  else if (cronPending.value) tab.value = 'crons'
  else await start('refresh')
})
</script>

<template>
  <QueueManagerDialog v-if="consumerQueue" :account-id="accountId" provider="workers" :initial-queue="consumerQueue" :worker-name="workerName" :source-draft="consumerSource" :tasks="tasks" :disabled="maintenance" @changed="(task, message) => emit('changed', task, message)" @close="consumerQueue = undefined; consumerSource = undefined"/>
  <EditorDialog v-else :title="`Worker：${workerName}`" :busy="busy" wide @close="emit('close')">
    <div class="tunnel-modes" role="tablist" aria-label="Worker 详情">
      <button role="tab" :aria-selected="tab === 'configuration'" :class="{ selected: tab === 'configuration' }" :disabled="busy || deleted" @click="tab = 'configuration'">配置</button>
      <button role="tab" :aria-selected="tab === 'update'" :class="{ selected: tab === 'update' }" :disabled="busy || !canEdit" @click="editorOpen = true; tab = 'update'">代码与配置</button>
      <button role="tab" :aria-selected="tab === 'domains'" :class="{ selected: tab === 'domains' }" :disabled="busy || deleted" @click="tab = 'domains'">域名</button>
      <button role="tab" :aria-selected="tab === 'routes'" :class="{ selected: tab === 'routes' }" :disabled="busy || deleted" @click="tab = 'routes'">路由</button>
      <button role="tab" :aria-selected="tab === 'workers-dev'" :class="{ selected: tab === 'workers-dev' }" :disabled="busy || deleted" @click="tab = 'workers-dev'">workers.dev</button>
      <button role="tab" :aria-selected="tab === 'history'" :class="{ selected: tab === 'history' }" :disabled="busy" @click="tab = 'history'">历史</button>
      <button role="tab" :aria-selected="tab === 'deployments'" :class="{ selected: tab === 'deployments' }" :disabled="busy || deleted" @click="tab = 'deployments'">云端部署</button>
      <button role="tab" :aria-selected="tab === 'analytics'" :class="{ selected: tab === 'analytics' }" :disabled="busy || deleted" @click="tab = 'analytics'">监控</button>
      <button role="tab" :aria-selected="tab === 'consumers'" :class="{ selected: tab === 'consumers' }" :disabled="busy || deleted || editorOpen" @click="tab = 'consumers'">队列消费者</button>
      <button role="tab" :aria-selected="tab === 'crons'" :class="{ selected: tab === 'crons' }" :disabled="busy || deleted || editorOpen" @click="cronHistory = ''; tab = 'crons'">Cron</button>
      <button role="tab" :aria-selected="tab === 'deletion'" :class="{ selected: tab === 'deletion' }" :disabled="busy" @click="tab = 'deletion'"><Trash2 :size="16"/>删除</button>
    </div>
    <WorkerDomainsPane v-if="tab === 'domains'" :account-id="accountId" :worker-name="workerName" :tasks="tasks" :maintenance="maintenance" @busy="domainBusy = $event" @changed="(task, message) => emit('changed', task, message)" @record-changed="load"/>
    <WorkerAccessPane v-if="tab === 'routes' || tab === 'workers-dev'" :key="tab" :mode="tab" :account-id="accountId" :worker-name="workerName" :tasks="tasks" :maintenance="maintenance" @busy="accessBusy = $event" @changed="(task, message) => emit('changed', task, message)" @record-changed="load"/>
    <div v-if="editorOpen" v-show="tab === 'update'"><WorkerUpdatePane :key="editorGeneration" :snapshot-id="historySource" :restore-config="historyConfig" :initial-git-hub="upstreamSource" :account-id="accountId" :worker-name="workerName" :tasks="tasks" :maintenance="maintenance" @busy="updateBusy = $event" @changed="(task, message) => emit('changed', task, message)" @finished="editorOpen = false; upstreamSource = undefined; historySource = ''; historyConfig = false; tab = 'configuration'; load()"/></div>
    <WorkerHistoryPane v-if="tab === 'history'" :account-id="accountId" :worker-name="workerName" :can-edit="canEdit" :can-load-crons="!!canEdit && !editorOpen" :maintenance="maintenance" :revision="snapshot?.record?.revision" :tasks="tasks" @busy="historyBusy = $event" @changed="task => emit('changed', task)" @load-code="loadHistoryCode" @load-crons="loadHistoryCrons"/>
    <WorkerCronsPane v-if="tab === 'crons'" :account-id="accountId" :worker-name="workerName" :history-id="cronHistory" :tasks="tasks" :maintenance="maintenance" @busy="cronBusy = $event" @changed="(task, message) => emit('changed', task, message)" @record-changed="load"/>
    <WorkerDeploymentsPane v-if="tab === 'deployments'" :account-id="accountId" :worker-name="workerName" :tasks="tasks" :maintenance="maintenance" @busy="deploymentsBusy = $event" @changed="(task, message) => emit('changed', task, message)" @record-changed="load"/>
    <WorkerAnalyticsPane v-if="tab === 'analytics'" :account-id="accountId" :worker-name="workerName" :maintenance="maintenance"/>
    <WorkerQueueConsumersPane v-if="tab === 'consumers'" :account-id="accountId" :worker-name="workerName" :source="snapshot?.record?.buildSource?.receipt.params.queueConsumers" :disabled="maintenance" @busy="consumerBusy = $event" @select="selectConsumerQueue"/>
    <p v-if="deleted" class="notice" role="status">Worker 已删除，数据资源保留。删除前快照仍可在历史中查看和下载。</p>
    <WorkerDeletePane v-if="tab === 'deletion'" :account-id="accountId" :worker-name="workerName" :tasks="tasks" :maintenance="maintenance" @busy="deleteBusy = $event" @changed="(task, message) => emit('changed', task, message)" @record-changed="load" @deleted="handleDeleted"/>
    <template v-if="tab === 'configuration'">
    <div class="worker-detail-toolbar">
      <div>
        <p class="meta">{{ drifted ? '检测到远端配置变化' : recordLabel }}</p>
      </div>
      <button class="icon-button quiet" type="button" title="重新读取 Worker 配置" aria-label="重新读取 Worker 配置" :disabled="busy" @click="start('refresh')"><RefreshCw :size="18"/></button>
    </div>
    <p v-if="error" class="notice error-notice" role="alert">{{ error }}</p>
    <p v-if="!snapshot?.worker && !error" class="meta" role="status">{{ busy ? '正在读取 Worker 配置' : '尚未读取到远端配置' }}</p>
    <template v-if="snapshot?.worker">
      <dl class="worker-detail-grid">
        <div><dt>最近修改</dt><dd>{{ snapshot.worker.modifiedAt ? new Date(snapshot.worker.modifiedAt).toLocaleString() : '未知' }}</dd></div>
        <div><dt>模块</dt><dd>{{ snapshot.worker.hasModules ? '包含模块' : '未报告模块' }} · {{ snapshot.worker.hasAssets ? '包含静态资源' : '无静态资源' }}</dd></div>
        <div><dt>兼容日期</dt><dd>{{ snapshot.worker.compatibilityDate || '未设置' }}</dd></div>
        <div><dt>兼容标记</dt><dd>{{ snapshot.worker.compatibilityFlags?.join('、') || '无' }}</dd></div>
        <div><dt>ETag</dt><dd class="mono">{{ snapshot.worker.etag || '未提供' }}</dd></div>
      </dl>
      <h3 class="subsection-title">配置与资源绑定</h3>
      <div class="table-scroll"><table class="worker-binding-table"><thead><tr><th>名称</th><th>类型</th><th>值 / 状态</th></tr></thead><tbody>
        <tr v-for="binding in snapshot.worker.bindings" :key="binding.name"><td class="mono">{{ binding.name }}</td><td>{{ binding.type }}</td><td><code v-if="binding.text !== undefined">{{ binding.text }}</code><span v-else-if="binding.className">{{ binding.scriptName || workerName }} / {{ binding.className }} · {{ binding.namespaceId }}</span><span v-else-if="binding.service">{{ binding.service }}{{ binding.entrypoint ? ` · ${binding.entrypoint}` : '' }}</span><span v-else-if="binding.queueName">{{ binding.queueName }} · {{ workerQueueDelayLabel(binding.deliveryDelay) }}{{ binding.queueEditable ? '' : ' · 扩展配置' }}</span><span v-else-if="binding.resource">{{ binding.resource }}{{ binding.jurisdiction ? ` · ${binding.jurisdiction}` : '' }}</span><span v-else>{{ binding.sensitive ? '已配置，值不回读' : '未提供值' }}</span></td></tr>
        <tr v-if="!snapshot.worker.bindings.length"><td colspan="3" class="meta">没有配置项或资源绑定</td></tr>
      </tbody></table></div>
      <BuildSourceDetails :source="snapshot.record?.buildSource" :can-select="!!canEdit && !editorOpen" :disabled="busy" @select="selectUpstream"/>
      <form v-if="!snapshot.record || snapshot.record.status !== 'ready'" class="worker-adopt-form" @submit.prevent="start('adopt')">
        <p>{{ snapshot.record ? '本次部署尚未核验成功。确认接管表示接受当前远端配置，Secret 原值无法回读。' : '接管只保存本机管理记录，不会修改 Cloudflare 上的 Worker。' }}</p>
        <label>输入完整名称确认接管<input v-model="confirmName" :disabled="busy" :placeholder="workerName" autocomplete="off" spellcheck="false"/></label>
        <button class="primary" type="submit" :disabled="busy || cronPending || confirmName !== workerName"><Check :size="18"/>{{ snapshot.record ? '接受当前配置并接管' : '确认接管' }}</button>
      </form>
      <p v-else class="notice">{{ snapshot.record.ownership === 'created' ? '由 CFPanel 创建。' : '已由 CFPanel 接管。' }}{{ drifted ? '当前配置与记录不同，后续修改前应先核对差异。' : '' }}</p>
    </template>
    <div v-if="snapshot?.record" class="worker-adopt-form">
      <button v-if="!release" class="quiet" type="button" :disabled="busy || cronPending || rollbackPending || !!snapshot.record.accessIntent || !!snapshot.record.domainIntent || !!snapshot.record.deleteIntent" @click="release = true"><Unlink :size="18"/>解除本机管理</button>
      <form v-else class="form-stack" @submit.prevent="start('forget')">
        <p>仅移除本机管理记录，保留远端 Worker 和绑定资源。待核验的部署须先接管，或经远端完整列表确认不存在。</p>
        <label>输入完整名称确认解除<input v-model="releaseName" :disabled="busy" :placeholder="workerName" autocomplete="off" spellcheck="false"/></label>
        <button class="quiet danger" type="submit" :disabled="busy || cronPending || releaseName !== workerName"><Unlink :size="18"/>确认解除本机管理</button>
      </form>
    </div>
    </template>
  </EditorDialog>
</template>
