<script setup lang="ts">
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import { ArrowDown, ArrowUp, Copy, Eraser, FileText, FileUp, Globe, Pencil, Play, Plus, RefreshCw, RotateCw, Save, Search, Square, Trash2, X } from '@lucide/vue'
import { ApiError, api } from '../api'
import { copyText } from '../clipboard'
import { notify } from '../feedback'
import type { AccountProfile, Config, DNSScanResult, DNSZonePage, IngressConfig, IngressRule, RemoteSnapshot, Task, TunnelDNSCandidate, TunnelFilters, TunnelView } from '../types'
import EditorDialog from './EditorDialog.vue'
import { taskNames } from '../taskFeedback'
import ErrorNotice from './ErrorNotice.vue'
import { presentError } from '../errors'

const props = defineProps<{ snapshot?: RemoteSnapshot; accounts: AccountProfile[]; remoteNotice?: string; tasks: Task[]; filters: TunnelFilters; accountBusy: boolean; usable: boolean; authorized: boolean; maintenance: boolean; canRefresh: boolean; defaults?: Config['tunnelDefaults']; defaultAutoStart?: boolean; runtimeMode?: string }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string]; filtersChanged: [filters: TunnelFilters] }>()
const query = computed({ get: () => props.filters.query, set: query => emit('filtersChanged', { ...props.filters, query }) })
const filter = computed({ get: () => props.filters.remote, set: remote => emit('filtersChanged', { ...props.filters, remote }) })
const localFilter = computed({ get: () => props.filters.local, set: local => emit('filtersChanged', { ...props.filters, local }) })
const accountFilter = ref('legacy')
const error = ref(''), busy = ref(false)
const errorDetail = ref('')
const selectedId = ref(''), createOpen = ref(false), mode = ref('config'), deleteName = ref('')
const logs = ref<string[]>([]), logError = ref(''), following = ref(false), selectedFile = ref<File>(), ingressFile = ref<File>(), confirmAdopt = ref(false)
const validationTaskId = ref(''), importTaskId = ref('')
type RoutingMode = 'simple' | 'ingress'
function newRule(): IngressRule { return { id: `rule-${Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')}`, hostname: '', path: '', service: 'http://localhost:80' } }
function newIngress(): IngressConfig { return { rules: [newRule()], fallback: { service: 'http_status:404' } } }
function cloneIngress(value?: IngressConfig): IngressConfig { return value ? { rules: value.rules.map(rule => ({ ...rule })), fallback: { ...value.fallback } } : newIngress() }
const form = reactive({ accountId: 'legacy', name: '', originUrl: 'http://localhost:80', configMode: 'simple' as RoutingMode, ingress: newIngress(), protocol: 'auto', sampleUrl: '', autoStart: false, startAfterCreate: false, domain: '', overwriteDNS: false, confirmOverwriteDNS: false })
const edit = reactive({ revision: 1, originUrl: '', configMode: 'simple' as RoutingMode, ingress: newIngress(), protocol: 'auto', displayName: '', sampleUrl: '', confirmModeChange: false })
const dns = reactive({ domain: '', overwrite: false, confirmOverwrite: false, proxied: true })
const routeDomain = ref('')
const dnsZones = ref<DNSZonePage>(), selectedZoneIDs = ref<string[]>([])
const routeZoneID = ref('')
const dnsZoneTaskId = ref(''), dnsDiscoveryTaskId = ref('')
const scanScope = ref<'current' | 'selected' | 'all'>('selected'), currentScanZone = ref(''), savedScan = ref<DNSScanResult>()
let dnsZoneRequest = 0
const pendingAuto = ref<Record<string, { enabled: boolean; taskId?: string }>>({})
const selected = computed(() => props.snapshot?.items.find(item => item.id === selectedId.value))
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
  return match && typeof match === 'object' ? match as { ruleId?: string } : undefined
})
const importTask = computed(() => props.tasks.find(task => task.taskId === importTaskId.value))
const dnsZoneTask = computed(() => props.tasks.find(task => task.taskId === dnsZoneTaskId.value))
const dnsDiscoveryTask = computed(() => props.tasks.find(task => task.taskId === dnsDiscoveryTaskId.value))
const dnsScan = computed(() => (dnsDiscoveryTask.value?.result?.scope ? dnsDiscoveryTask.value.result as DNSScanResult : savedScan.value))
const scanRunning = computed(() => !!dnsDiscoveryTask.value && ['queued', 'running', 'cancelling'].includes(dnsDiscoveryTask.value.state))
const dnsCandidates = computed<TunnelDNSCandidate[]>(() => {
  const items = dnsScan.value?.items
  return Array.isArray(items) ? items as TunnelDNSCandidate[] : []
})
const importedRouting = computed(() => importTask.value?.state === 'succeeded' ? importTask.value.result?.routing as { configMode: RoutingMode; originUrl?: string; ingress?: IngressConfig } | undefined : undefined)
let logEvents: EventSource | undefined
let logRequest = 0
let requestKey = '', requestFingerprint = '', originalEdit = ''

