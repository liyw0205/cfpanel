<script setup lang="ts">
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import { Copy, Eraser, FileText, FileUp, Globe, Pencil, Play, Plus, RefreshCw, RotateCw, Save, Search, Square, Trash2 } from '@lucide/vue'
import { ApiError, api } from '../api'
import { copyText } from '../clipboard'
import { notify } from '../feedback'
import type { Config, RemoteSnapshot, Task, TunnelFilters, TunnelView } from '../types'
import EditorDialog from './EditorDialog.vue'
import TaskList from './TaskList.vue'
import ErrorNotice from './ErrorNotice.vue'
import { presentError } from '../errors'

const props = defineProps<{ snapshot?: RemoteSnapshot; tasks: Task[]; filters: TunnelFilters; accountBusy: boolean; usable: boolean; authorized: boolean; maintenance: boolean; canRefresh: boolean; defaults?: Config['tunnelDefaults']; defaultAutoStart?: boolean; runtimeMode?: string }>()
const emit = defineEmits<{ changed: [task?: Task]; filtersChanged: [filters: TunnelFilters] }>()
const query = computed({ get: () => props.filters.query, set: query => emit('filtersChanged', { ...props.filters, query }) })
const filter = computed({ get: () => props.filters.remote, set: remote => emit('filtersChanged', { ...props.filters, remote }) })
const localFilter = computed({ get: () => props.filters.local, set: local => emit('filtersChanged', { ...props.filters, local }) })
const error = ref(''), busy = ref(false)
const errorDetail = ref('')
const selectedId = ref(''), createOpen = ref(false), mode = ref('config'), deleteName = ref('')
const logs = ref<string[]>([]), logError = ref(''), following = ref(false), selectedFile = ref<File>(), confirmAdopt = ref(false)
const form = reactive({ name: '', originUrl: 'http://localhost:80', protocol: 'auto', autoStart: false, startAfterCreate: false, domain: '', overwriteDNS: false, confirmOverwriteDNS: false })
const edit = reactive({ revision: 1, originUrl: '', protocol: 'auto', displayName: '' })
const dns = reactive({ domain: '', overwrite: false, confirmOverwrite: false })
const pendingAuto = ref<Record<string, { enabled: boolean; taskId?: string }>>({})
const selected = computed(() => props.snapshot?.items.find(item => item.id === selectedId.value))
const activeTasks = computed(() => props.tasks.filter(t => ['queued', 'running', 'waiting_user', 'cancelling'].includes(t.state)))
const tunnelTasks = computed(() => props.tasks.filter(t => t.kind.startsWith('tunnel.')))
const visible = computed(() => (props.snapshot?.items || []).filter(item => `${item.displayName || ''} ${item.name} ${item.id} ${item.dnsRoutes?.join(' ') || ''}`.toLowerCase().includes(query.value.toLowerCase()) && (filter.value === 'all' || item.remoteState === filter.value) && (localFilter.value === 'all' || (localFilter.value === 'unmanaged' ? item.ownership !== 'managed' : item.ownership === 'managed' && item.localRuntimeState === localFilter.value))))
const labels: Record<string, string> = { stopped: '已停止', starting: '启动中', running: '运行中', backoff: '等待重试', stopping: '停止中', failed: '异常', unknown: '未知' }
const configLabels: Record<string, string> = { valid: '就绪', missing: '缺少配置', invalid: '配置无效', missing_credentials: '缺少有效凭据', invalid_credentials: '凭据无效' }
const selectedBusy = computed(() => !!selected.value && blocked(selected.value))
const editConflict = computed(() => !!selected.value && edit.revision !== selected.value.revision)
let logEvents: EventSource | undefined
let logRequest = 0
let requestKey = '', requestFingerprint = '', originalEdit = ''

