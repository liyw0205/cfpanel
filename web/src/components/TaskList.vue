<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { CircleCheck, CircleAlert, Eraser, RotateCw, X } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import EditorDialog from './EditorDialog.vue'
import ErrorNotice from './ErrorNotice.vue'
import type { Task } from '../types'
import { activeTaskStates as activeStates, taskCategories, taskCategory, taskNames as names } from '../taskFeedback'
const props = defineProps<{ tasks: Task[]; allTasks?: Task[] }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string] }>()
const hasActive = computed(() => props.tasks.some(task => activeStates.includes(task.state)))
const now = ref(Date.now())
let clock: ReturnType<typeof setInterval> | undefined
function syncClock() {
  clearInterval(clock); clock = undefined
  if (!hasActive.value || document.visibilityState !== 'visible') return
  now.value = Date.now()
  clock = setInterval(() => { now.value = Date.now() }, 1000)
}
function duration(task: Task) {
  const end = activeStates.includes(task.state) ? now.value : Date.parse(task.finishedAt || task.changedAt || task.startedAt)
  const seconds = (end - Date.parse(task.startedAt)) / 1000
  return Number.isFinite(seconds) ? Math.max(0, seconds).toFixed(1) : '0.0'
}
watch(hasActive, syncClock)
onMounted(() => { syncClock(); document.addEventListener('visibilitychange', syncClock) })
onUnmounted(() => { clearInterval(clock); document.removeEventListener('visibilitychange', syncClock) })
const cleanupID = ref(''), confirmName = ref(''), cleanupBusy = ref(false)
const cleanupTask = computed(() => props.tasks.find(task => task.taskId === cleanupID.value))
const resumeID = ref(''), resumeBusy = ref(false)
const resumeTask = computed(() => props.tasks.find(task => task.taskId === resumeID.value))
let cleanupKey = ''
let resumeKey = ''
watch(confirmName, () => { cleanupKey = '' })
function canCleanup(task: Task) {
  return task.kind === 'tunnel.delete' && task.state === 'partial' && task.result?.remoteDeleted === true && task.result?.cleanupPending === true &&
    typeof task.result.localStateHash === 'string' && /^[a-f0-9]{64}$/.test(task.result.localStateHash) &&
    typeof task.result.localRuntimeMode === 'string' && ['process', 'systemd', 'none'].includes(task.result.localRuntimeMode) &&
    (task.result.localRuntimeMode !== 'systemd' || task.result.localSystemdScope === 'user' || task.result.localSystemdScope === 'system')
}
function cleanupBlocked(task: Task) {
  return cleanupBusy.value || (props.allTasks || props.tasks).some(item => activeStates.includes(item.state) && (item.targetId === task.targetId || item.kind === 'cloudflared.install' || item.kind.startsWith('backup.')))
}
function openCleanup(task: Task) {
  confirmName.value = ''
  cleanupKey = ''
  cleanupID.value = task.taskId
}
async function retryCleanup() {
  const task = cleanupTask.value
  if (!task || cleanupBlocked(task) || !canCleanup(task) || confirmName.value !== task.result?.name) return
  cleanupBusy.value = true
  if (!cleanupKey) cleanupKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
  try {
    const cleanup = await api<Task>(`tasks/${task.taskId}/cleanup`, 'POST', { confirmName: confirmName.value }, cleanupKey)
    cleanupID.value = ''
    emit('changed', cleanup, '本地清理任务已创建')
  } catch (e) { reportError(e) }
  finally { cleanupBusy.value = false }
}
function resumeBlocked() {
  return resumeBusy.value || (props.allTasks || props.tasks).some(item => activeStates.includes(item.state) && (item.kind === 'cloudflared.install' || item.kind.startsWith('cloudflare.') || item.kind.startsWith('tunnel.') || item.kind.startsWith('backup.')))
}
function openResume(task: Task) {
  resumeKey = ''
  resumeID.value = task.taskId
}
async function resumeCreation() {
  const task = resumeTask.value
  if (!task?.canResume || resumeBlocked()) return
  resumeBusy.value = true
  if (!resumeKey) resumeKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
  try {
    const recovery = await api<Task>(`tasks/${task.taskId}/resume`, 'POST', { confirm: true }, resumeKey)
    resumeID.value = ''
    emit('changed', recovery, '创建恢复任务已提交')
  } catch (e) { reportError(e) }
  finally { resumeBusy.value = false }
}
const states: Record<string, string> = { queued: '排队中', running: '进行中', waiting_user: '等待授权', succeeded: '已完成', failed: '失败', partial: '部分完成', cancelling: '取消中', cancelled: '已取消', interrupted: '已中断' }
Object.assign(states, { rolled_back: '已回滚' })
const phases: Record<string, string> = { queued: '排队', preparing: '准备', downloading: '下载', verifying: '校验', switching: '替换', authorizing: '发起授权', waiting_user: '等待浏览器授权', verifying_authorization: '验证授权', saving_authorization: '保存授权', clearing_local_authorization: '清除本机证书', reading_remote_tunnels: '读取远端隧道' }
Object.assign(phases, { diagnosing_configuration: '检查本地配置', diagnosing_dns: '诊断源站 DNS', diagnosing_tcp: '诊断源站 TCP', diagnosing_tls: '诊断源站 TLS', diagnosing_http: '诊断源站 HTTP' })
Object.assign(phases, { checking_worker_name: '检查 Worker 名称', uploading_worker: '上传 Worker 与配置', verifying_worker: '核验代码与配置', reading_worker_settings: '读取 Worker 配置', adopting_worker: '接管 Worker', releasing_worker_reference: '解除本机管理' })
Object.assign(phases, { uploading_worker_assets: '上传 Worker 静态资源' })
Object.assign(phases, { checking_source_build: '检查源码与执行器', building_source_container: '独立构建源码', validating_build_artifact: '校验构建产物' })
Object.assign(phases, { resolving_github_source: '解析 GitHub 版本', downloading_github_source: '下载固定 Commit 源码', validating_github_source: '校验 GitHub 源码' })
Object.assign(phases, { reading_worker_deletion: '读取 Worker 删除范围与状态', checking_worker_deletion: '核对 Worker 删除范围', saving_worker_deletion_snapshot: '保存删除前源码与配置快照', detaching_worker_domain: '解除 Worker 域名', detaching_worker_route: '解除 Worker 路由', deleting_worker: '删除 Worker', verifying_worker_deletion: '核验 Worker 删除结果', acknowledging_worker_deletion: '接受当前 Worker 删除状态' })
Object.assign(phases, { checking_worker_update: '检查线上版本与配置', saving_worker_snapshot: '保存修改前的源码与配置快照', updating_worker: '更新 Worker 代码与变量', verifying_worker_update: '核验更新后的版本与配置' })
Object.assign(phases, { reading_worker_deployments: '读取 Worker 云端部署', checking_worker_rollback: '检查回滚版本和当前部署', deploying_worker_version: '提交版本回滚', verifying_worker_rollback: '只读核验回滚部署', acknowledging_worker_rollback: '接受当前部署，不重试回滚' })
Object.assign(phases, { reading_worker_domains: '读取 Worker 域名', reading_worker_zones: '读取可用区域', checking_worker_domain: '检查域名与区域', writing_worker_domain: '提交域名变更', verifying_worker_domain: '核验域名结果', acknowledging_worker_domains: '确认当前域名状态' })
Object.assign(phases, { reading_worker_access: '读取路由或访问设置', checking_worker_access: '核对入口身份与状态', writing_worker_access: '提交入口变更', verifying_worker_access: '核验入口变更', acknowledging_worker_access: '确认当前入口状态' })
Object.assign(phases, { restarting: '重启并恢复隧道', rollback: '正在回滚' })
Object.assign(phases, { checking_pages_config: '核对 Pages 环境配置', checking_pages_resources: '校验 Pages 绑定资源', writing_pages_config: '保存 Pages 环境配置', verifying_pages_config: '核验 Pages 环境配置', acknowledging_pages_config: '接受当前 Pages 配置' })
Object.assign(phases, { reading_pages_deployments: '读取 Pages 部署记录', reading_pages_logs: '读取 Pages 构建日志' })
Object.assign(phases, { checking_pages_operation: '核对 Pages 部署目标', submitting_pages_operation: '提交 Pages 部署操作', verifying_pages_operation: '核验 Pages 部署状态' })
Object.assign(phases, { reading_pages_dns: '读取 Pages DNS 与域名身份', checking_dns_record: '核对 DNS 写入', writing_dns_record: '提交 DNS 记录变更', verifying_dns_write: '只读核验 DNS 写入' })
Object.assign(phases, { reading_pages_deletion: '读取 Pages 删除范围与状态', checking_pages_deletion: '核对 Pages 删除范围', deleting_pages_project: '删除 Pages 项目', verifying_pages_deletion: '核验 Pages 删除结果', acknowledging_pages_deletion: '接受当前 Pages 删除状态' })
Object.assign(phases, { reading_dns_routes: '读取已有 DNS', packing_backup: '打包配置', saving_backup: '保存备份', restoring_backup: '恢复配置' })
Object.assign(phases, { verifying_dns_token: '验证 DNS Token', clearing_local_dns_token: '清除本地 DNS Token', reading_cloudflare_zones: '读取可访问区域', reading_cloudflare_records: '读取 DNS 记录' })
Object.assign(phases, { scanning_selected_dns_zones: '扫描所选 DNS 区域' })
Object.assign(phases, { stopping_running_tunnels: '停止原运行隧道', switching_binary: '替换二进制', restoring_running_tunnels: '恢复原运行隧道', rolling_back: '回滚旧版本', waiting_remote_disconnect: '等待远端连接排空' })
Object.assign(phases, { checking_remote_name: '核验远端名称', creating_remote_tunnel: '创建远端隧道', saving_local_configuration: '保存本机配置', configuring_dns: '设置 DNS', starting_tunnel: '启动本机进程', stopping_tunnel: '停止本机进程', restarting_tunnel: '重启本机进程', updating_start_policy: '保存自启策略', saving_configuration: '保存配置', checking_tunnel: '核验删除目标', stopping_local_tunnel: '停止本机实例', deleting_remote_tunnel: '删除远端隧道', cleaning_local_tunnel: '清理本机文件', saving_tunnel_credentials: '保存凭据' })
Object.assign(phases, { verifying_legacy_account: '核验旧账号与远端隧道' })
Object.assign(phases, { verifying_tunnel_credentials: '核验凭据与远端隧道', verifying_legacy_tunnel: '核验迁移隧道' })
Object.assign(phases, { checking_local_cleanup: '核验本地清理证据', local_cleanup_completed: '本地清理完成' })
Object.assign(phases, { recovering_creation: '核验并恢复创建', startup_recovery: '恢复核验' })
async function cancel(task: Task) { try { await api(`tasks/${task.taskId}/cancel`, 'POST'); emit('changed', undefined, '取消请求已提交') } catch (e) { reportError(e) } }
</script>
<template>
  <p v-if="tasks.length === 0" class="empty">暂无任务</p>
  <article v-for="task in tasks" :key="task.taskId" class="task-row">
    <div class="task-heading"><div><strong>{{ names[task.kind] || task.kind }}</strong><span class="badge" :class="task.state"><CircleCheck v-if="task.state === 'succeeded'" :size="14"/><CircleAlert v-else-if="task.error" :size="14"/>{{ states[task.state] || task.state }}</span></div><button v-if="task.canCancel" class="icon-button quiet" title="取消任务" @click="cancel(task)"><X :size="17"/></button></div>
    <div class="meta" aria-live="polite">{{ activeStates.includes(task.state) ? phases[task.phase] || task.phase : states[task.state] || task.state }} · {{ new Date(task.startedAt).toLocaleString() }}<span class="task-duration" aria-live="off"> · {{ activeStates.includes(task.state) ? '已等待' : '耗时' }} {{ duration(task) }} 秒</span></div>
    <div class="meta">{{ taskCategories[taskCategory(task.kind)] }}<span v-if="task.automatic"> · 自动刷新</span> · <span class="mono">{{ task.targetId }}</span></div>
    <div v-if="task.deadlineAt && task.canCancel" class="meta">截止时间 {{ new Date(task.deadlineAt).toLocaleString() }}</div>
    <div v-if="task.total > 0" class="download-progress"><progress :value="task.bytes" :max="task.total"></progress><span>{{ (task.bytes / 1048576).toFixed(1) }} / {{ (task.total / 1048576).toFixed(1) }} MB</span></div>
    <ErrorNotice :error="task.error"/>
    <p v-if="task.kind === 'tunnel.dns.discover' && task.result?.scope" class="meta">区域 {{ task.result.completedZones }} / {{ task.result.zoneCount }} · {{ task.result.pages }} 页 · {{ task.result.candidates }} 条候选 · {{ task.result.complete ? '分页已完成' : '尚未完成' }}</p>
    <ErrorNotice v-if="typeof task.result?.dnsError === 'string'" :error="task.result.dnsError"/>
    <p v-if="task.kind === 'cloudflared.install' && task.result?.rolledBack" class="notice">已恢复旧二进制<span v-if="task.result.runtimeRestored">与原运行隧道</span></p>
    <p v-if="task.result?.recoveryRequired" class="error">恢复未完成，需要检查本机状态</p>
    <p v-if="task.result?.manualReview" class="notice">结果需要人工核验，不会自动重试远端操作</p>
    <p v-if="task.result?.dnsOutcome === 'unknown'" class="notice">DNS 结果尚不能确定，请在 Cloudflare 核对记录</p>
    <div v-if="task.result && task.kind === 'tunnel.create'" class="meta"><div v-if="task.result.name">{{ task.result.name }}</div><span v-if="task.result.tunnelCreated">远端已创建</span><span v-if="task.result.creationUncertain">远端结果待核验</span><span v-if="task.result.configReady"> · 配置就绪</span><span v-if="task.result.dnsConfigured"> · DNS 已设置</span><span v-if="task.result.started"> · 本机已启动</span><div v-if="task.result.id" class="mono">{{ task.result.id }}</div></div>
    <div v-if="task.result && ['tunnel.delete', 'tunnel.cleanup'].includes(task.kind)" class="meta"><span v-if="task.result.remoteDeleted">远端已删除</span><span v-if="task.result.localCleaned"> · 本地已清理</span><span v-else-if="task.result.cleanupPending"> · 本地清理待完成</span><span v-if="task.result.dnsPreserved"> · DNS 记录保留</span><div v-if="task.result.name" class="mono">{{ task.result.name }}</div></div>
    <div v-if="canCleanup(task)" class="form-actions"><button :disabled="cleanupBlocked(task)" @click="openCleanup(task)"><Eraser :size="18"/>清理本地残留</button></div>
    <div v-if="task.canResume" class="form-actions"><button :disabled="resumeBlocked()" @click="openResume(task)"><RotateCw :size="18"/>核验并恢复</button></div>
    <details v-if="task.result && Object.keys(task.result).length" class="task-result"><summary>结果 JSON</summary><pre>{{ JSON.stringify(task.result, null, 2) }}</pre></details>
  </article>
  <EditorDialog v-if="cleanupTask" title="清理本地残留" :busy="cleanupBusy" @close="cleanupID = ''">
    <form class="form-stack" @submit.prevent="retryCleanup">
      <p class="notice">仅清理本机隧道文件与托管服务，保留 DNS 记录。</p>
      <p class="mono">{{ cleanupTask.result?.name }}</p>
      <label>输入隧道名称确认<input v-model="confirmName" required autocomplete="off" :disabled="cleanupBusy"/></label>
      <div class="form-actions"><button class="danger" :disabled="cleanupBlocked(cleanupTask) || !canCleanup(cleanupTask) || confirmName !== cleanupTask.result?.name"><Eraser :size="18"/>确认清理</button></div>
    </form>
  </EditorDialog>
  <EditorDialog v-if="resumeTask" title="恢复隧道创建" :busy="resumeBusy" @close="resumeID = ''">
    <form class="form-stack" @submit.prevent="resumeCreation">
      <p class="mono">{{ resumeTask.result?.name || resumeTask.taskId }}</p>
      <p class="notice">恢复本机配置，可能继续原先选择的 DNS 和启动操作。不会重复创建隧道，也不会重试结果不确定的 DNS。</p>
      <p v-if="!resumeTask.canResume" class="error">任务状态已变化，当前不能恢复。</p>
      <div class="form-actions"><button :disabled="resumeBlocked() || !resumeTask.canResume"><RotateCw :size="18"/>确认恢复</button></div>
    </form>
  </EditorDialog>
</template>
