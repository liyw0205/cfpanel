<script setup lang="ts">
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import { Activity, Cable, Copy, Eraser, FileText, FileUp, Globe, History, KeyRound, Pencil, Play, Plus, RefreshCw, RotateCw, Save, Search, Square, Trash2 } from '@lucide/vue'
import { ApiError, api } from '../api'
import { copyText } from '../clipboard'
import { notify } from '../feedback'
import type { AccountProfile, Config, IngressConfig, OriginRequest, RemoteSnapshot, Task, TunnelDiagnostic, TunnelFilters, TunnelView } from '../types'
import { newIngressRule, cloneIngress as copyIngress } from '../ingressDraft.mjs'
import { tunnelDraftKey } from '../tunnelDraft.mjs'
import EditorDialog from './EditorDialog.vue'
import { taskNames } from '../taskFeedback'
import ErrorNotice from './ErrorNotice.vue'
import OriginSettings from './OriginSettings.vue'
import IngressEditor from './IngressEditor.vue'
import ProxyRoutingEditor from './ProxyRoutingEditor.vue'
import TunnelAccessPane from './TunnelAccessPane.vue'
import TunnelMaintenancePane from './TunnelMaintenancePane.vue'
import RemoteTunnelPane from './RemoteTunnelPane.vue'
import TunnelLocalSettingsPane from './TunnelLocalSettingsPane.vue'
import TunnelMonitoringPane from './TunnelMonitoringPane.vue'
import { presentError } from '../errors'

const props = defineProps<{ snapshot?: RemoteSnapshot; accounts: AccountProfile[]; remoteNotice?: string; tasks: Task[]; filters: TunnelFilters; accountBusy: boolean; usable: boolean; authorized: boolean; maintenance: boolean; canRefresh: boolean; defaults?: Config['tunnelDefaults']; defaultAutoStart?: boolean; runtimeMode?: string; binaryPlatform?: string }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string]; filtersChanged: [filters: TunnelFilters] }>()
const query = computed({ get: () => props.filters.query, set: query => emit('filtersChanged', { ...props.filters, query }) })
const filter = computed({ get: () => props.filters.remote, set: remote => emit('filtersChanged', { ...props.filters, remote }) })
const localFilter = computed({ get: () => props.filters.local, set: local => emit('filtersChanged', { ...props.filters, local }) })
const accountFilter = ref('legacy')
const error = ref(''), busy = ref(false)
const errorDetail = ref('')
const selectedId = ref(''), createOpen = ref(false), activeMode = ref('config'), deleteName = ref('')
const remotePane = ref<InstanceType<typeof RemoteTunnelPane>>()
const createProxyPane = ref<InstanceType<typeof ProxyRoutingEditor>>(), editProxyPane = ref<InstanceType<typeof ProxyRoutingEditor>>()
const mode = computed({ get: () => activeMode.value, set: (value: string) => {
  if (value === activeMode.value) return
  if ((remotePane.value?.hasUnsaved() || editProxyPane.value?.hasUnsaved()) && !window.confirm('配置草稿尚未保存或应用，确定切换页面并丢弃草稿吗？')) return
  activeMode.value = value
} })
const logs = ref<string[]>([]), logError = ref(''), following = ref(false), selectedFile = ref<File>(), ingressFile = ref<File>(), confirmAdopt = ref(false)
const validationTaskId = ref(''), importTaskId = ref('')
const runToken = ref(''), confirmTokenAdopt = ref(false)
const diagnosticTaskId = ref(''), diagnosticRule = ref('')
const diagnosticTask = computed(() => props.tasks.find(task => task.taskId === diagnosticTaskId.value && task.targetId === selectedId.value))
const diagnostic = computed(() => diagnosticTask.value?.state === 'succeeded' ? diagnosticTask.value.result?.diagnostic as TunnelDiagnostic | undefined : undefined)
const diagnosticLayers: Record<string, string> = { configuration: '本地配置', process: '本机进程', remote: '远端缓存', origin: '源站', dns: 'DNS 解析', tcp: 'TCP 连接', tls: 'TLS 握手', http: 'HTTP 响应' }
const diagnosticStates: Record<string, string> = { passed: '通过', failed: '失败', warning: '注意', info: '状态', skipped: '跳过' }
type RoutingMode = 'simple' | 'ingress'
function newIngress(): IngressConfig { return { rules: [newIngressRule()], fallback: { service: 'http_status:404' } } }
function cloneIngress(value?: IngressConfig): IngressConfig { return value ? copyIngress(value) : newIngress() }
function cloneOrigin(value?: OriginRequest): OriginRequest { return { ...value } }
function routingIngress(value: IngressConfig): IngressConfig {
  const copy = cloneIngress(value)
  if (copy.fallback.service.startsWith('http_status:')) delete copy.fallback.originRequest
  return copy
}
const form = reactive({ accountId: 'legacy', configSource: 'local', name: '', originUrl: 'http://localhost:80', configMode: 'simple' as RoutingMode, ingress: newIngress(), originRequest: {} as OriginRequest, protocol: 'auto', sampleUrl: '', autoStart: false, startAfterCreate: false, domain: '', overwriteDNS: false, confirmOverwriteDNS: false })
const edit = reactive({ revision: 1, originUrl: '', configMode: 'simple' as RoutingMode, ingress: newIngress(), originRequest: {} as OriginRequest, protocol: 'auto', displayName: '', sampleUrl: '', confirmModeChange: false })
const createProxy = ref(false), editProxy = ref(false), createProxyReady = ref(false), editProxyReady = ref(false)
const createForm = ref<HTMLFormElement>(), editForm = ref<HTMLFormElement>()
const createRoute = computed({ get: () => form.configMode === 'simple' ? 'simple' : createProxy.value ? 'proxy' : 'ingress', set: (value: string) => {
  if (createProxyPane.value?.hasUnsaved() && !window.confirm('代理字段尚未应用到草稿，确定切换并丢弃这些字段吗？')) return
  createProxy.value = value === 'proxy'; form.configMode = value === 'simple' ? 'simple' : 'ingress'
} })
const editRoute = computed({ get: () => edit.configMode === 'simple' ? 'simple' : editProxy.value ? 'proxy' : 'ingress', set: (value: string) => {
  if (editProxyPane.value?.hasUnsaved() && !window.confirm('代理字段尚未应用到草稿，确定切换并丢弃这些字段吗？')) return
  editProxy.value = value === 'proxy'; edit.configMode = value === 'simple' ? 'simple' : 'ingress'
} })
const dns = reactive({ domain: '', overwrite: false, confirmOverwrite: false })
const pendingAuto = ref<Record<string, { enabled: boolean; taskId?: string }>>({})
const selected = computed(() => props.snapshot?.items.find(item => item.id === selectedId.value))
const pendingEditSave = ref<{ id: string; taskId: string; revision: number; key: string }>()
const editSaveTask = computed(() => props.tasks.find(task => task.taskId === pendingEditSave.value?.taskId && task.targetId === pendingEditSave.value?.id && task.kind === 'tunnel.configure'))
const selectedAccount = computed(() => props.accounts.find(account => account.id === (selected.value?.accountId || 'legacy')))
const activeTasks = computed(() => props.tasks.filter(t => ['queued', 'running', 'waiting_user', 'cancelling'].includes(t.state)))
const visible = computed(() => (props.snapshot?.items || []).filter(item => (accountFilter.value === 'all' || (item.accountId || 'legacy') === accountFilter.value) && `${item.displayName || ''} ${item.name} ${item.id} ${item.dnsRoutes?.join(' ') || ''}`.toLowerCase().includes(query.value.toLowerCase()) && (filter.value === 'all' || item.remoteState === filter.value) && (localFilter.value === 'all' || (localFilter.value === 'unmanaged' ? item.ownership !== 'managed' : item.ownership === 'managed' && item.localRuntimeState === localFilter.value))))
const labels: Record<string, string> = { stopped: '已停止', starting: '启动中', running: '运行中', backoff: '等待重试', stopping: '停止中', failed: '异常', unknown: '未知' }
const configLabels: Record<string, string> = { valid: '就绪', missing: '缺少配置', invalid: '配置无效', missing_credentials: '缺少有效凭据', invalid_credentials: '凭据无效' }
const selectedBusy = computed(() => !!selected.value && blocked(selected.value))
const editConflict = computed(() => !!selected.value && edit.revision !== selected.value.revision)
const validationTask = computed(() => props.tasks.find(task => task.taskId === validationTaskId.value))
const validationMatch = computed(() => {
  const match = validationTask.value?.result?.match
  return match && typeof match === 'object' ? match as { ruleId?: string; ruleIndex?: number; fallback?: boolean; service?: string } : undefined
})
const validationLabel = computed(() => validationMatch.value ? ` · 命中${validationMatch.value.fallback ? '兜底规则' : `规则 ${(validationMatch.value.ruleIndex ?? 0) + 1}`} · ${validationMatch.value.service || ''}` : '')
const importTask = computed(() => props.tasks.find(task => task.taskId === importTaskId.value))
const importedRouting = computed(() => importTask.value?.state === 'succeeded' ? importTask.value.result?.routing as { configMode: RoutingMode; originUrl?: string; ingress?: IngressConfig; originRequest?: OriginRequest } | undefined : undefined)
let logEvents: EventSource | undefined
let logRequest = 0
let requestKey = '', requestFingerprint = '', originalEdit = '', originalCreate = ''