function draft(item: TunnelView) { return { revision: item.revision, originUrl: item.originUrl || 'http://localhost:80', protocol: item.protocol || 'auto', displayName: item.displayName || '' } }
function reloadDraft() { if (selected.value) { Object.assign(edit, draft(selected.value)); originalEdit = JSON.stringify(edit) } }
watch(selected, item => {
  if (!item) { selectedId.value = ''; stopFollowing(); return }
  const next = draft(item)
  const sameValues = edit.originUrl === next.originUrl && edit.protocol === next.protocol && edit.displayName === next.displayName
  if (JSON.stringify(edit) === originalEdit || sameValues) reloadDraft()
})
watch(mode, value => { stopFollowing(); if (value === 'logs') loadLogs() }, { flush: 'sync' })
watch(selectedId, () => { stopFollowing(); logs.value = []; logError.value = '' }, { flush: 'sync' })
watch(() => props.tasks, tasks => {
  for (const [id, pending] of Object.entries(pendingAuto.value)) {
    const task = tasks.find(t => t.taskId === pending.taskId)
    if (task && !['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)) delete pendingAuto.value[id]
  }
})
onUnmounted(stopFollowing)
function blocked(item: TunnelView) { return busy.value || props.maintenance || !!pendingAuto.value[item.id] || activeTasks.value.some(t => t.targetId === item.id || t.kind === 'tunnel.create.recover') }
function autoChecked(item: TunnelView) { return pendingAuto.value[item.id]?.enabled ?? item.autoStart }
function autoStartLabel(item?: TunnelView) { return (item?.runtimeMode || props.runtimeMode) === 'systemd' ? '开机自启' : '随面板启动' }
function openCreate() {
  if (busy.value || props.maintenance || props.accountBusy || !props.authorized || !props.usable) return
  Object.assign(form, { name: '', originUrl: props.defaults?.originUrl || 'http://localhost:80', protocol: props.defaults?.protocol || 'auto', autoStart: !!props.defaultAutoStart, startAfterCreate: false, domain: '', overwriteDNS: false, confirmOverwriteDNS: false })
  error.value = ''; errorDetail.value = ''; createOpen.value = true
}
defineExpose({ openCreate })
function canStart(item: TunnelView) { return props.usable && item.ownership === 'managed' && item.localConfigState === 'valid' && item.credentialsPresent && !['running', 'starting', 'backoff', 'stopping'].includes(item.localRuntimeState) }
function remoteLabel(item: TunnelView) { return item.remoteState === 'connected' ? '已连接' : item.remoteState === 'deleted' ? '已删除' : item.remoteState === 'unknown' ? '未知' : '未连接' }
async function submit(path: string, method = 'POST', body?: unknown) {
  busy.value = true; error.value = ''; errorDetail.value = ''
  const fingerprint = JSON.stringify([path, method, body instanceof FormData ? selectedFile.value?.name : body])
  if (fingerprint !== requestFingerprint || !requestKey) { requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join(''); requestFingerprint = fingerprint }
  try { const task = await api<Task>(path, method, body, requestKey); requestKey = ''; notify('任务已创建'); emit('changed', task); return task }
  catch (e) { error.value = presentError(e); errorDetail.value = e instanceof ApiError ? e.detail : ''; return undefined }
  finally { busy.value = false }
}
async function create() { if (await submit('tunnels', 'POST', form)) { createOpen.value = false; form.name = ''; form.domain = '' } }
async function save() { if (selected.value) await submit(`tunnels/${selected.value.id}`, 'PATCH', edit) }
async function action(item: TunnelView, command: string) { await submit(`tunnels/${item.id}/${command}`, 'POST', { revision: item.revision }) }
async function autoStart(item: TunnelView, event: Event) {
  const enabled = (event.target as HTMLInputElement).checked
  pendingAuto.value[item.id] = { enabled }
  const task = await submit(`tunnels/${item.id}/autostart`, 'PUT', { revision: item.revision, enabled })
  if (task) pendingAuto.value[item.id] = { enabled, taskId: task.taskId }
  else delete pendingAuto.value[item.id]
}
async function routeDNS() { const item = selected.value; if (item) await submit(`tunnels/${item.id}/dns`, 'POST', { revision: item.revision, ...dns }) }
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
function openDetails(item: TunnelView) { error.value = ''; errorDetail.value = ''; selectedId.value = item.id; mode.value = 'config'; deleteName.value = ''; selectedFile.value = undefined; confirmAdopt.value = false; Object.assign(dns, { domain: '', overwrite: false, confirmOverwrite: false }); reloadDraft() }
</script>

<template>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>隧道列表</h2><div class="row"><button :disabled="busy || !canRefresh || accountBusy" @click="submit('tunnels/refresh')"><RefreshCw :size="18"/>刷新远端</button><button class="primary" :disabled="busy || maintenance || accountBusy || !authorized || !usable" @click="openCreate"><Plus :size="18"/>创建隧道</button></div></div>
    <div class="table-tools"><label class="search-input"><Search :size="18"/><input v-model="query" aria-label="搜索隧道" placeholder="搜索名称或 UUID"/></label><select v-model="filter" aria-label="远端状态筛选"><option value="all">全部远端状态</option><option value="connected">已连接</option><option value="disconnected">未连接</option></select><select v-model="localFilter" aria-label="本机状态筛选"><option value="all">全部本机状态</option><option value="running">运行中</option><option value="starting">启动中</option><option value="stopped">已停止</option><option value="stopping">停止中</option><option value="failed">异常</option><option value="backoff">等待重试</option><option value="unknown">未知</option><option value="unmanaged">未接管 / 外部管理</option></select></div>
    <p v-if="snapshot?.stale" class="notice">{{ snapshot.checkedAt.startsWith('0001') ? '尚未读取远端状态' : '远端状态已过期' }}</p><ErrorNotice :error="snapshot?.error"/><ErrorNotice :error="snapshot?.dnsError"/><p v-if="error && !selected && !createOpen" class="error" role="alert">{{ error }}</p>
    <p v-if="!snapshot?.items.length" class="empty">{{ snapshot?.error ? '远端状态暂不可用' : '暂无隧道' }}</p><p v-else-if="!visible.length" class="empty">无匹配隧道</p>
    <div v-else class="table-scroll"><table class="tunnel-table"><thead><tr><th>名称</th><th class="desktop-cell">源站</th><th class="desktop-cell">远端连接</th><th class="desktop-cell">本机运行</th><th class="desktop-cell">自启</th><th>操作</th></tr></thead><tbody><tr v-for="item in visible" :key="item.id">
      <td><strong>{{ item.displayName || item.name }}</strong><div class="meta mono tunnel-id">{{ item.id }}</div><div v-if="item.dnsRoutes?.length" class="meta tunnel-domain">{{ item.dnsRoutes.join(', ') }}</div><div class="mobile-tunnel-state meta">{{ labels[item.localRuntimeState] || '未接管' }} · {{ remoteLabel(item) }}</div><div v-if="item.restartRequired" class="notice meta">配置待重启</div></td>
      <td class="desktop-cell"><span class="meta mono">{{ item.originUrl || '-' }}</span></td><td class="desktop-cell"><span class="badge" :class="item.remoteState === 'connected' ? 'succeeded' : 'interrupted'">{{ remoteLabel(item) }} · {{ item.connections }}</span></td>
      <td class="desktop-cell"><span v-if="item.ownership !== 'managed'" class="meta">{{ item.ownership === 'external' ? '外部管理' : '未接管' }}</span><span v-else class="badge" :class="item.localRuntimeState === 'running' ? 'succeeded' : item.localRuntimeState === 'failed' ? 'failed' : 'interrupted'">{{ labels[item.localRuntimeState] }}</span></td>
      <td class="desktop-cell"><label class="check-label"><input type="checkbox" :checked="autoChecked(item)" :disabled="blocked(item) || item.ownership !== 'managed'" :aria-label="`${item.name} 自动启动`" @change="autoStart(item, $event)"/></label></td>
      <td><div class="tunnel-actions"><button class="icon-button quiet" :disabled="blocked(item) || !canStart(item)" title="启动隧道" aria-label="启动隧道" @click="action(item, 'start')"><Play :size="18"/></button><button class="icon-button quiet" :disabled="blocked(item) || item.ownership !== 'managed' || !['running', 'starting', 'backoff'].includes(item.localRuntimeState)" title="停止隧道" aria-label="停止隧道" @click="action(item, 'stop')"><Square :size="18"/></button><button class="icon-button quiet" title="查看隧道" aria-label="查看隧道" @click="openDetails(item)"><Search :size="18"/></button></div></td>
    </tr></tbody></table></div>
  </div></section>
  <section class="section"><div class="tool-frame"><h2>隧道任务</h2><TaskList :tasks="tunnelTasks" :all-tasks="tasks" @changed="emit('changed', $event)"/></div></section>
  <EditorDialog v-if="createOpen" title="创建隧道" :busy="busy" @close="createOpen = false">
    <form class="form-stack" @submit.prevent="create"><label>远端名称<input v-model="form.name" required pattern="[A-Za-z0-9][A-Za-z0-9_\-]{0,62}" maxlength="63"/></label><label>源站地址<input v-model="form.originUrl" type="url" required/></label><label>连接协议<select v-model="form.protocol"><option value="auto">自动</option><option value="quic">QUIC</option><option value="http2">HTTP/2</option></select></label><label>DNS 域名<input v-model="form.domain" spellcheck="false" placeholder="可选"/></label><label class="check-label"><input v-model="form.startAfterCreate" type="checkbox"/>创建后启动</label><label class="check-label"><input v-model="form.autoStart" type="checkbox"/>{{ autoStartLabel() }}</label><p v-if="error" class="error" role="alert">{{ error }}</p><div class="form-actions"><button class="primary" :disabled="busy || maintenance || accountBusy"><Plus :size="18"/>创建</button></div></form>
  </EditorDialog>
  <EditorDialog v-if="selected" :title="selected.displayName || selected.name" :busy="busy" @close="selectedId = ''">
    <dl class="details"><div><dt>UUID</dt><dd class="mono">{{ selected.id }}<button class="icon-button quiet" title="复制 UUID" aria-label="复制 UUID" @click="copy(selected.id)"><Copy :size="16"/></button></dd></div><div><dt>远端名称</dt><dd>{{ selected.name }}</dd></div><div><dt>本机 / 远端</dt><dd>{{ selected.ownership === 'managed' ? labels[selected.localRuntimeState] : '未接管' }} / {{ remoteLabel(selected) }}</dd></div><div><dt>配置</dt><dd>{{ configLabels[selected.localConfigState] || selected.localConfigState }}</dd></div><div v-if="selected.lastError"><dt>最近错误</dt><dd class="error">{{ selected.lastError }}</dd></div></dl>
    <div class="tunnel-modes" role="tablist" aria-label="隧道详情"><button :class="{ selected: mode === 'config' }" title="配置" @click="mode = 'config'"><Pencil :size="18"/>配置</button><button :class="{ selected: mode === 'dns' }" title="DNS" @click="mode = 'dns'"><Globe :size="18"/>DNS</button><button :class="{ selected: mode === 'logs' }" title="日志" @click="mode = 'logs'"><FileText :size="18"/>日志</button><button :class="{ selected: mode === 'credentials' }" title="凭据" @click="mode = 'credentials'"><FileUp :size="18"/>凭据</button></div>
    <form v-if="mode === 'config' && selected.ownership === 'managed'" class="form-stack" @submit.prevent="save"><label>显示名称<input v-model="edit.displayName" maxlength="128"/></label><label>源站地址<input v-model="edit.originUrl" type="url" required/></label><label>连接协议<select v-model="edit.protocol"><option value="auto">自动</option><option value="quic">QUIC</option><option value="http2">HTTP/2</option></select></label><label class="check-label"><input type="checkbox" :checked="autoChecked(selected)" :disabled="selectedBusy" @change="autoStart(selected, $event)"/>{{ autoStartLabel(selected) }}</label><p v-if="editConflict" class="notice">配置版本已变化<button type="button" class="quiet" @click="reloadDraft">重新载入</button></p><p v-if="selected.restartRequired" class="notice">配置已保存，等待重启生效</p><div class="form-actions"><button :disabled="selectedBusy || editConflict"><Save :size="18"/>保存</button><button type="button" :disabled="selectedBusy || !usable || selected.localConfigState !== 'valid'" @click="action(selected, 'restart')"><RotateCw :size="18"/>重启</button></div></form>
    <p v-else-if="mode === 'config'" class="notice">缺少本机托管配置和凭据</p>
    <form v-if="mode === 'dns'" class="form-stack" @submit.prevent="routeDNS"><div class="section-title"><h3>已有域名</h3><button type="button" class="icon-button quiet" title="同步已有域名" :disabled="busy || accountBusy || !authorized" @click="submit('tunnels/dns/refresh')"><RefreshCw :size="18"/></button></div><p v-if="selected.dnsRoutes?.length" class="mono meta">{{ selected.dnsRoutes.join(', ') }}</p><p v-else class="empty">暂无已知域名</p><ErrorNotice :error="snapshot?.dnsError"/><label>域名<input v-model="dns.domain" required spellcheck="false"/></label><label class="check-label"><input v-model="dns.overwrite" type="checkbox"/>覆盖已有 DNS 记录</label><label v-if="dns.overwrite" class="check-label"><input v-model="dns.confirmOverwrite" type="checkbox" required/>确认覆盖此域名的已有记录</label><button :disabled="selectedBusy || accountBusy || !authorized || !usable || (dns.overwrite && !dns.confirmOverwrite)"><Globe :size="18"/>设置路由</button></form>
    <div v-if="mode === 'logs'" class="tunnel-log"><div class="section-title"><h2>最近日志</h2><div class="row"><button class="icon-button quiet" title="刷新日志" aria-label="刷新日志" @click="loadLogs"><RefreshCw :size="18"/></button><button class="icon-button quiet" :title="following ? '暂停跟随' : '跟随日志'" :aria-label="following ? '暂停跟随' : '跟随日志'" @click="following ? stopFollowing() : followLogs()"><Square v-if="following" :size="18"/><Play v-else :size="18"/></button><button class="icon-button quiet" title="复制日志" aria-label="复制日志" :disabled="!logs.length" @click="copyLogs"><Copy :size="18"/></button><button class="icon-button quiet" title="清空显示" aria-label="清空显示" :disabled="!logs.length" @click="clearLogs"><Eraser :size="18"/></button></div></div><p v-if="logError" class="error" role="alert">{{ logError }}</p><pre>{{ logs.length ? logs.join('\n') : '暂无日志' }}</pre></div>
    <form v-if="mode === 'credentials'" class="form-stack" @submit.prevent="importCredentials"><label>凭据 JSON<input type="file" accept=".json" :disabled="selectedBusy" @change="selectedFile = ($event.target as HTMLInputElement).files?.[0]"/></label><label>源站地址<input v-model="edit.originUrl" type="url" required/></label><label>连接协议<select v-model="edit.protocol"><option value="auto">自动</option><option value="quic">QUIC</option><option value="http2">HTTP/2</option></select></label><label v-if="selected.ownership !== 'managed'" class="check-label"><input v-model="confirmAdopt" type="checkbox" required/>确认接管此隧道的本机配置</label><button :disabled="selectedBusy || accountBusy || !selectedFile || ['running', 'starting', 'backoff', 'stopping'].includes(selected.localRuntimeState) || (selected.ownership !== 'managed' && !confirmAdopt)"><FileUp :size="18"/>验证并导入</button></form>
    <ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/>
    <div class="form-actions"><button class="danger" :disabled="selectedBusy || accountBusy || !authorized || !usable" @click="mode = mode === 'delete' ? 'config' : 'delete'"><Trash2 :size="18"/>删除隧道</button></div>
    <form v-if="mode === 'delete'" class="delete-confirm form-stack" @submit.prevent="remove"><p>删除远端隧道和本机托管文件。DNS 记录保留。</p><label>输入远端名称 {{ selected.name }}<input v-model="deleteName" autocomplete="off"/></label><button class="danger" :disabled="selectedBusy || accountBusy || deleteName !== selected.name"><Trash2 :size="18"/>确认删除</button></form>
  </EditorDialog>
</template>