function draft(item: TunnelView) { return { revision: item.revision, originUrl: item.originUrl || '', configMode: item.configMode || 'simple' as RoutingMode, ingress: cloneIngress(item.ingress), protocol: item.protocol || 'auto', displayName: item.displayName || '', sampleUrl: '', confirmModeChange: false } }
function reloadDraft() { if (selected.value) { Object.assign(edit, draft(selected.value)); originalEdit = JSON.stringify(edit) } }
watch(selected, item => {
  if (!item) { selectedId.value = ''; stopFollowing(); return }
  const next = draft(item)
  const sameValues = JSON.stringify([edit.originUrl, edit.configMode, edit.ingress, edit.protocol, edit.displayName]) === JSON.stringify([next.originUrl, next.configMode, next.ingress, next.protocol, next.displayName])
  if (JSON.stringify(edit) === originalEdit || sameValues) reloadDraft()
})
watch(mode, value => { stopFollowing(); if (value === 'logs') loadLogs() }, { flush: 'sync' })
watch(selectedId, () => { stopFollowing(); logs.value = []; logError.value = ''; validationTaskId.value = ''; importTaskId.value = '' }, { flush: 'sync' })
watch(() => props.tasks, tasks => {
  for (const [id, pending] of Object.entries(pendingAuto.value)) {
    const task = tasks.find(t => t.taskId === pending.taskId)
    if (task && !['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)) delete pendingAuto.value[id]
  }
  if (dnsZoneTask.value?.state === 'succeeded') {
    const page = dnsZones.value?.page || 1
    dnsZoneTaskId.value = ''
    void loadDNSZones(page)
  }
})
watch([mode, selectedId], ([nextMode]) => {
  if (nextMode === 'dns') { void loadDNSZones(1); void loadDNSScan() }
}, { flush: 'post' })
watch(() => JSON.stringify([form.name, form.configMode, form.originUrl, form.ingress, form.protocol, form.sampleUrl]), () => {
  if (validationTask.value?.targetId === 'tunnel:create:ingress') validationTaskId.value = ''
})
watch(() => JSON.stringify([edit.configMode, edit.ingress, edit.protocol, edit.sampleUrl]), () => { validationTaskId.value = '' })
watch(() => edit.configMode, () => { edit.confirmModeChange = false })
onUnmounted(stopFollowing)
function blocked(item: TunnelView) { return busy.value || props.maintenance || !!pendingAuto.value[item.id] || activeTasks.value.some(t => t.targetId === item.id || t.kind === 'tunnel.create.recover') }
function autoChecked(item: TunnelView) { return pendingAuto.value[item.id]?.enabled ?? item.autoStart }
function autoStartLabel(item?: TunnelView) { return (item?.runtimeMode || props.runtimeMode) === 'systemd' ? '开机自启' : '随面板启动' }
function openCreate() {
  if (busy.value || props.maintenance || props.accountBusy || !props.authorized || !props.usable) return
  const account = props.accounts.find(item => item.state === 'authorized')
  if (!account) return
  Object.assign(form, { accountId: account.id, name: '', originUrl: props.defaults?.originUrl || 'http://localhost:80', configMode: 'simple', ingress: newIngress(), protocol: props.defaults?.protocol || 'auto', sampleUrl: '', autoStart: !!props.defaultAutoStart, startAfterCreate: false, domain: '', overwriteDNS: false, confirmOverwriteDNS: false })
  error.value = ''; errorDetail.value = ''; createOpen.value = true
}
defineExpose({ openCreate })
function canStart(item: TunnelView) { return props.usable && item.ownership === 'managed' && item.localConfigState === 'valid' && item.credentialsPresent && !['running', 'starting', 'backoff', 'stopping'].includes(item.localRuntimeState) }
function remoteLabel(item: TunnelView) { return item.remoteState === 'connected' ? '已连接' : item.remoteState === 'deleted' ? '已删除' : item.remoteState === 'unknown' ? '未知' : '未连接' }
function routingSummary(item: TunnelView) {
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
  try { const task = await api<Task>(path, method, body, requestKey); requestKey = ''; emit('changed', task, `${taskNames[task.kind] || '操作'}已提交`); return task }
  catch (e) { error.value = presentError(e); errorDetail.value = e instanceof ApiError ? e.detail : ''; return undefined }
  finally { busy.value = false }
}
async function create() {
  const body = { ...form, originUrl: form.configMode === 'simple' ? form.originUrl : '', ingress: form.configMode === 'ingress' ? form.ingress : undefined }
  if (await submit('tunnels', 'POST', body)) { createOpen.value = false; form.name = ''; form.domain = '' }
}
async function refreshSelectedAccount() {
  if (!refreshAccount.value?.certificatePresent) return
  await submit(`cloudflare/accounts/${refreshAccount.value.id}/refresh`)
}
async function save() {
  if (!selected.value) return
  const payload = { revision: edit.revision, configMode: edit.configMode, originUrl: edit.configMode === 'simple' ? edit.originUrl : '', ingress: edit.configMode === 'ingress' ? edit.ingress : undefined, protocol: edit.protocol, displayName: edit.displayName, confirmModeChange: edit.confirmModeChange }
  await submit(`tunnels/${selected.value.id}`, 'PATCH', payload)
}
async function action(item: TunnelView, command: string) { await submit(`tunnels/${item.id}/${command}`, 'POST', { revision: item.revision }) }
function addRule(target: { ingress: IngressConfig }) { target.ingress.rules.push(newRule()) }
function removeRule(target: { ingress: IngressConfig }, index: number) { target.ingress.rules.splice(index, 1) }
function moveRule(target: { ingress: IngressConfig }, index: number, delta: number) {
  const next = index + delta
  if (next < 0 || next >= target.ingress.rules.length) return
  const [rule] = target.ingress.rules.splice(index, 1)
  target.ingress.rules.splice(next, 0, rule)
}
async function validateIngress(isCreate = false) {
  const target = isCreate ? form : edit
  if (!isCreate && !selected.value) return
  const body = { ...(isCreate ? {} : { revision: edit.revision }), configMode: target.configMode, ...(target.configMode === 'simple' ? { originUrl: target.originUrl } : { ingress: target.ingress }), protocol: target.protocol, sampleUrl: target.sampleUrl }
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
  edit.originUrl = importedRouting.value.originUrl || ''
  edit.ingress = cloneIngress(importedRouting.value.ingress)
  const protocol = importTask.value?.result?.protocol
  if (typeof protocol === 'string') edit.protocol = protocol
  edit.confirmModeChange = false
  ingressFile.value = undefined
  importTaskId.value = ''
}
function closeDetails() {
  if (selected.value && JSON.stringify(edit) !== originalEdit && !window.confirm('配置草稿尚未保存，确定关闭吗？')) return
  selectedId.value = ''
}
async function autoStart(item: TunnelView, event: Event) {
  const enabled = (event.target as HTMLInputElement).checked
  pendingAuto.value[item.id] = { enabled }
  const task = await submit(`tunnels/${item.id}/autostart`, 'PUT', { revision: item.revision, enabled })
  if (task) pendingAuto.value[item.id] = { enabled, taskId: task.taskId }
  else delete pendingAuto.value[item.id]
}
async function routeDNS() { const item = selected.value; if (item) await submit(`tunnels/${item.id}/dns`, 'POST', { revision: item.revision, domain: dns.domain, overwrite: dns.overwrite, confirmOverwrite: dns.confirmOverwrite }) }
async function loadDNSZones(page = 1) {
  const item = selected.value
  if (!item || mode.value !== 'dns') return
  const request = ++dnsZoneRequest
  const accountId = item.accountId || 'legacy'
  try {
    const result = await api<DNSZonePage>(`cloudflare/accounts/${accountId}/zones?page=${page}`)
    if (request !== dnsZoneRequest || selectedId.value !== item.id || mode.value !== 'dns') return
    dnsZones.value = result
  } catch (e) {
    if (request === dnsZoneRequest) { dnsZones.value = undefined; error.value = presentError(e); errorDetail.value = e instanceof ApiError ? e.detail : '' }
  }
}
async function refreshDNSZones() {
  const item = selected.value
  if (!item) return
  const task = await submit(`cloudflare/accounts/${item.accountId || 'legacy'}/zones/refresh`, 'POST', { page: dnsZones.value?.page || 1, search: '' })
  if (task) dnsZoneTaskId.value = task.taskId
}
function limitSelectedZones(event: Event) {
  const select = event.target as HTMLSelectElement
  const values = Array.from(select.selectedOptions, option => option.value)
  const currentPageIDs = new Set((dnsZones.value?.items || []).map(zone => zone.id))
  const fromOtherPages = selectedZoneIDs.value.filter(zoneID => !currentPageIDs.has(zoneID))
  selectedZoneIDs.value = [...fromOtherPages, ...values]
}
async function loadDNSScan() {
  const item = selected.value
  if (!item) return
  const active = props.tasks.find(task => task.kind === 'tunnel.dns.discover' && task.targetId === item.id && ['queued', 'running', 'cancelling'].includes(task.state))
  if (active) dnsDiscoveryTaskId.value = active.taskId
  try {
    const result = await api<DNSScanResult>(`tunnels/${item.id}/dns/scan`)
    if (selectedId.value === item.id && mode.value === 'dns') savedScan.value = result
  } catch (e) {
    if (selectedId.value === item.id && e instanceof ApiError && e.code === 'dns_scan_cursor') savedScan.value = undefined
  }
}
async function discoverDNS(resume = false) {
  const item = selected.value
  if (!item) return
  const request = resume ? { cursor: dnsScan.value?.cursor } : { scope: scanScope.value, ...(scanScope.value === 'all' ? {} : { zoneIds: scanScope.value === 'current' ? [currentScanZone.value] : selectedZoneIDs.value }) }
  if (resume && !request.cursor) return
  const task = await submit(`tunnels/${item.id}/dns/scan`, 'POST', { revision: item.revision, ...request })
  if (task) { savedScan.value = undefined; dnsDiscoveryTaskId.value = task.taskId }
}
const scanReasons: Record<string, string> = { request_limit: '本轮请求额度已用完', result_limit: '本轮候选已达到展示上限', interrupted: '扫描已中断', pagination_changed: '远端分页已变化，请重新扫描', identity_changed: '账号凭据已变化，请重新扫描', identity_or_permission_changed: '区域身份或权限已变化，请核对后重新扫描', rate_limited: 'Cloudflare 暂时限流', zone_listing_limit: '可访问区域超过读取上限，请改用所选区域', upstream_failed: '远端读取失败，可继续重试', local_state_failed: '扫描进度保存失败，请重新扫描' }
async function bindDNS(candidate: TunnelDNSCandidate) {
  const item = selected.value
  if (!item) return
  await submit(`tunnels/${item.id}/dns/bind`, 'POST', { revision: item.revision, zoneId: candidate.zoneId, recordId: candidate.recordId })
}
async function createDNSBinding() {
  const item = selected.value, zoneId = routeZoneID.value
  if (!item || !zoneId) return
  await submit(`tunnels/${item.id}/dns/create`, 'POST', { revision: item.revision, zoneId, domain: routeDomain.value, proxied: dns.proxied })
}
function isDNSBound(candidate: TunnelDNSCandidate) {
  return selected.value?.dnsBindings?.some(binding => binding.zoneId === candidate.zoneId && binding.recordId === candidate.recordId) || false
}
async function remove() { const item = selected.value; if (item && await submit(`tunnels/${item.id}`, 'DELETE', { revision: item.revision, confirmName: deleteName.value })) selectedId.value = '' }
async function importCredentials() {
  const item = selected.value, file = selectedFile.value; if (!item || !file) return
  if (file.size > 65536) { errorDetail.value = ''; error.value = '凭据文件不能超过 64 KiB'; return }
  const params = new URLSearchParams({ revision: String(item.revision), confirmAdopt: String(confirmAdopt.value), originUrl: edit.originUrl, protocol: edit.protocol })
  const body = new FormData(); body.append('file', file)
  if (await submit(`tunnels/${item.id}/credentials/import?${params}`, 'POST', body)) { selectedFile.value = undefined; confirmAdopt.value = false }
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
function openDetails(item: TunnelView) { error.value = ''; errorDetail.value = ''; selectedId.value = item.id; mode.value = 'config'; deleteName.value = ''; selectedFile.value = undefined; ingressFile.value = undefined; confirmAdopt.value = false; dnsZones.value = undefined; selectedZoneIDs.value = []; routeZoneID.value = ''; routeDomain.value = ''; dnsZoneTaskId.value = ''; dnsDiscoveryTaskId.value = ''; savedScan.value = undefined; scanScope.value = 'selected'; currentScanZone.value = ''; Object.assign(dns, { domain: '', overwrite: false, confirmOverwrite: false, proxied: true }); reloadDraft() }
</script>

<template>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>隧道列表</h2><div class="row"><button :disabled="busy || !canRefresh || !refreshAccount?.certificatePresent || accountBusy" @click="refreshSelectedAccount"><RefreshCw :size="18"/>刷新所选账号</button><button class="primary" :disabled="busy || maintenance || accountBusy || !authorized || !usable" @click="openCreate"><Plus :size="18"/>创建隧道</button></div></div>
    <div class="table-tools"><label class="search-input"><Search :size="18"/><input v-model="query" aria-label="搜索隧道" placeholder="搜索名称或 UUID"/></label><select v-model="accountFilter" aria-label="Cloudflare 账号筛选"><option value="all">全部账号</option><option v-for="account in accounts" :key="account.id" :value="account.id">{{ account.name }}</option></select><select v-model="filter" aria-label="远端状态筛选"><option value="all">全部远端状态</option><option value="connected">已连接</option><option value="disconnected">未连接</option></select><select v-model="localFilter" aria-label="本机状态筛选"><option value="all">全部本机状态</option><option value="running">运行中</option><option value="starting">启动中</option><option value="stopped">已停止</option><option value="stopping">停止中</option><option value="failed">异常</option><option value="backoff">等待重试</option><option value="unknown">未知</option><option value="unmanaged">未接管 / 外部管理</option></select></div>
    <p v-if="snapshot?.stale" class="notice" role="status">{{ remoteNotice || '等待刷新远端状态' }}</p><ErrorNotice :error="snapshot?.error"/><ErrorNotice :error="snapshot?.dnsError"/><p v-if="error && !selected && !createOpen" class="error" role="alert">{{ error }}</p>
    <p v-if="!snapshot?.items.length" class="empty">{{ snapshot?.error ? '远端状态暂不可用' : '暂无隧道' }}</p><p v-else-if="!visible.length" class="empty">无匹配隧道</p>
    <div v-else class="table-scroll"><table class="tunnel-table"><thead><tr><th>名称</th><th class="desktop-cell">路由</th><th class="desktop-cell">远端连接</th><th class="desktop-cell">本机运行</th><th class="desktop-cell">自启</th><th>操作</th></tr></thead><tbody><tr v-for="item in visible" :key="item.id">
      <td><strong>{{ item.displayName || item.name }}</strong><div class="meta">{{ accountName(item.accountId) }}</div><div class="meta mono tunnel-id">{{ item.id }}</div><div v-if="item.dnsRoutes?.length" class="meta tunnel-domain">{{ item.dnsRoutes.join(', ') }}</div><div class="mobile-tunnel-state meta">{{ labels[item.localRuntimeState] || '未接管' }} · {{ remoteLabel(item) }}</div><div v-if="item.restartRequired" class="notice meta">配置待重启</div></td>
      <td class="desktop-cell"><span class="meta" :class="(item.configMode || 'simple') === 'simple' ? 'mono' : ''">{{ routingSummary(item) }}</span></td><td class="desktop-cell"><span class="badge" :class="item.remoteState === 'connected' ? 'succeeded' : 'interrupted'">{{ remoteLabel(item) }} · {{ item.connections }}</span></td>
      <td class="desktop-cell"><span v-if="item.ownership !== 'managed'" class="meta">{{ item.ownership === 'external' ? '外部管理' : '未接管' }}</span><span v-else class="badge" :class="item.localRuntimeState === 'running' ? 'succeeded' : item.localRuntimeState === 'failed' ? 'failed' : 'interrupted'">{{ labels[item.localRuntimeState] }}</span></td>
      <td class="desktop-cell"><label class="check-label"><input type="checkbox" :checked="autoChecked(item)" :disabled="blocked(item) || item.ownership !== 'managed'" :aria-label="`${item.name} 自动启动`" @change="autoStart(item, $event)"/></label></td>
      <td><div class="tunnel-actions"><button class="icon-button quiet" :disabled="blocked(item) || !canStart(item)" title="启动隧道" aria-label="启动隧道" @click="action(item, 'start')"><Play :size="18"/></button><button class="icon-button quiet" :disabled="blocked(item) || item.ownership !== 'managed' || !['running', 'starting', 'backoff'].includes(item.localRuntimeState)" title="停止隧道" aria-label="停止隧道" @click="action(item, 'stop')"><Square :size="18"/></button><button class="icon-button quiet" title="查看隧道" aria-label="查看隧道" @click="openDetails(item)"><Search :size="18"/></button></div></td>
    </tr></tbody></table></div>
  </div></section>
  <EditorDialog v-if="createOpen" title="创建隧道" wide :busy="busy" @close="createOpen = false">
    <form class="form-stack" @submit.prevent="create"><label>Cloudflare 账号<select v-model="form.accountId" required><option v-for="account in accounts" :key="account.id" :value="account.id" :disabled="account.state !== 'authorized'">{{ account.name }}{{ account.state === 'authorized' ? '' : '（未授权）' }}</option></select></label><label>远端名称<input v-model="form.name" required pattern="[A-Za-z0-9][A-Za-z0-9_\-]{0,62}" maxlength="63"/></label><label>路由模式<select v-model="form.configMode"><option value="simple">单源站</option><option value="ingress">多规则</option></select></label>
      <label v-if="form.configMode === 'simple'">源站地址<input v-model="form.originUrl" type="url" required/></label>
      <div v-else class="ingress-editor"><div class="section-title"><h3>匹配规则</h3><button type="button" @click="addRule(form)"><Plus :size="18"/>添加规则</button></div><div v-for="(rule, index) in form.ingress.rules" :key="rule.id" class="ingress-rule"><div class="ingress-rule-heading"><strong>规则 {{ index + 1 }}</strong><div class="row"><button type="button" class="icon-button quiet" title="上移" aria-label="上移" :disabled="index === 0" @click="moveRule(form, index, -1)"><ArrowUp :size="18"/></button><button type="button" class="icon-button quiet" title="下移" aria-label="下移" :disabled="index === form.ingress.rules.length - 1" @click="moveRule(form, index, 1)"><ArrowDown :size="18"/></button><button type="button" class="icon-button quiet" title="删除规则" aria-label="删除规则" @click="removeRule(form, index)"><X :size="18"/></button></div></div><div class="ingress-rule-grid"><label>Hostname<input v-model="rule.hostname" spellcheck="false" placeholder="app.example.com 或 *.example.com"/></label><label>Path 正则<input v-model="rule.path" spellcheck="false" placeholder="可选，例如 ^/api/.*"/></label></div><label>服务地址<input v-model="rule.service" type="url" required placeholder="http://localhost:8080"/></label></div><label>兜底服务<input v-model="form.ingress.fallback.service" required placeholder="http_status:404 或 HTTP(S) 地址"/></label><label>样例 URL<input v-model="form.sampleUrl" type="url" placeholder="https://app.example.com/api/health"/></label><p class="meta">规则按列表顺序匹配，兜底始终最后执行。</p></div>
      <label>连接协议<select v-model="form.protocol"><option value="auto">自动</option><option value="quic">QUIC</option><option value="http2">HTTP/2</option></select></label><label>DNS 域名<input v-model="form.domain" spellcheck="false" placeholder="可选"/></label><label class="check-label"><input v-model="form.startAfterCreate" type="checkbox"/>创建后启动</label><label class="check-label"><input v-model="form.autoStart" type="checkbox"/>{{ autoStartLabel() }}</label><p v-if="createAccount?.state !== 'authorized'" class="notice">请先在 Cloudflare 授权页完成此账号授权。</p><p v-if="error" class="error" role="alert">{{ error }}</p><div class="form-actions"><button v-if="form.configMode === 'ingress'" type="button" :disabled="busy || !form.name" @click="validateIngress(true)"><Pencil :size="18"/>验证规则</button><button class="primary" :disabled="busy || maintenance || accountBusy || createAccount?.state !== 'authorized'"><Plus :size="18"/>创建</button></div>
    </form>
    <p v-if="validationTask?.kind === 'tunnel.ingress.validate' && validationTask.targetId === 'tunnel:create:ingress'" class="notice">{{ validationTask.state === 'succeeded' ? '规则校验通过' : validationTask.state === 'running' || validationTask.state === 'queued' ? '正在校验规则' : validationTask.error || '' }}</p>
  </EditorDialog>
  <EditorDialog v-if="selected" :title="selected.displayName || selected.name" wide :busy="busy" @close="closeDetails">
    <dl class="details"><div><dt>UUID</dt><dd class="mono">{{ selected.id }}<button class="icon-button quiet" title="复制 UUID" aria-label="复制 UUID" @click="copy(selected.id)"><Copy :size="16"/></button></dd></div><div><dt>远端名称</dt><dd>{{ selected.name }}</dd></div><div><dt>Cloudflare 账号</dt><dd>{{ selectedAccount?.name || '账号资料不可用' }}</dd></div><div><dt>本机 / 远端</dt><dd>{{ selected.ownership === 'managed' ? labels[selected.localRuntimeState] : '未接管' }} / {{ remoteLabel(selected) }}</dd></div><div><dt>路由</dt><dd>{{ routingSummary(selected) }}</dd></div><div><dt>配置</dt><dd>{{ configLabels[selected.localConfigState] || selected.localConfigState }}</dd></div><div v-if="selected.lastError"><dt>最近错误</dt><dd class="error">{{ selected.lastError }}</dd></div></dl>
    <div class="tunnel-modes" role="tablist" aria-label="隧道详情"><button :class="{ selected: mode === 'config' }" title="配置" @click="mode = 'config'"><Pencil :size="18"/>配置</button><button :class="{ selected: mode === 'dns' }" title="DNS" @click="mode = 'dns'"><Globe :size="18"/>DNS</button><button :class="{ selected: mode === 'logs' }" title="日志" @click="mode = 'logs'"><FileText :size="18"/>日志</button><button :class="{ selected: mode === 'credentials' }" title="凭据" @click="mode = 'credentials'"><FileUp :size="18"/>凭据</button></div>
    <label v-if="mode === 'config' && selected.ownership === 'managed' && edit.configMode !== (selected.configMode || 'simple')" class="check-label"><input v-model="edit.confirmModeChange" type="checkbox"/>确认切换路由模式并按当前配置保存</label>
    <form v-if="mode === 'config' && selected.ownership === 'managed'" class="form-stack" @submit.prevent="save"><label>显示名称<input v-model="edit.displayName" maxlength="128"/></label><label>路由模式<select v-model="edit.configMode"><option value="simple">单源站</option><option value="ingress">多规则</option></select></label><label v-if="edit.configMode === 'simple'">源站地址<input v-model="edit.originUrl" type="url" required/></label><div v-else class="ingress-editor"><div class="section-title"><h3>匹配规则</h3><button type="button" @click="addRule(edit)"><Plus :size="18"/>添加规则</button></div><div v-for="(rule, index) in edit.ingress.rules" :key="rule.id" class="ingress-rule"><div class="ingress-rule-heading"><strong>规则 {{ index + 1 }}</strong><div class="row"><button type="button" class="icon-button quiet" title="上移" aria-label="上移" :disabled="index === 0" @click="moveRule(edit, index, -1)"><ArrowUp :size="18"/></button><button type="button" class="icon-button quiet" title="下移" aria-label="下移" :disabled="index === edit.ingress.rules.length - 1" @click="moveRule(edit, index, 1)"><ArrowDown :size="18"/></button><button type="button" class="icon-button quiet" title="删除规则" aria-label="删除规则" @click="removeRule(edit, index)"><X :size="18"/></button></div></div><div class="ingress-rule-grid"><label>Hostname<input v-model="rule.hostname" spellcheck="false" placeholder="app.example.com 或 *.example.com"/></label><label>Path 正则<input v-model="rule.path" spellcheck="false" placeholder="可选，例如 ^/api/.*"/></label></div><label>服务地址<input v-model="rule.service" type="url" required placeholder="http://localhost:8080"/></label></div><label>兜底服务<input v-model="edit.ingress.fallback.service" required placeholder="http_status:404 或 HTTP(S) 地址"/></label><label>样例 URL<input v-model="edit.sampleUrl" type="url" placeholder="https://app.example.com/api/health"/></label><div class="form-actions"><button type="button" :disabled="selectedBusy || editConflict" @click="validateIngress()"><Pencil :size="18"/>验证规则</button></div><p v-if="validationTask?.targetId === selected.id && validationTask.kind === 'tunnel.ingress.validate'" :class="validationTask.state === 'failed' ? 'error' : 'notice'">{{ validationTask.state === 'succeeded' ? `规则校验通过${validationMatch ? ` · 命中 ${validationMatch.ruleId || '兜底规则'}` : ''}` : validationTask.state === 'running' || validationTask.state === 'queued' ? '正在校验规则' : validationTask.error || '' }}</p><div class="ingress-import"><div class="section-title"><h3>导入 YAML</h3><button type="button" :disabled="selectedBusy || editConflict || !ingressFile" @click="previewIngressImport"><FileUp :size="18"/>预览</button></div><input type="file" accept=".yml,.yaml,text/yaml,application/yaml" aria-label="选择 YAML 配置" :disabled="selectedBusy" @change="ingressFile = ($event.target as HTMLInputElement).files?.[0]; importTaskId = ''"/><p v-if="importTask?.targetId === selected.id" :class="importTask.state === 'failed' ? 'error' : 'notice'">{{ importTask.state === 'succeeded' ? `导入预览通过${importTask.result?.credentialsReplaced ? '，凭据路径会替换为面板路径' : ''}` : importTask.state === 'running' || importTask.state === 'queued' ? '正在解析并校验' : importTask.error || '' }}</p><div v-if="importedRouting && importTask?.targetId === selected.id" class="form-actions"><button type="button" @click="applyIngressImport"><FileUp :size="18"/>采用导入配置</button></div></div></div><label>连接协议<select v-model="edit.protocol"><option value="auto">自动</option><option value="quic">QUIC</option><option value="http2">HTTP/2</option></select></label><label class="check-label"><input type="checkbox" :checked="autoChecked(selected)" :disabled="selectedBusy" @change="autoStart(selected, $event)"/>{{ autoStartLabel(selected) }}</label><p v-if="editConflict" class="notice">配置版本已变化<button type="button" class="quiet" @click="reloadDraft">重新载入</button></p><p v-if="selected.restartRequired" class="notice">配置已保存，等待重启生效</p><div class="form-actions"><button :disabled="selectedBusy || editConflict || (edit.configMode !== (selected.configMode || 'simple') && !edit.confirmModeChange)"><Save :size="18"/>保存</button><button type="button" :disabled="selectedBusy || !usable || selected.localConfigState !== 'valid'" @click="action(selected, 'restart')"><RotateCw :size="18"/>重启</button></div></form>
    <p v-else-if="mode === 'config'" class="notice">缺少本机托管配置和凭据</p>
    <div v-if="mode === 'dns'" class="form-stack">
      <div class="section-title"><h3>已有域名</h3><button v-if="(selected.accountId || 'legacy') === 'legacy'" type="button" class="icon-button quiet" title="同步旧域名" :disabled="busy || accountBusy || selectedAccount?.state !== 'authorized'" @click="submit('tunnels/dns/refresh')"><RefreshCw :size="18"/></button></div>
      <p v-if="selected.dnsRoutes?.length" class="mono meta">{{ selected.dnsRoutes.join(', ') }}</p><p v-else class="empty">暂无已知域名</p><ErrorNotice v-if="(selected.accountId || 'legacy') === 'legacy'" :error="snapshot?.dnsError"/>
      <form class="form-stack" @submit.prevent="routeDNS"><label>快速设置域名（隧道授权）<input v-model="dns.domain" required spellcheck="false"/></label><label class="check-label"><input v-model="dns.overwrite" type="checkbox"/>覆盖已有 DNS 记录</label><label v-if="dns.overwrite" class="check-label"><input v-model="dns.confirmOverwrite" type="checkbox" required/>确认覆盖此域名的已有记录</label><button :disabled="selectedBusy || accountBusy || selectedAccount?.state !== 'authorized' || !usable || (dns.overwrite && !dns.confirmOverwrite)"><Globe :size="18"/>设置路由</button></form>
      <div class="ingress-editor">
        <div class="section-title"><h3>区域记录</h3><div class="row"><button type="button" class="icon-button quiet" title="刷新当前页区域" :disabled="busy || accountBusy || !selectedAccount?.dnsToken?.configured" @click="refreshDNSZones"><RefreshCw :size="18"/></button><button type="button" class="icon-button quiet" title="上一页区域" :disabled="!dnsZones || dnsZones.page <= 1" @click="loadDNSZones((dnsZones?.page || 1) - 1)"><ArrowUp :size="18"/></button><button type="button" class="icon-button quiet" title="下一页区域" :disabled="!dnsZones || dnsZones.page >= dnsZones.totalPages" @click="loadDNSZones((dnsZones?.page || 1) + 1)"><ArrowDown :size="18"/></button></div></div>
        <p v-if="!selectedAccount?.dnsToken?.configured" class="notice">此账号尚未配置 DNS Token。</p>
        <p v-else-if="dnsZones?.cacheMiss" class="notice">请刷新可访问区域列表。</p>
        <label>扫描范围<select v-model="scanScope" aria-label="扫描范围" :disabled="selectedBusy || busy"><option value="current">当前区域</option><option value="selected">所选区域</option><option value="all">该账号全部可访问区域</option></select></label>
        <label v-if="scanScope === 'current'">当前区域<select v-model="currentScanZone" aria-label="当前扫描区域" :disabled="selectedBusy || busy"><option value="">选择区域</option><option v-for="zone in dnsZones?.items || []" :key="zone.id" :value="zone.id">{{ zone.name }}</option></select></label>
        <label v-if="scanScope === 'selected' && dnsZones?.items.length">扫描区域<select multiple size="4" aria-label="扫描区域" :value="selectedZoneIDs" :disabled="selectedBusy || busy" @change="limitSelectedZones"><option v-for="zone in dnsZones.items" :key="zone.id" :value="zone.id">{{ zone.name }}</option></select></label>
        <div class="form-actions"><button type="button" :disabled="selectedBusy || busy || (scanScope === 'selected' && !selectedZoneIDs.length) || (scanScope === 'current' && !currentScanZone) || !selectedAccount?.dnsToken?.configured" @click="discoverDNS(false)"><Search :size="18"/>{{ dnsScan ? '重新扫描' : '扫描旧 CNAME' }}</button><button v-if="scanScope === 'selected' && selectedZoneIDs.length" type="button" class="quiet" :disabled="selectedBusy || busy" @click="selectedZoneIDs = []"><X :size="18"/>清空选择</button><span v-if="dnsZones" class="meta">已选 {{ selectedZoneIDs.length }} 个 · 第 {{ dnsZones.page }} / {{ dnsZones.totalPages || 1 }} 页 · {{ dnsZones.totalCount }} 个可访问区域</span></div>
        <p v-if="scanRunning" class="notice">正在扫描 {{ dnsScan?.scope === 'all' ? '该账号全部可访问区域' : '所选区域' }}</p>
        <p v-else-if="dnsScan" class="notice">{{ dnsScan.complete ? '本次分页扫描已完成' : (scanReasons[dnsScan.reason || 'interrupted'] || '扫描尚未完成') }} · 本轮 {{ dnsCandidates.length }} 条候选，累计 {{ dnsScan.candidates }} 条<span v-if="dnsScan.retryAt"> · 可重试时间 {{ new Date(dnsScan.retryAt).toLocaleString() }}</span></p>
        <div v-if="dnsScan" class="meta">已完成 {{ dnsScan.completedZones }} / {{ dnsScan.zoneCount }} 个区域 · {{ dnsScan.pages }} 页 · 本轮 {{ dnsScan.requests }} / 200 次请求<span v-if="!dnsScan.zoneListingDone"> · 区域列表仍在读取</span></div>
        <div class="form-actions"><button v-if="!scanRunning && dnsScan?.cursor" type="button" :disabled="selectedBusy || busy" @click="discoverDNS(true)"><Play :size="18"/>继续扫描</button><button v-if="dnsDiscoveryTask?.canCancel" type="button" class="quiet" @click="submit(`tasks/${dnsDiscoveryTask.taskId}/cancel`, 'POST')"><Square :size="18"/>取消扫描</button></div>
        <details v-for="zone in dnsScan?.zones || []" :key="zone.zone.id" class="task-result">
          <summary>{{ zone.zone.name }} · {{ zone.complete ? '已读完' : `下一页 ${zone.nextPage}` }} · 本轮 {{ dnsCandidates.filter(item => item.zoneId === zone.zone.id).length }} 条候选</summary>
          <div v-for="candidate in dnsCandidates.filter(item => item.zoneId === zone.zone.id)" :key="candidate.recordId" class="ingress-rule">
            <div class="section-title"><strong>{{ candidate.name }}</strong><button type="button" :disabled="selectedBusy || busy || isDNSBound(candidate)" @click="bindDNS(candidate)"><Globe :size="18"/>{{ isDNSBound(candidate) ? '已关联' : '关联此记录' }}</button></div>
            <span class="meta">{{ candidate.target }} · {{ candidate.proxied ? '已代理' : '仅 DNS' }}</span>
          </div>
        </details>
        <form class="form-stack" @submit.prevent="createDNSBinding"><h3>创建 ingress 路由</h3><label>DNS 区域<select v-model="routeZoneID" :disabled="selectedBusy || busy || !dnsZones?.items.length" required><option value="">选择区域</option><option v-for="zone in dnsZones?.items || []" :key="zone.id" :value="zone.id">{{ zone.name }}</option></select></label><label>Hostname 候选<select :value="routeDomain" :disabled="selectedBusy || busy || !selected.ingressHosts?.length" @change="routeDomain = ($event.target as HTMLSelectElement).value"><option value="">手动输入</option><option v-for="host in selected.ingressHosts || []" :key="host" :value="host">{{ host }}</option></select></label><label>DNS 名称<input v-model="routeDomain" required spellcheck="false" placeholder="例如 app.example.com 或 *.example.com"/></label><label class="check-label"><input v-model="dns.proxied" type="checkbox"/>Cloudflare 代理</label><button :disabled="selectedBusy || busy || !routeZoneID || !routeDomain || !selectedAccount?.dnsToken?.configured"><Plus :size="18"/>创建并核验 CNAME</button></form>
        <div v-if="selected.dnsBindings?.length"><h3>已关联记录</h3><div v-for="binding in selected.dnsBindings" :key="`${binding.zoneId}:${binding.recordId}`" class="meta mono">{{ binding.name }} · {{ binding.zoneId }} · {{ binding.source === 'panel' ? '面板创建' : '扫描发现' }} · {{ binding.verificationState === 'verified' ? '已核验' : binding.verificationState }}</div></div>
      </div>
    </div>
    <div v-if="mode === 'logs'" class="tunnel-log"><div class="section-title"><h2>最近日志</h2><div class="row"><button class="icon-button quiet" title="刷新日志" aria-label="刷新日志" @click="loadLogs"><RefreshCw :size="18"/></button><button class="icon-button quiet" :title="following ? '暂停跟随' : '跟随日志'" :aria-label="following ? '暂停跟随' : '跟随日志'" @click="following ? stopFollowing() : followLogs()"><Square v-if="following" :size="18"/><Play v-else :size="18"/></button><button class="icon-button quiet" title="复制日志" aria-label="复制日志" :disabled="!logs.length" @click="copyLogs"><Copy :size="18"/></button><button class="icon-button quiet" title="清空显示" aria-label="清空显示" :disabled="!logs.length" @click="clearLogs"><Eraser :size="18"/></button></div></div><p v-if="logError" class="error" role="alert">{{ logError }}</p><pre>{{ logs.length ? logs.join('\n') : '暂无日志' }}</pre></div>
    <form v-if="mode === 'credentials'" class="form-stack" @submit.prevent="importCredentials"><label>凭据 JSON<input type="file" accept=".json" :disabled="selectedBusy" @change="selectedFile = ($event.target as HTMLInputElement).files?.[0]"/></label><label v-if="(selected.configMode || 'simple') === 'simple'">源站地址<input v-model="edit.originUrl" type="url" required/></label><label>连接协议<select v-model="edit.protocol"><option value="auto">自动</option><option value="quic">QUIC</option><option value="http2">HTTP/2</option></select></label><label v-if="selected.ownership !== 'managed'" class="check-label"><input v-model="confirmAdopt" type="checkbox" required/>确认接管此隧道的本机配置</label><button :disabled="selectedBusy || accountBusy || !selectedFile || ['running', 'starting', 'backoff', 'stopping'].includes(selected.localRuntimeState) || (selected.ownership !== 'managed' && !confirmAdopt)"><FileUp :size="18"/>验证并导入</button></form>
    <ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/>
    <div class="form-actions"><button class="danger" :disabled="selectedBusy || accountBusy || selectedAccount?.state !== 'authorized' || !usable" @click="mode = mode === 'delete' ? 'config' : 'delete'"><Trash2 :size="18"/>删除隧道</button></div>
    <form v-if="mode === 'delete'" class="delete-confirm form-stack" @submit.prevent="remove"><p>删除远端隧道和本机托管文件。DNS 记录保留。</p><label>输入远端名称 {{ selected.name }}<input v-model="deleteName" autocomplete="off"/></label><button class="danger" :disabled="selectedBusy || accountBusy || deleteName !== selected.name"><Trash2 :size="18"/>确认删除</button></form>
  </EditorDialog>
</template>