function draft(item: TunnelView) { return { revision: item.revision, originUrl: item.originUrl || '', configMode: item.configMode || 'simple' as RoutingMode, ingress: cloneIngress(item.ingress), originRequest: cloneOrigin(item.originRequest), protocol: item.protocol || 'auto', displayName: item.displayName || '', sampleUrl: '', confirmModeChange: false } }
function reloadDraft() { if (selected.value) { Object.assign(edit, draft(selected.value)); originalEdit = tunnelDraftKey(edit) } }
watch([selected, editSaveTask], ([item, task]) => {
  if (!item) { selectedId.value = ''; stopFollowing(); return }
  const pending = pendingEditSave.value
  if (pending?.id === item.id) {
    if (task?.state === 'succeeded' && task.result?.id === item.id && task.result.revision === item.revision && item.revision > pending.revision) {
      if (tunnelDraftKey(edit) === pending.key) reloadDraft()
      else { originalEdit = tunnelDraftKey(item); edit.revision = item.revision; edit.confirmModeChange = false }
      pendingEditSave.value = undefined
    } else if (task && !['queued', 'running', 'waiting_user', 'cancelling', 'succeeded'].includes(task.state)) pendingEditSave.value = undefined
    return
  }
  if (tunnelDraftKey(edit) === originalEdit || tunnelDraftKey(edit) === tunnelDraftKey(item)) reloadDraft()
})
watch(mode, value => { stopFollowing(); if (value === 'logs') loadLogs() }, { flush: 'sync' })
watch(selectedId, () => { pendingEditSave.value = undefined; stopFollowing(); logs.value = []; logError.value = ''; validationTaskId.value = ''; importTaskId.value = ''; diagnosticTaskId.value = ''; diagnosticRule.value = '' }, { flush: 'sync' })
watch(() => props.tasks, tasks => {
  for (const [id, pending] of Object.entries(pendingAuto.value)) {
    const task = tasks.find(t => t.taskId === pending.taskId)
    if (task && !['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)) delete pendingAuto.value[id]
  }
})
watch(() => JSON.stringify([form.name, form.configMode, form.originUrl, form.ingress, form.originRequest, form.protocol, form.sampleUrl]), () => {
  if (validationTask.value?.targetId === 'tunnel:create:ingress') validationTaskId.value = ''
})
watch(() => JSON.stringify([edit.configMode, edit.ingress, edit.originRequest, edit.protocol, edit.sampleUrl]), () => { validationTaskId.value = '' })
watch(() => edit.configMode, () => { edit.confirmModeChange = false })
onUnmounted(stopFollowing)
function blocked(item: TunnelView) { return busy.value || props.maintenance || !!pendingAuto.value[item.id] || activeTasks.value.some(t => t.targetId === item.id || t.kind === 'tunnel.create.recover') }
function autoChecked(item: TunnelView) { return pendingAuto.value[item.id]?.enabled ?? item.autoStart }
function autoStartLabel(item?: TunnelView) { return (item?.runtimeMode || props.runtimeMode) === 'systemd' ? '开机自启' : '随面板启动' }
function openCreate() {
  if (busy.value || props.maintenance || props.accountBusy || !props.authorized || !props.usable) return
  const account = props.accounts.find(item => item.state === 'authorized')
  if (!account) return
  Object.assign(form, { accountId: account.id, configSource: 'local', name: '', originUrl: props.defaults?.originUrl || 'http://localhost:80', configMode: 'simple', ingress: newIngress(), originRequest: {}, protocol: props.defaults?.protocol || 'auto', sampleUrl: '', autoStart: !!props.defaultAutoStart, startAfterCreate: false, domain: '', overwriteDNS: false, confirmOverwriteDNS: false })
  createProxy.value = false; createProxyReady.value = false
  originalCreate = JSON.stringify(form)
  error.value = ''; errorDetail.value = ''; createOpen.value = true
}
defineExpose({ openCreate })
function canStart(item: TunnelView) { return props.usable && item.ownership === 'managed' && item.localConfigState === 'valid' && item.credentialsPresent && !['running', 'starting', 'backoff', 'stopping'].includes(item.localRuntimeState) }
function remoteLabel(item: TunnelView) { return item.remoteState === 'connected' ? '已连接' : item.remoteState === 'deleted' ? '已删除' : item.remoteState === 'unknown' ? '未知' : '未连接' }
function routingSummary(item: TunnelView) {
  if (item.configSource === 'cloudflare') return 'Cloudflare 云端配置'
  if ((item.configMode || 'simple') === 'simple') return item.originUrl || '-'
  const hosts = item.ingressHosts?.length ? item.ingressHosts.join(', ') : '无域名规则'
  return `${item.ingressRuleCount ?? item.ingress?.rules.length ?? 0} 条规则 · ${hosts}`
}
function accountName(id?: string) { return props.accounts.find(account => account.id === id)?.name || id || '默认账号' }
const createAccount = computed(() => props.accounts.find(account => account.id === form.accountId))
const refreshAccount = computed(() => props.accounts.find(account => account.id === accountFilter.value))
async function submit(path: string, method = 'POST', body?: unknown) {
  busy.value = true; error.value = ''; errorDetail.value = ''
  const file = body instanceof FormData ? body.get('file') : undefined
  const fingerprint = JSON.stringify([path, method, file instanceof File ? [file.name, file.size] : body])
  if (fingerprint !== requestFingerprint || !requestKey) { requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join(''); requestFingerprint = fingerprint }
  try { const task = await api<Task>(path, method, body, requestKey); requestKey = ''; emit('changed', task, ['tunnel.diagnose', 'tunnel.remote.refresh', 'tunnel.archive.preview'].includes(task.kind) ? undefined : `${taskNames[task.kind] || '操作'}已提交`); return task }
  catch (e) { error.value = presentError(e); errorDetail.value = e instanceof ApiError ? e.detail : ''; return undefined }
  finally { busy.value = false }
}
async function create() {
  if (createProxy.value && !createProxyReady.value) return
  const body = { ...form, originUrl: form.configMode === 'simple' ? form.originUrl : '', ingress: form.configMode === 'ingress' ? routingIngress(form.ingress) : undefined }
  if (await submit('tunnels', 'POST', body)) { createOpen.value = false; form.name = ''; form.domain = '' }
}
async function refreshSelectedAccount() {
  if (!refreshAccount.value?.certificatePresent) return
  await submit(`cloudflare/accounts/${refreshAccount.value.id}/refresh`)
}
async function save() {
  if (!selected.value || editProxy.value && !editProxyReady.value) return
  const pending = { id: selected.value.id, taskId: '', revision: edit.revision, key: tunnelDraftKey(edit) }
  const payload = { revision: edit.revision, configMode: edit.configMode, originUrl: edit.configMode === 'simple' ? edit.originUrl : '', ingress: edit.configMode === 'ingress' ? routingIngress(edit.ingress) : undefined, originRequest: edit.originRequest, protocol: edit.protocol, displayName: edit.displayName, confirmModeChange: edit.confirmModeChange }
  pendingEditSave.value = pending
  const submitted = pendingEditSave.value
  const task = await submit(`tunnels/${pending.id}`, 'PATCH', payload)
  if (selectedId.value === pending.id && pendingEditSave.value === submitted) pendingEditSave.value = task ? { ...pending, taskId: task.taskId } : undefined
}
async function action(item: TunnelView, command: string) { await submit(`tunnels/${item.id}/${command}`, 'POST', { revision: item.revision }) }
async function validateIngress(isCreate = false) {
  if (!(isCreate ? createForm.value : editForm.value)?.reportValidity()) return
  const target = isCreate ? form : edit
  if (!isCreate && !selected.value) return
  const body = { ...(isCreate ? {} : { revision: edit.revision }), configMode: target.configMode, ...(target.configMode === 'simple' ? { originUrl: target.originUrl } : { ingress: routingIngress(target.ingress) }), originRequest: target.originRequest, protocol: target.protocol, sampleUrl: target.sampleUrl }
  const path = isCreate ? 'tunnels/ingress/validate' : `tunnels/${selected.value?.id}/ingress/validate`
  const task = await submit(path, 'POST', body)
  if (task) validationTaskId.value = task.taskId
}
async function previewIngressImport() {
  const item = selected.value, file = ingressFile.value
  if (!item || !file) return
  if (file.size > 65536) { error.value = 'YAML 配置不能超过 64 KiB'; errorDetail.value = ''; return }
  const body = new FormData(); body.append('file', file)
  const task = await submit(`tunnels/${item.id}/ingress/import/preview?revision=${item.revision}`, 'POST', body)
  if (task) importTaskId.value = task.taskId
}
function applyIngressImport() {
  if (!importedRouting.value) return
  edit.configMode = importedRouting.value.configMode
  editProxy.value = false
  edit.originUrl = importedRouting.value.originUrl || ''
  edit.ingress = cloneIngress(importedRouting.value.ingress)
  edit.originRequest = cloneOrigin(importedRouting.value.originRequest)
  const protocol = importTask.value?.result?.protocol
  if (typeof protocol === 'string') edit.protocol = protocol
  edit.confirmModeChange = false
  ingressFile.value = undefined
  importTaskId.value = ''
}
async function diagnose() {
  if (!selected.value) return
  diagnosticTaskId.value = ''
  const task = await submit(`tunnels/${selected.value.id}/diagnose`, 'POST', { revision: selected.value.revision, ruleId: diagnosticRule.value })
  if (task) diagnosticTaskId.value = task.taskId
}
function closeDetails() {
  if (selected.value && (tunnelDraftKey(edit) !== originalEdit || remotePane.value?.hasUnsaved() || editProxyPane.value?.hasUnsaved()) && !window.confirm('配置草稿尚未保存或应用，确定关闭吗？')) return
  selectedId.value = ''
}
function closeCreate() {
  if ((JSON.stringify(form) !== originalCreate || createProxyPane.value?.hasUnsaved()) && !window.confirm('创建草稿尚未保存或应用，确定关闭吗？')) return
  createOpen.value = false
}
async function autoStart(item: TunnelView, event: Event) {
  const enabled = (event.target as HTMLInputElement).checked
  pendingAuto.value[item.id] = { enabled }
  const task = await submit(`tunnels/${item.id}/autostart`, 'PUT', { revision: item.revision, enabled })
  if (task) pendingAuto.value[item.id] = { enabled, taskId: task.taskId }
  else delete pendingAuto.value[item.id]
}
async function routeDNS() { const item = selected.value; if (item) await submit(`tunnels/${item.id}/dns`, 'POST', { revision: item.revision, domain: dns.domain, overwrite: dns.overwrite, confirmOverwrite: dns.confirmOverwrite }) }
async function remove() { const item = selected.value; if (item && await submit(`tunnels/${item.id}`, 'DELETE', { revision: item.revision, confirmName: deleteName.value })) selectedId.value = '' }
async function importCredentials() {
  const item = selected.value, file = selectedFile.value; if (!item || !file) return
  if (file.size > 65536) { errorDetail.value = ''; error.value = '凭据文件不能超过 64 KiB'; return }
  const params = new URLSearchParams({ revision: String(item.revision), confirmAdopt: String(confirmAdopt.value), originUrl: edit.originUrl, protocol: edit.protocol })
  const body = new FormData(); body.append('file', file)
  if (await submit(`tunnels/${item.id}/credentials/import?${params}`, 'POST', body)) { selectedFile.value = undefined; confirmAdopt.value = false }
}
async function importToken() {
  if (!selected.value || !runToken.value.trim()) return
  if (await submit(`tunnels/${selected.value.id}/token/import`, 'POST', { revision: selected.value.revision, token: runToken.value.trim(), protocol: edit.protocol, confirmAdopt: confirmTokenAdopt.value })) { runToken.value = ''; confirmTokenAdopt.value = false }
}
async function loadLogs() {
  const item = selected.value; if (!item) return
  if (following.value) { followLogs(); return }
  const request = ++logRequest
  logError.value = ''
  const current = () => request === logRequest && selectedId.value === item.id && mode.value === 'logs'
  try { const result = await api<{ lines: string[] }>(`tunnels/${item.id}/logs?limit=200`); if (current()) logs.value = result.lines.slice(-200) }
  catch (e) { if (current()) logError.value = e instanceof Error ? e.message : String(e) }
}
function stopFollowing() { logRequest++; logEvents?.close(); logEvents = undefined; following.value = false }
function clearLogs() { logRequest++; logs.value = []; logError.value = '' }
async function copyLogs() {
  if (!logs.value.length) return
  if (await copyText(logs.value.join('\n'))) notify('日志已复制')
  else logError.value = '复制日志失败'
}
function applyLogEvent(event: Event, replace: boolean) {
  const data = JSON.parse((event as MessageEvent).data) as { lines?: string[]; error?: string }
  const next = Array.isArray(data.lines) ? data.lines : []
  logs.value = (replace ? next : [...logs.value, ...next]).slice(-200)
  logError.value = data.error || ''
  if (data.error) stopFollowing()
}
function followLogs() {
  const item = selected.value; if (!item) return
  stopFollowing(); logError.value = ''; following.value = true
  const source = new EventSource(`/api/tunnels/${item.id}/logs/events?limit=200`)
  logEvents = source
  source.addEventListener('snapshot', event => { if (logEvents === source) applyLogEvent(event, true) })
  source.addEventListener('append', event => { if (logEvents === source) applyLogEvent(event, false) })
  source.onerror = () => { if (logEvents === source) logError.value = '日志连接中断，正在重连' }
}
async function copy(id: string) { if (await copyText(id)) notify('UUID 已复制'); else error.value = '复制失败' }
function openDetails(item: TunnelView) { error.value = ''; errorDetail.value = ''; editProxy.value = false; editProxyReady.value = false; selectedId.value = item.id; mode.value = item.configSource === 'cloudflare' ? 'remote' : 'config'; deleteName.value = ''; selectedFile.value = undefined; ingressFile.value = undefined; runToken.value = ''; confirmTokenAdopt.value = false; confirmAdopt.value = false; Object.assign(dns, { domain: '', overwrite: false, confirmOverwrite: false }); reloadDraft() }
</script>

<template>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>隧道列表</h2><div class="row"><button :disabled="busy || !canRefresh || !refreshAccount?.certificatePresent || accountBusy" @click="refreshSelectedAccount"><RefreshCw :size="18"/>刷新所选账号</button><button class="primary" :disabled="busy || maintenance || accountBusy || !authorized || !usable" @click="openCreate"><Plus :size="18"/>创建隧道</button></div></div>
    <div class="table-tools"><label class="search-input"><Search :size="18"/><input v-model="query" aria-label="搜索隧道" placeholder="搜索名称或 UUID"/></label><select v-model="accountFilter" aria-label="Cloudflare 账号筛选"><option value="all">全部账号</option><option v-for="account in accounts" :key="account.id" :value="account.id">{{ account.name }}</option></select><select v-model="filter" aria-label="远端状态筛选"><option value="all">全部远端状态</option><option value="connected">已连接</option><option value="disconnected">未连接</option></select><select v-model="localFilter" aria-label="本机状态筛选"><option value="all">全部本机状态</option><option value="running">运行中</option><option value="starting">启动中</option><option value="stopped">已停止</option><option value="stopping">停止中</option><option value="failed">异常</option><option value="backoff">等待重试</option><option value="unknown">未知</option><option value="unmanaged">未接管 / 外部管理</option></select></div>
    <p v-if="snapshot?.stale" class="notice" role="status">{{ remoteNotice || '等待刷新远端状态' }}</p><p v-if="error && !selected && !createOpen" class="error" role="alert">{{ error }}</p>
    <p v-if="!snapshot?.items.length" class="empty">{{ snapshot?.error ? '远端状态暂不可用' : '暂无隧道' }}</p><p v-else-if="!visible.length" class="empty">无匹配隧道</p>
    <div v-else class="table-scroll"><table class="tunnel-table"><thead><tr><th>名称</th><th class="desktop-cell">路由</th><th class="desktop-cell">远端连接</th><th class="desktop-cell">本机运行</th><th class="desktop-cell">自启</th><th>操作</th></tr></thead><tbody><tr v-for="item in visible" :key="item.id">
      <td><strong>{{ item.displayName || item.name }}</strong><div class="meta">{{ accountName(item.accountId) }}</div><div class="meta mono tunnel-id">{{ item.id }}</div><div v-if="item.dnsRoutes?.length" class="meta tunnel-domain">{{ item.dnsRoutes.join(', ') }}</div><div class="mobile-tunnel-state meta">{{ labels[item.localRuntimeState] || '未接管' }} · {{ remoteLabel(item) }}</div><div v-if="item.restartRequired" class="notice meta">配置待重启</div></td>
      <td class="desktop-cell"><span class="meta" :class="(item.configMode || 'simple') === 'simple' ? 'mono' : ''">{{ routingSummary(item) }}</span></td><td class="desktop-cell"><span class="badge" :class="item.remoteState === 'connected' ? 'succeeded' : 'interrupted'">{{ remoteLabel(item) }} · {{ item.connections }}</span></td>
      <td class="desktop-cell"><span v-if="item.ownership !== 'managed'" class="meta">{{ item.ownership === 'external' ? '外部管理' : '未接管' }}</span><span v-else class="badge" :class="item.localRuntimeState === 'running' ? 'succeeded' : item.localRuntimeState === 'failed' ? 'failed' : 'interrupted'">{{ labels[item.localRuntimeState] }}</span></td>
      <td class="desktop-cell"><label class="check-label"><input type="checkbox" :checked="autoChecked(item)" :disabled="blocked(item) || item.ownership !== 'managed'" :aria-label="`${item.name} 自动启动`" @change="autoStart(item, $event)"/></label></td>
      <td><div class="tunnel-actions"><button class="icon-button quiet" :disabled="blocked(item) || !canStart(item)" title="启动隧道" aria-label="启动隧道" @click="action(item, 'start')"><Play :size="18"/></button><button class="icon-button quiet" :disabled="blocked(item) || item.ownership !== 'managed' || !['running', 'starting', 'backoff'].includes(item.localRuntimeState)" title="停止隧道" aria-label="停止隧道" @click="action(item, 'stop')"><Square :size="18"/></button><button class="icon-button quiet" title="查看隧道" aria-label="查看隧道" @click="openDetails(item)"><Search :size="18"/></button></div></td>
    </tr></tbody></table></div>
  </div></section>
  <EditorDialog v-if="createOpen" title="创建隧道" wide :busy="busy" @close="closeCreate">
    <form ref="createForm" class="form-stack" @submit.prevent="create"><label>Cloudflare 账号<select v-model="form.accountId" required><option v-for="account in accounts" :key="account.id" :value="account.id" :disabled="account.state !== 'authorized'">{{ account.name }}{{ account.state === 'authorized' ? '' : '（未授权）' }}</option></select></label><label>远端名称<input v-model="form.name" required pattern="[A-Za-z0-9][A-Za-z0-9_\-]{0,62}" maxlength="63"/></label><label>路由模式<select :value="createRoute" aria-label="路由模式" @change="createRoute = ($event.target as HTMLSelectElement).value; ($event.target as HTMLSelectElement).value = createRoute"><option value="simple">单源站</option><option value="ingress">多规则</option><option value="proxy">代理</option></select></label>
      <label>配置来源<select v-model="form.configSource" aria-label="配置来源"><option value="local">本机管理</option><option value="cloudflare">Cloudflare 云端管理</option></select></label>
      <OriginSettings v-model="form.originRequest" :remote="form.configSource === 'cloudflare'"/>
      <label v-if="form.configMode === 'simple'">源站地址<input v-model="form.originUrl" type="url" required/></label>
      <ProxyRoutingEditor v-else-if="createProxy" ref="createProxyPane" v-model="form.ingress" fresh :disabled="busy" :remote="form.configSource === 'cloudflare'" @ready="createProxyReady = $event"/>
      <IngressEditor v-else v-model="form.ingress" :disabled="busy" :remote="form.configSource === 'cloudflare'" :windows="form.configSource === 'local' && binaryPlatform?.startsWith('windows/')" :matched-rule="validationMatch?.ruleId" :matched-fallback="validationMatch?.fallback"/>
      <label v-if="form.configMode === 'ingress' && !createProxy">样例 URL<input v-model="form.sampleUrl" type="url" placeholder="https://app.example.com/api/health"/></label>
      <label>连接协议<select v-model="form.protocol"><option value="auto">自动</option><option value="quic">QUIC</option><option value="http2">HTTP/2</option></select></label><label>DNS 域名<input v-model="form.domain" spellcheck="false" placeholder="可选"/></label><label class="check-label"><input v-model="form.startAfterCreate" type="checkbox"/>创建后启动</label><label class="check-label"><input v-model="form.autoStart" type="checkbox"/>{{ autoStartLabel() }}</label><p v-if="createAccount?.state !== 'authorized'" class="notice">请先在 Cloudflare 授权页完成此账号授权。</p><p v-if="error" class="error" role="alert">{{ error }}</p><div class="form-actions"><button v-if="form.configMode === 'ingress'" type="button" :disabled="busy || !form.name || (createProxy && !createProxyReady)" @click="validateIngress(true)"><Pencil :size="18"/>验证规则</button><button class="primary" :disabled="busy || maintenance || accountBusy || createAccount?.state !== 'authorized' || (createProxy && !createProxyReady)"><Plus :size="18"/>创建</button></div>
    </form>
    <p v-if="validationTask?.kind === 'tunnel.ingress.validate' && validationTask.targetId === 'tunnel:create:ingress'" class="notice">{{ validationTask.state === 'succeeded' ? `规则校验通过${validationLabel}` : validationTask.state === 'running' || validationTask.state === 'queued' ? '正在校验规则' : validationTask.error || '' }}</p>
  </EditorDialog>
  <EditorDialog v-if="selected" :title="selected.displayName || selected.name" wide :busy="busy" @close="closeDetails">
    <dl class="details"><div><dt>UUID</dt><dd class="mono">{{ selected.id }}<button class="icon-button quiet" title="复制 UUID" aria-label="复制 UUID" @click="copy(selected.id)"><Copy :size="16"/></button></dd></div><div><dt>远端名称</dt><dd>{{ selected.name }}</dd></div><div><dt>Cloudflare 账号</dt><dd>{{ selectedAccount?.name || '账号资料不可用' }}</dd></div><div><dt>本机 / 远端</dt><dd>{{ selected.ownership === 'managed' ? labels[selected.localRuntimeState] : '未接管' }} / {{ remoteLabel(selected) }}</dd></div><div><dt>路由</dt><dd>{{ routingSummary(selected) }}</dd></div><div><dt>配置</dt><dd>{{ configLabels[selected.localConfigState] || selected.localConfigState }}</dd></div><div v-if="selected.lastError && (mode === 'logs' || ['failed', 'backoff', 'unknown'].includes(selected.localRuntimeState) || selected.localConfigState !== 'valid')"><dt>最近错误</dt><dd class="error">{{ selected.lastError }}</dd></div></dl>
    <div class="tunnel-modes" role="tablist" aria-label="隧道详情">
      <button v-if="selected.configSource !== 'cloudflare'" :class="{ selected: mode === 'config' }" title="配置" @click="mode = 'config'"><Pencil :size="18"/>配置</button><button v-else :class="{ selected: mode === 'remote' }" title="云端配置" @click="mode = 'remote'"><Globe :size="18"/>云端配置</button>
      <button v-if="selected.configSource === 'cloudflare' && selected.ownership === 'managed'" :class="{ selected: mode === 'local' }" @click="mode = 'local'"><Pencil :size="18"/>本机设置</button>
      <button v-if="selected.ownership === 'managed'" :class="{ selected: mode === 'history' }" title="配置历史" @click="mode = 'history'"><History :size="18"/>历史与导出</button><button :class="{ selected: mode === 'dns' }" title="DNS" @click="mode = 'dns'"><Globe :size="18"/>DNS</button>
      <button :class="{ selected: mode === 'monitoring' }" @click="mode = 'monitoring'"><Activity :size="18"/>连接器与趋势</button>
      <button v-if="selected.configSource !== 'cloudflare' && selected.ingress" :class="{ selected: mode === 'access' }" @click="mode = 'access'"><Cable :size="18"/>访问</button>
      <button v-if="selected.ownership === 'managed' && selected.configSource !== 'cloudflare'" :class="{ selected: mode === 'diagnostics' }" title="诊断" @click="mode = 'diagnostics'"><Activity :size="18"/>诊断</button><button :class="{ selected: mode === 'logs' }" title="日志" @click="mode = 'logs'"><FileText :size="18"/>日志</button><button :class="{ selected: mode === 'credentials' }" title="凭据" @click="mode = 'credentials'"><FileUp :size="18"/>凭据</button>
    </div>
    <TunnelMaintenancePane v-if="mode === 'history'" :item="selected" :tasks="tasks" :disabled="selectedBusy" :submit="submit"/>
    <RemoteTunnelPane v-if="mode === 'remote'" ref="remotePane" :item="selected" :tasks="tasks" :disabled="selectedBusy" :submit="submit"/>
    <TunnelLocalSettingsPane v-if="mode === 'local'" :key="selected.id" :item="selected" :disabled="selectedBusy" :usable="usable" :submit="submit"/>
    <TunnelMonitoringPane v-if="mode === 'monitoring'" :key="selected.id" :item="selected"/>
    <TunnelAccessPane v-if="mode === 'access' && selected.ingress" :ingress="selected.ingress" :domains="selected.dnsRoutes"/>
    <div v-if="mode === 'diagnostics'" class="form-stack">
      <div class="section-title"><h3>连通诊断</h3><button type="button" :disabled="selectedBusy" @click="diagnose"><Activity :size="18"/>开始诊断</button></div>
      <label v-if="selected.configMode === 'ingress'">检测规则<select v-model="diagnosticRule"><option value="">兜底规则</option><option v-for="(rule, index) in selected.ingress?.rules" :key="rule.id" :value="rule.id">规则 {{ index + 1 }} · {{ rule.hostname || rule.path }}</option></select></label>
      <p v-if="diagnosticTask && ['queued', 'running', 'cancelling'].includes(diagnosticTask.state)" class="notice" role="status">正在诊断</p>
      <p v-else-if="diagnosticTask?.state === 'failed'" class="notice" role="status">诊断未完成，详情见日志</p>
      <div v-if="diagnostic" class="form-stack" role="status">
        <p class="meta">{{ new Date(diagnostic.checkedAt).toLocaleString() }} · 配置版本 {{ diagnostic.revision }}{{ diagnostic.revision !== selected.revision ? '（配置已变化，请重新诊断）' : '' }}</p>
        <p v-if="diagnostic.origin" class="mono meta">{{ diagnostic.origin }}</p>
        <dl class="details diagnostic-details"><div v-for="step in diagnostic.steps" :key="step.layer"><dt>{{ diagnosticLayers[step.layer] || step.layer }}</dt><dd><span class="badge" :class="step.state === 'failed' ? 'failed' : step.state === 'passed' ? 'succeeded' : 'interrupted'">{{ diagnosticStates[step.state] || step.state }}</span> {{ step.message }}<span v-if="step.durationMs" class="meta"> · {{ step.durationMs }} ms</span></dd></div></dl>
      </div>
    </div>
    <template v-if="selected.configSource !== 'cloudflare'">
    <label v-if="mode === 'config' && selected.ownership === 'managed' && edit.configMode !== (selected.configMode || 'simple')" class="check-label"><input v-model="edit.confirmModeChange" type="checkbox"/>确认切换路由模式并按当前配置保存</label>
    <form v-if="mode === 'config' && selected.ownership === 'managed'" ref="editForm" class="form-stack" @submit.prevent="save">
      <label>显示名称<input v-model="edit.displayName" maxlength="128"/></label>
      <label>路由模式<select :value="editRoute" aria-label="路由模式" @change="editRoute = ($event.target as HTMLSelectElement).value; ($event.target as HTMLSelectElement).value = editRoute"><option value="simple">单源站</option><option value="ingress">多规则</option><option value="proxy">代理</option></select></label>
      <OriginSettings v-model="edit.originRequest"/>
      <label v-if="edit.configMode === 'simple'">源站地址<input v-model="edit.originUrl" type="url" required/></label>
      <template v-else>
        <ProxyRoutingEditor v-if="editProxy" ref="editProxyPane" v-model="edit.ingress" :fresh="selected.configMode !== 'ingress'" :disabled="selectedBusy || editConflict" @ready="editProxyReady = $event"/>
        <IngressEditor v-else v-model="edit.ingress" :disabled="selectedBusy || editConflict" :windows="binaryPlatform?.startsWith('windows/')" :matched-rule="validationMatch?.ruleId" :matched-fallback="validationMatch?.fallback"/>
        <label v-if="!editProxy">样例 URL<input v-model="edit.sampleUrl" type="url" placeholder="https://app.example.com/api/health"/></label>
        <div class="form-actions"><button type="button" :disabled="selectedBusy || editConflict || (editProxy && !editProxyReady)" @click="validateIngress()"><Pencil :size="18"/>验证规则</button></div>
        <p v-if="validationTask?.targetId === selected.id && validationTask.kind === 'tunnel.ingress.validate'" :class="validationTask.state === 'failed' ? 'error' : 'notice'">{{ validationTask.state === 'succeeded' ? `规则校验通过${validationLabel}` : validationTask.state === 'running' || validationTask.state === 'queued' ? '正在校验规则' : validationTask.error || '' }}</p>
        <div class="ingress-import">
          <div class="section-title"><h3>导入 YAML</h3><button type="button" :disabled="selectedBusy || editConflict || !ingressFile" @click="previewIngressImport"><FileUp :size="18"/>预览</button></div>
          <input type="file" accept=".yml,.yaml,text/yaml,application/yaml" aria-label="选择 YAML 配置" :disabled="selectedBusy" @change="ingressFile = ($event.target as HTMLInputElement).files?.[0]; importTaskId = ''"/>
          <p v-if="importTask?.targetId === selected.id" :class="importTask.state === 'failed' ? 'error' : 'notice'">{{ importTask.state === 'succeeded' ? `导入预览通过${importTask.result?.credentialsReplaced ? '，凭据路径会替换为面板路径' : ''}` : importTask.state === 'running' || importTask.state === 'queued' ? '正在解析并校验' : importTask.error || '' }}</p>
          <div v-if="importedRouting && importTask?.targetId === selected.id" class="form-actions"><button type="button" @click="applyIngressImport"><FileUp :size="18"/>采用导入配置</button></div>
        </div>
      </template>
      <label>连接协议<select v-model="edit.protocol"><option value="auto">自动</option><option value="quic">QUIC</option><option value="http2">HTTP/2</option></select></label>
      <label class="check-label"><input type="checkbox" :checked="autoChecked(selected)" :disabled="selectedBusy" @change="autoStart(selected, $event)"/>{{ autoStartLabel(selected) }}</label>
      <p v-if="editConflict" class="notice">配置版本已变化<button type="button" class="quiet" @click="reloadDraft">重新载入</button></p>
      <p v-if="selected.restartRequired" class="notice">配置已保存，等待重启生效</p>
      <div class="form-actions"><button :disabled="selectedBusy || editConflict || (editProxy && !editProxyReady) || (edit.configMode !== (selected.configMode || 'simple') && !edit.confirmModeChange)"><Save :size="18"/>保存</button><button type="button" :disabled="selectedBusy || !usable || selected.localConfigState !== 'valid'" @click="action(selected, 'restart')"><RotateCw :size="18"/>重启</button></div>
    </form>
    <p v-else-if="mode === 'config'" class="notice">缺少本机托管配置和凭据</p>
    </template>
    <div v-if="mode === 'dns'" class="form-stack">
      <div class="section-title"><h3>已有域名</h3><button v-if="(selected.accountId || 'legacy') === 'legacy'" type="button" class="icon-button quiet" title="同步旧域名" :disabled="busy || accountBusy || selectedAccount?.state !== 'authorized'" @click="submit('tunnels/dns/refresh')"><RefreshCw :size="18"/></button></div>
      <p v-if="selected.dnsRoutes?.length" class="mono meta">{{ selected.dnsRoutes.join(', ') }}</p><p v-else class="empty">暂无已知域名</p>
      <form class="form-stack" @submit.prevent="routeDNS"><label>快速设置域名（隧道授权）<input v-model="dns.domain" required spellcheck="false"/></label><label class="check-label"><input v-model="dns.overwrite" type="checkbox"/>覆盖已有 DNS 记录</label><label v-if="dns.overwrite" class="check-label"><input v-model="dns.confirmOverwrite" type="checkbox" required/>确认覆盖此域名的已有记录</label><button :disabled="selectedBusy || accountBusy || selectedAccount?.state !== 'authorized' || !usable || (dns.overwrite && !dns.confirmOverwrite)"><Globe :size="18"/>设置路由</button></form>
    </div>
    <div v-if="mode === 'logs'" class="tunnel-log"><div class="section-title"><h2>最近日志</h2><div class="row"><button class="icon-button quiet" title="刷新日志" aria-label="刷新日志" @click="loadLogs"><RefreshCw :size="18"/></button><button class="icon-button quiet" :title="following ? '暂停跟随' : '跟随日志'" :aria-label="following ? '暂停跟随' : '跟随日志'" @click="following ? stopFollowing() : followLogs()"><Square v-if="following" :size="18"/><Play v-else :size="18"/></button><button class="icon-button quiet" title="复制日志" aria-label="复制日志" :disabled="!logs.length" @click="copyLogs"><Copy :size="18"/></button><button class="icon-button quiet" title="清空显示" aria-label="清空显示" :disabled="!logs.length" @click="clearLogs"><Eraser :size="18"/></button></div></div><p v-if="logError" class="error" role="alert">{{ logError }}</p><pre>{{ logs.length ? logs.join('\n') : '暂无日志' }}</pre></div>
    <form v-if="mode === 'credentials'" class="form-stack" @submit.prevent="importCredentials"><label>凭据 JSON<input type="file" accept=".json" :disabled="selectedBusy" @change="selectedFile = ($event.target as HTMLInputElement).files?.[0]"/></label><label v-if="(selected.configMode || 'simple') === 'simple'">源站地址<input v-model="edit.originUrl" type="url" required/></label><label>连接协议<select v-model="edit.protocol"><option value="auto">自动</option><option value="quic">QUIC</option><option value="http2">HTTP/2</option></select></label><label v-if="selected.ownership !== 'managed'" class="check-label"><input v-model="confirmAdopt" type="checkbox" required/>确认接管此隧道的本机配置</label><button :disabled="selectedBusy || accountBusy || !selectedFile || ['running', 'starting', 'backoff', 'stopping'].includes(selected.localRuntimeState) || (selected.ownership !== 'managed' && !confirmAdopt)"><FileUp :size="18"/>验证并导入</button></form>
    <form v-if="mode === 'credentials'" class="ingress-import form-stack" @submit.prevent="importToken"><h3>远程管理运行 Token</h3><label>隧道运行 Token<input v-model="runToken" type="password" autocomplete="off" required/></label><label class="check-label"><input v-model="confirmTokenAdopt" type="checkbox" required/>确认接管本机连接器，使用 Cloudflare 云端配置</label><button :disabled="selectedBusy || accountBusy || !runToken.trim() || !confirmTokenAdopt || ['running', 'starting', 'backoff', 'stopping'].includes(selected.localRuntimeState)"><KeyRound :size="18"/>导入运行 Token</button></form>
    <ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/>
    <div class="form-actions"><button class="danger" :disabled="selectedBusy || accountBusy || selectedAccount?.state !== 'authorized' || !usable" @click="mode = mode === 'delete' ? 'config' : 'delete'"><Trash2 :size="18"/>删除隧道</button></div>
    <form v-if="mode === 'delete'" class="delete-confirm form-stack" @submit.prevent="remove"><p>删除远端隧道和本机托管文件。DNS 记录保留。</p><label>输入远端名称 {{ selected.name }}<input v-model="deleteName" autocomplete="off"/></label><button class="danger" :disabled="selectedBusy || accountBusy || deleteName !== selected.name"><Trash2 :size="18"/>确认删除</button></form>
  </EditorDialog>
</template>
