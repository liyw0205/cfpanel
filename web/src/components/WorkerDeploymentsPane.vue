<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, RefreshCw, RotateCcw, X } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { WorkerDeploymentsSnapshot } from '../appTypes'

const props = defineProps<{ accountId: string; workerName: string; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; changed: [task?: Task, message?: string]; recordChanged: [] }>()
const snapshot = ref<WorkerDeploymentsSnapshot>(), target = ref(''), confirmName = ref(''), confirmSecrets = ref(false)
const loading = ref(false), submitting = ref(false), pending = ref(false), failed = ref(false), accepting = ref(false)
const taskId = ref(''), handled = ref('')
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const busy = computed(() => loading.value || submitting.value || pending.value || !!props.maintenance)
const unresolved = computed(() => snapshot.value?.record?.rollback?.status === 'unknown')
const managed = computed(() => snapshot.value?.record?.status === 'ready' && !snapshot.value.record.domainIntent && !snapshot.value.record.accessIntent && !snapshot.value.record.deleteIntent)
const current = computed(() => snapshot.value?.items[0])
const versions = computed(() => [...new Set(snapshot.value?.items.flatMap(item => item.versions.map(version => version.version_id)) || [])])
const requiresSecrets = computed(() => snapshot.value?.record?.rollback?.status === 'rejected' && snapshot.value.record.rollback.requiresSecrets && snapshot.value.record.rollback.targetVersionId === target.value)
const replacement = computed(() => unresolved.value && snapshot.value?.workerTag !== snapshot.value?.record?.rollback?.workerTag)
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/workers/${encodeURIComponent(props.workerName)}/deployments`
const controller = new AbortController()
let disposed = false

function isCurrent(version: string) {
  return current.value?.versions.length === 1 && current.value.versions[0]?.version_id === version && current.value.versions[0]?.percentage === 100
}
function choose(version: string) {
  target.value = version; confirmName.value = ''; confirmSecrets.value = false; accepting.value = false
}
async function load() {
  loading.value = true; failed.value = false
  try {
    const result = await api<WorkerDeploymentsSnapshot>(base, 'GET', undefined, undefined, controller.signal)
    if (!disposed) { snapshot.value = result; emit('recordChanged') }
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { loading.value = false }
}
async function finish(result: Task) {
  if (disposed || handled.value === result.taskId) return
  handled.value = result.taskId; pending.value = false
  await load()
  if (result.state === 'succeeded') { target.value = ''; confirmName.value = ''; confirmSecrets.value = false; accepting.value = false }
}
async function start(action: 'refresh' | 'rollback' | 'acknowledge') {
  if (busy.value) return
  submitting.value = true
  try {
    const body = action === 'refresh' ? { automatic: false } : {
      confirmName: confirmName.value, revision: snapshot.value?.record?.revision,
      fingerprint: snapshot.value?.fingerprint,
      ...(action === 'rollback' ? { targetVersionId: target.value, confirmSecrets: requiresSecrets.value && confirmSecrets.value } : {}),
    }
    const result = await api<Task>(`${base}/${action}`, 'POST', body, undefined, controller.signal)
    if (disposed) return
    taskId.value = result.taskId
    pending.value = activeTaskStates.includes(result.state)
    emit('changed', result, { refresh: '正在读取云端部署', rollback: '正在回滚 Worker 版本', acknowledge: '正在接受当前部署状态' }[action])
    const observed = props.tasks.find(item => item.taskId === result.taskId)
    const terminal = observed && !activeTaskStates.includes(observed.state) ? observed : result
    if (!activeTaskStates.includes(terminal.state)) await finish(terminal)
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { submitting.value = false }
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
watch(busy, value => emit('busy', value), { immediate: true })
onMounted(load)
onUnmounted(() => { disposed = true; controller.abort(); emit('busy', false) })
</script>

<template>
  <div class="form-stack worker-deployments">
    <div class="worker-detail-toolbar"><h3 class="subsection-title">云端部署</h3><button class="icon-button quiet" title="刷新云端部署" aria-label="刷新云端部署" :disabled="busy" @click="start('refresh')"><RefreshCw :size="18"/></button></div>
    <p v-if="loading" class="meta" role="status">正在读取云端部署</p>
    <p v-else-if="failed" class="meta">本次读取未完成，请重试刷新。</p>
    <template v-if="snapshot">
      <p v-if="!snapshot.items.length" class="meta">暂无可用的云端部署记录。</p>
      <p v-if="unresolved" class="notice" role="status">回滚结果待核验。刷新仅检查远端，不会重复提交。{{ replacement ? '同名 Worker 身份已改变，不会继续修改。' : '' }}</p>
      <p v-else-if="snapshot.record?.rollback?.status === 'verified'" class="notice" role="status">最近回滚已核验：{{ snapshot.record.rollback.targetVersionId }} · {{ snapshot.record.rollback.resultDeploymentId }}</p>
      <div v-if="snapshot.items.length" class="table-scroll"><table class="history-list"><thead><tr><th>时间 / 部署</th><th>版本与流量</th><th>操作</th></tr></thead><tbody>
        <tr v-for="(item, index) in snapshot.items" :key="item.id"><td><span v-if="index === 0" class="status-tag">当前部署</span><time v-if="item.created_on" class="meta">{{ new Date(item.created_on).toLocaleString() }}</time><span class="mono">{{ item.id }}</span></td><td><div v-for="version in item.versions" :key="version.version_id" class="deployment-version"><span class="mono">{{ version.version_id }}</span><span class="meta">{{ version.percentage }}%</span></div></td><td><div class="history-actions">
          <button v-for="version in item.versions" :key="version.version_id" type="button" class="icon-button quiet" :title="`回滚至 ${version.version_id}`" :aria-label="`回滚至 ${version.version_id}`" :disabled="busy || !managed || unresolved || isCurrent(version.version_id)" @click="choose(version.version_id)"><RotateCcw :size="18"/></button>
        </div></td></tr>
      </tbody></table></div>
      <p v-if="!managed" class="meta">回滚前需先接管 Worker，并完成其他待核验操作。</p>
      <p v-if="current && (current.versions.length !== 1 || current.versions[0]?.version_id !== snapshot.latestVersionId)" class="meta">当前部署不是最新上传版本的完整流量部署，代码编辑暂不可用，以免继承未部署的配置。可继续查看部署或回滚。</p>
      <form v-if="target && !unresolved" class="worker-adopt-form" @submit.prevent="start('rollback')">
        <div class="worker-detail-toolbar"><h3 class="subsection-title">确认版本回滚</h3><button class="icon-button quiet" type="button" title="取消回滚" aria-label="取消回滚" :disabled="busy" @click="choose('')"><X :size="18"/></button></div>
        <label>目标版本<select :value="target" :disabled="busy" @change="choose(($event.target as HTMLSelectElement).value)"><option v-for="version in versions" :key="version" :value="version" :disabled="isCurrent(version)">{{ version }}</option></select></label>
        <p>目标版本将承接 100% 流量，恢复该版本的代码、版本化配置和关联静态资产。不会回滚 KV、D1、R2 数据、域名路由或非版本化设置。</p>
        <p v-if="requiresSecrets" class="notice">Cloudflare 已拒绝普通回滚：Secret 与目标版本不兼容。再次确认将使用强制回滚，可能移除近期添加的 Secret。</p>
        <label v-if="requiresSecrets" class="checkbox-label"><input v-model="confirmSecrets" type="checkbox" :disabled="busy"/>已核对 Secret 变化，仍要强制回滚</label>
        <label>输入完整名称确认回滚<input v-model="confirmName" :disabled="busy" :placeholder="workerName" autocomplete="off" spellcheck="false"/></label>
        <button type="submit" class="primary" :disabled="busy || !managed || confirmName !== workerName || isCurrent(target) || requiresSecrets && !confirmSecrets"><RotateCcw :size="18"/>{{ requiresSecrets ? '确认强制回滚' : '确认回滚版本' }}</button>
      </form>
      <template v-if="unresolved && !replacement">
        <button v-if="!accepting" type="button" class="quiet" :disabled="busy" @click="accepting = true; confirmName = ''"><Check :size="18"/>接受当前部署，不重试回滚</button>
        <form v-else class="worker-adopt-form" @submit.prevent="start('acknowledge')">
          <p>仅解除本机待核验状态，接受当前云端部署，不会提交回滚。确认后仍需自行核对业务是否正常。</p>
          <label>输入完整名称确认接受<input v-model="confirmName" :disabled="busy" :placeholder="workerName" autocomplete="off" spellcheck="false"/></label>
          <button class="quiet" type="submit" :disabled="busy || confirmName !== workerName"><Check :size="18"/>确认接受当前部署</button>
        </form>
      </template>
    </template>
  </div>
</template>

<style scoped>
.worker-deployments { min-width: 0; }
.history-list { min-width: 0; }
.history-list th, .history-list td { padding: 12px 8px; overflow-wrap: anywhere; }
.history-list time { display: block; margin: 4px 0; }
.deployment-version { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin: 4px 0; }
.history-actions { display: flex; flex-wrap: wrap; gap: 4px; }
.history-actions button { flex-shrink: 0; }
</style>
