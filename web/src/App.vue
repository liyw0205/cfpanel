<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { Archive, ArrowRight, ArrowUpCircle, Boxes, Cloud, CloudDownload, Eye, EyeOff, FileText, Globe, KeyRound, LayoutDashboard, LogOut, Menu, Network, Plus, RefreshCw, Settings, ShieldCheck, X } from '@lucide/vue'
import { ApiError, api, setCSRF } from './api'
import { notify, reportError } from './feedback'
import { presentError } from './errors'
import ToastHost from './components/ToastHost.vue'
import LogsView from './components/LogsView.vue'
import { activeTaskStates, createTaskFeedbackTracker, isQuietTask } from './taskFeedback'
import { createPanelReleaseCheck, type PanelReleaseInfo } from './panelReleaseCheck'
import CloudflareView from './components/CloudflareView.vue'
import TunnelsView from './components/TunnelsView.vue'
import EditorDialog from './components/EditorDialog.vue'
import BackupsView from './components/BackupsView.vue'
import DownloadPicker from './components/DownloadPicker.vue'
import PanelUpdateView from './components/PanelUpdateView.vue'
import SettingsView from './components/SettingsView.vue'
import DNSView from './components/DNSView.vue'
import ApplicationsView from './components/ApplicationsView.vue'
import type { AccountProfile, AuthorizationStatus, BinaryStatus, Config, RemoteSnapshot, Status, Task, TunnelFilters, UpdateInfo } from './types'

const state = ref<'loading' | 'setup' | 'login' | 'ready' | 'offline'>('loading')
const page = ref('overview'), mobileNav = ref(false), busy = ref(false), connected = ref(false), showToken = ref(false)
const polling = ref(false)
const refreshKey = ref(0)
const auth = reactive({ token: '', tokenConfirm: '' })
const tokenChange = reactive({ oldToken: '', newToken: '', newTokenConfirm: '' })
const authError = ref(''), updateError = ref('')
const config = ref<Config>(), status = ref<Status>(), binary = ref<BinaryStatus>()
const panelChecks = createPanelReleaseCheck({
  request: async (version, signal) => {
    const [info, current] = await Promise.all([
      api<PanelReleaseInfo>(`panel-update${version ? `?version=${encodeURIComponent(version)}` : ''}`, 'GET', undefined, undefined, signal),
      api<Status>('status', 'GET', undefined, undefined, signal),
    ])
    return { info, status: current }
  },
  onStatus: current => { status.value = current },
})
const panelLatest = panelChecks.latest
watch([state, () => status.value?.instanceId, () => status.value?.version, () => config.value?.update.channel, () => config.value?.update.checkIntervalHours], () => {
  const ready = state.value === 'ready' && !!status.value?.version
  panelChecks.configure(ready ? { instanceId: status.value?.instanceId || '', version: status.value!.version, channel: config.value?.update.channel || 'auto', intervalHours: config.value?.update.checkIntervalHours || 24 } : undefined)
  panelChecks.setEnabled(ready && document.visibilityState === 'visible')
  if (ready) panelChecks.refresh(false, '')
})
const cloudflare = ref<AuthorizationStatus>(), tunnelSnapshot = ref<RemoteSnapshot>()
const accountProfiles = ref<AccountProfile[]>([])
const tasks = ref<Task[]>([]), update = ref<UpdateInfo>(), sources = ref<{ id: string; name: string }[]>([])
const tunnelFilters = reactive<TunnelFilters>({ query: '', remote: 'all', local: 'all' })
const tunnelsView = ref<InstanceType<typeof TunnelsView>>()
const selectedVersion = ref(''), selectedSource = ref('direct')
const installOpen = ref(false), restartRunning = ref(true), confirmStopped = ref(false)
const binarySyncPending = ref(false), binarySyncError = ref(''), checkFailed = ref(false)
const nav = [{ id: 'overview', name: '概览', icon: LayoutDashboard }, { id: 'tunnels', name: '隧道管理', icon: Network }, { id: 'dns', name: 'DNS 管理', icon: Globe }, { id: 'applications', name: '应用管理', icon: Boxes }, { id: 'backups', name: '备份管理', icon: Archive }, { id: 'cloudflare', name: 'Cloudflare 授权', icon: Cloud }, { id: 'cloudflared', name: 'cloudflared', icon: CloudDownload }, { id: 'logs', name: '日志', icon: FileText }, { id: 'panel-update', name: '面板更新', icon: RefreshCw }, { id: 'settings', name: '设置', icon: Settings }, { id: 'account', name: '管理认证', icon: ShieldCheck }]
const title = computed(() => nav.find(item => item.id === page.value)?.name || '概览')
const running = computed(() => tasks.value.filter(task => ['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)))
const backupBusy = computed(() => running.value.some(task => task.kind.startsWith('backup.')))
const binaryBusy = computed(() => backupBusy.value || running.value.some(task => task.targetId === 'cloudflared'))
const packageManaged = computed(() => binary.value?.installMethod === 'pkg')
const binaryModeLabel = computed(() => binary.value?.binaryMode === 'external' ? '外部只读' : packageManaged.value ? 'Termux pkg' : '面板托管')
const canInstall = computed(() => Boolean(!checkFailed.value && !binarySyncPending.value && !binarySyncError.value && !updateError.value && update.value?.available && update.value.installable && !update.value.stale && !update.value.error && binary.value?.binaryMode === 'managed' && update.value.current === binary.value.currentVersion))
const binaryMaintenance = computed(() => backupBusy.value || running.value.some(task => task.kind === 'cloudflared.install' && !task.canCancel))
const canRestoreBackup = computed(() => !!tunnelSnapshot.value && !tunnelSnapshot.value.items.some(item => item.ownership === 'managed' && (item.autoStart || ['running', 'starting', 'stopping', 'backoff', 'unknown'].includes(item.localRuntimeState))))
const runningTunnels = computed(() => tunnelSnapshot.value?.items.filter(item => ['running', 'starting', 'backoff', 'stopping'].includes(item.localRuntimeState)).length || 0)
const locallyRunning = computed(() => tunnelSnapshot.value?.items.filter(item => item.ownership === 'managed' && item.localRuntimeState === 'running').length || 0)
const knownRemoteTunnels = computed(() => tunnelSnapshot.value?.items.filter(item => item.remoteState !== 'unknown') || [])
const remoteConnections = computed(() => knownRemoteTunnels.value.reduce((total, item) => total + item.connections, 0))
const remoteStatsKnown = computed(() => !!tunnelSnapshot.value?.checkedAt && !tunnelSnapshot.value.checkedAt.startsWith('0001'))
const anyAccountAuthorized = computed(() => accountProfiles.value.some(account => account.state === 'authorized'))
const accountBusy = computed(() => backupBusy.value || running.value.some(task => ['cloudflare.login', 'cloudflare.import', 'cloudflare.clear', 'cloudflare.refresh', 'cloudflare.dns', 'cloudflare.dns-token.set', 'cloudflare.dns-token.clear', 'cloudflare.zones.refresh', 'cloudflare.records.refresh', 'tunnel.create', 'tunnel.create.recover', 'tunnel.configure', 'tunnel.ingress.validate', 'tunnel.ingress.import.preview', 'tunnel.delete', 'tunnel.cleanup', 'tunnel.dns', 'tunnel.credentials', 'tunnel.migrate'].includes(task.kind)))
const remoteRequestPending = ref(false)
const remoteRefreshing = computed(() => remoteRequestPending.value || running.value.some(task => task.kind === 'cloudflare.refresh'))
const remoteNotice = computed(() => remoteRefreshing.value ? '正在刷新远端状态' : tunnelSnapshot.value?.error ? '远端状态暂未更新，显示上次结果' : cloudflare.value?.certificatePresent ? '等待刷新远端状态' : '授权后读取远端状态')
const createBlocked = computed(() => busy.value || binaryBusy.value || accountBusy.value || !binary.value?.usable || !anyAccountAuthorized.value)
const authorizationLabels: Record<string, string> = { missing: '未授权', invalid: '证书无效', unverified: '待验证', authorized: '已授权', unknown: '状态未知' }
let events: EventSource | undefined
let retryKey = '', retryParams = ''
let versionRequest = 0
let binaryEpoch = 0, binaryRequestEpoch = 0
let binaryRequest: Promise<BinaryStatus> | undefined, binaryAbort: AbortController | undefined, binarySyncRequest: Promise<void> | undefined
let liveEpoch = 0, sessionEpoch = 0, lastSnapshotAt = 0, syncTimer: ReturnType<typeof setInterval> | undefined
let liveRequest: Promise<void> | undefined
let liveAbort: AbortController | undefined
let remoteAbort: AbortController | undefined, nextRemoteRefreshAt = 0
const taskFeedback = createTaskFeedbackTracker()
function showTaskFeedback(feedback: { message: string; kind: 'status' | 'alert' } | undefined) {
  if (feedback?.kind === 'alert') reportError(feedback.message)
  else if (feedback) notify(feedback.message)
}
watch(tasks, (next, previous) => {
  if (binary.value && next.some(task => task.kind === 'cloudflared.install' && previous.find(item => item.taskId === task.taskId)?.state !== task.state)) {
    binaryEpoch++; checkFailed.value = true; invalidateBinaryCandidate()
    binarySyncPending.value = !binaryBusy.value; binarySyncError.value = ''
    syncBinary()
  }
  taskFeedback.observe(next, state.value === 'ready').forEach(showTaskFeedback)
})
watch(selectedVersion, () => { versionRequest++; update.value = undefined; updateError.value = ''; installOpen.value = false }, { flush: 'sync' })
function invalidateBinaryCandidate() {
  versionRequest++; update.value = undefined; updateError.value = ''; installOpen.value = false
}
watch([() => binary.value?.currentVersion, () => binary.value?.binaryMode, () => binary.value?.usable, () => binary.value?.installMethod], invalidateBinaryCandidate, { flush: 'sync' })

function restorePage() { const p = location.pathname.replace(/^\/+|\/+$/g, ''); if (nav.some(item => item.id === p)) page.value = p }
watch(page, value => { mobileNav.value = false; if (state.value === 'ready' && location.pathname !== `/${value}`) history.pushState(null, '', `/${value}`) })
function stopSync() { liveEpoch++; sessionEpoch++; invalidateBinaryCandidate(); events?.close(); events = undefined; connected.value = false; polling.value = false; clearInterval(syncTimer); syncTimer = undefined; liveAbort?.abort(); liveAbort = undefined; liveRequest = undefined; binaryAbort?.abort(); binaryAbort = undefined; binaryRequest = undefined; binarySyncRequest = undefined; remoteAbort?.abort(); remoteAbort = undefined; remoteRequestPending.value = false; nextRemoteRefreshAt = 0 }
function unauthorized() { stopSync(); taskFeedback.reset(); state.value = 'login'; setCSRF(''); config.value = undefined; tasks.value = []; cloudflare.value = undefined; tunnelSnapshot.value = undefined; accountProfiles.value = []; Object.assign(tunnelFilters, { query: '', remote: 'all', local: 'all' }) }
async function createTunnel() {
  if (createBlocked.value) return
  page.value = 'tunnels'
  await nextTick()
  tunnelsView.value?.openCreate()
}
async function refresh() {
  const epoch = sessionEpoch, generation = binaryEpoch
  await Promise.all([
    refreshLive(),
    Promise.all([api<Status>('status'), api<Config>('config'), readBinary(), api<{ items: { id: string; name: string }[] }>('update/sources')]).then(([s, c, b, src]) => {
      if (epoch !== sessionEpoch) return
      status.value = s; config.value = c; sources.value = src.items
      if (generation === binaryEpoch) { binary.value = b; binarySyncPending.value = false; binarySyncError.value = '' }
    })
  ])
}
function readBinary(): Promise<BinaryStatus> {
  const epoch = sessionEpoch, generation = binaryEpoch
  if (binaryRequest) {
    if (binaryRequestEpoch === generation) return binaryRequest
    // Finish the older read before requesting a post-install version.
    return binaryRequest.catch(() => undefined).then(() => {
      if (epoch !== sessionEpoch) throw new DOMException('Session changed', 'AbortError')
      return readBinary()
    })
  }
  const controller = new AbortController(), timeout = setTimeout(() => controller.abort(), 10000)
  binaryAbort = controller; binaryRequestEpoch = generation
  const request = api<BinaryStatus>('cloudflared/status', 'GET', undefined, undefined, controller.signal).finally(() => {
    clearTimeout(timeout)
    if (binaryRequest === request) { binaryRequest = undefined; binaryAbort = undefined }
  })
  binaryRequest = request
  return request
}
function syncBinary() {
  if (!binarySyncPending.value || binaryBusy.value || state.value !== 'ready' || binarySyncRequest) return
  const epoch = sessionEpoch, generation = binaryEpoch
  const request = readBinary().then(result => {
    if (epoch !== sessionEpoch || generation !== binaryEpoch) return
    binary.value = result; binarySyncPending.value = false; binarySyncError.value = ''
  }).catch(() => {
    if (epoch === sessionEpoch && generation === binaryEpoch) binarySyncError.value = '本地版本暂不可用，正在重新检测'
  }).finally(() => { if (binarySyncRequest === request) binarySyncRequest = undefined })
  binarySyncRequest = request
}
function refreshLive(): Promise<void> {
  if (liveRequest) return liveRequest
  const epoch = liveEpoch
  const controller = new AbortController(), timeout = setTimeout(() => controller.abort(), 10000)
  liveAbort = controller
  const request = Promise.all([api<{ items: Task[] }>('tasks', 'GET', undefined, undefined, controller.signal), api<AuthorizationStatus>('cloudflare/status', 'GET', undefined, undefined, controller.signal), api<RemoteSnapshot>('tunnels', 'GET', undefined, undefined, controller.signal), api<{ items: AccountProfile[] }>('cloudflare/accounts', 'GET', undefined, undefined, controller.signal)]).then(([t, cf, tunnels, accounts]) => {
    // A newer event or logout must not be overwritten by a delayed HTTP response.
    if (epoch !== liveEpoch) return
    tasks.value = t.items; cloudflare.value = cf; tunnelSnapshot.value = tunnels; accountProfiles.value = accounts.items
    polling.value = !connected.value
    syncBinary()
  }).finally(() => { clearTimeout(timeout); if (liveRequest === request) { liveRequest = undefined; liveAbort = undefined } })
  liveRequest = request
  return request
}
function syncVisible() {
  const visible = state.value === 'ready' && document.visibilityState === 'visible'
  panelChecks.setEnabled(visible)
  if (visible) { refreshLive().catch(() => {}); refreshRemoteWhenNeeded(); panelChecks.refresh(false, '') }
}
function acceptTask(task?: Task, acceptedMessage?: string) {
  if (task) {
    const current = tasks.value.find(item => item.taskId === task.taskId)
    const latest = current && !activeTaskStates.includes(current.state) ? current : task
    tasks.value = current ? tasks.value.map(item => item.taskId === task.taskId ? latest : item) : [latest, ...tasks.value]
    if (acceptedMessage && !isQuietTask(latest) && activeTaskStates.includes(latest.state)) notify(acceptedMessage)
    showTaskFeedback(taskFeedback.accept(latest))
  } else if (acceptedMessage) notify(acceptedMessage)
}
function taskChanged(task?: Task, acceptedMessage?: string) {
  if (state.value !== 'ready') return
  acceptTask(task, acceptedMessage)
  refresh().catch(reason => { if (!task || !isQuietTask(task)) reportError(reason) })
}
async function refreshRemoteWhenNeeded() {
  if (state.value !== 'ready' || !events || document.visibilityState !== 'visible' || !['overview', 'tunnels', 'cloudflare'].includes(page.value) ||
      !tunnelSnapshot.value?.stale || !cloudflare.value?.certificatePresent || cloudflare.value.state === 'invalid' || !binary.value?.usable ||
      busy.value || accountBusy.value || binaryBusy.value || remoteRequestPending.value || Date.now() < nextRemoteRefreshAt) return
  const epoch = sessionEpoch, controller = new AbortController()
  remoteAbort = controller; remoteRequestPending.value = true; nextRemoteRefreshAt = Date.now() + 60000
  const timeout = setTimeout(() => controller.abort(), 10000)
  try {
    const result = await api<{ task?: Task; retryAfterSeconds: number }>('tunnels/refresh/automatic', 'POST', undefined, undefined, controller.signal)
    if (epoch !== sessionEpoch) return
    nextRemoteRefreshAt = Date.now() + Math.max(10, Math.min(300, result.retryAfterSeconds || 60)) * 1000
    if (result.task) acceptTask(result.task)
  } catch { /* Retry silently; the task log and cached snapshot retain remote errors. */ }
  finally { clearTimeout(timeout); if (remoteAbort === controller) { remoteAbort = undefined; remoteRequestPending.value = false } }
}
watch([state, page, tunnelSnapshot, cloudflare, () => binary.value?.usable, accountBusy, binaryBusy], refreshRemoteWhenNeeded)
async function initialize() {
  taskFeedback.reset(); state.value = 'loading'; authError.value = ''
  try {
    const info = await api<{ setupRequired: boolean }>('auth/state')
    if (info.setupRequired) { state.value = 'setup'; return }
    try { const session = await api<{ csrf: string }>('auth/session'); setCSRF(session.csrf); await refresh(); state.value = 'ready' }
    catch (e) { if (e instanceof ApiError && e.status === 401) state.value = 'login'; else throw e }
  } catch (e) { authError.value = presentError(e); state.value = 'offline' }
}
function validToken(token: string) { return Array.from(token).length >= 8 && new TextEncoder().encode(token).length <= 128 }
function generateToken() { auth.token = Array.from(crypto.getRandomValues(new Uint8Array(32)), b => b.toString(16).padStart(2, '0')).join(''); auth.tokenConfirm = auth.token; showToken.value = true }
async function submitAuth() {
  busy.value = true; authError.value = ''
  try {
    if (state.value === 'setup' && (!validToken(auth.token) || auth.token !== auth.tokenConfirm)) throw new Error('Token 至少 8 个字符、最多 128 字节，且两次输入一致')
    const session = await api<{ csrf: string }>(state.value === 'setup' ? 'auth/setup' : 'auth/login', 'POST', state.value === 'setup' ? auth : { token: auth.token })
    setCSRF(session.csrf); Object.assign(auth, { token: '', tokenConfirm: '' }); await refresh(); state.value = 'ready'
  } catch (e) { authError.value = presentError(e) } finally { busy.value = false }
}
async function logout() { try { await api('auth/logout', 'POST'); unauthorized() } catch (e) { reportError(e) } }
async function refreshPage() {
  if (busy.value) return
  busy.value = true
  try { await refresh(); refreshKey.value++; notify('刷新成功') } catch (e) { reportError(e) } finally { busy.value = false }
}
async function changeToken() {
  busy.value = true
  try { if (!validToken(tokenChange.newToken) || tokenChange.newToken !== tokenChange.newTokenConfirm) throw new Error('新 Token 不符合长度要求或两次输入不一致'); await api('auth/token', 'PUT', tokenChange); Object.assign(tokenChange, { oldToken: '', newToken: '', newTokenConfirm: '' }); unauthorized(); notify('Token 已修改，请重新登录') } catch (e) { reportError(e) } finally { busy.value = false }
}
function settingsChanged(next: Config) {
  config.value = next
  api<Status>('status').then(value => { status.value = value }).catch(reportError)
}
async function checkUpdate() {
  if (busy.value || binaryBusy.value || binarySyncPending.value) return
  const request = ++versionRequest, epoch = sessionEpoch
  busy.value = true; updateError.value = ''; update.value = undefined; checkFailed.value = true
  try {
    const result = await api<UpdateInfo>(`cloudflared/update${selectedVersion.value ? `?version=${encodeURIComponent(selectedVersion.value)}` : ''}`)
    if (request !== versionRequest || epoch !== sessionEpoch) return
    binaryEpoch++
    const current = await readBinary()
    if (request !== versionRequest || epoch !== sessionEpoch) return
    binary.value = current; update.value = result; checkFailed.value = false
  } catch (e) { if (request === versionRequest && epoch === sessionEpoch) updateError.value = e instanceof Error ? e.message : String(e) } finally { busy.value = false }
}
async function install() {
  if (busy.value || binaryBusy.value || !canInstall.value || (!restartRunning.value && !confirmStopped.value)) return
  busy.value = true; updateError.value = ''
  const body = { version: packageManaged.value ? '' : update.value?.latest || selectedVersion.value, ...(packageManaged.value ? { packageVersion: update.value?.packageVersion } : {}), source: packageManaged.value ? 'direct' : selectedSource.value, restartRunning: restartRunning.value, confirmStopped: confirmStopped.value }, fingerprint = JSON.stringify(body)
  if (!retryKey || retryParams !== fingerprint) { retryKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join(''); retryParams = fingerprint }
  try { const task = await api<Task>('cloudflared/install', 'POST', body, retryKey); retryKey = ''; installOpen.value = false; taskChanged(task, '安装任务已创建') } catch (e) { updateError.value = e instanceof Error ? e.message : String(e) } finally { busy.value = false }
}
function connectEvents() {
  stopSync(); lastSnapshotAt = Date.now(); const source = new EventSource('/api/events'); events = source
  source.addEventListener('snapshot', e => {
    if (events !== source) return
    const data = JSON.parse((e as MessageEvent).data); liveEpoch++; lastSnapshotAt = Date.now(); tasks.value = data.tasks; cloudflare.value = data.cloudflare; tunnelSnapshot.value = data.tunnels; if (Array.isArray(data.accounts)) accountProfiles.value = data.accounts; connected.value = true; polling.value = false
    if (!selectedVersion.value && data.update?.latest) update.value = data.update
    syncBinary()
  })
  source.onerror = () => { if (events !== source) return; connected.value = false; refreshLive().catch(() => {}); api('auth/session').catch(e => { if (e instanceof ApiError && e.status === 401) unauthorized() }) }
  syncTimer = setInterval(() => {
    refreshRemoteWhenNeeded()
    if (document.visibilityState === 'visible') {
      panelChecks.refresh(false, '')
      if (page.value === 'panel-update' && panelChecks.selection.value) panelChecks.refresh()
    }
    if (document.visibilityState !== 'visible' || Date.now() - lastSnapshotAt < 3000) return
    connected.value = false
    refreshLive().catch(() => {})
  }, 2000)
  syncBinary()
}
watch(state, value => { if (value === 'ready') connectEvents(); else stopSync() })
onMounted(() => { restorePage(); window.addEventListener('popstate', restorePage); window.addEventListener('cfpanel-unauthorized', unauthorized); document.addEventListener('visibilitychange', syncVisible); initialize() })
onUnmounted(() => { stopSync(); panelChecks.setEnabled(false); window.removeEventListener('popstate', restorePage); window.removeEventListener('cfpanel-unauthorized', unauthorized); document.removeEventListener('visibilitychange', syncVisible) })
</script>

<template>
  <ToastHost/>
  <a class="skip" href="#main">跳到内容</a>
  <main v-if="state !== 'ready'" id="main" class="auth-page">
    <section class="auth-form">
      <div class="brand"><CloudDownload :size="28"/><strong>CFPanel</strong></div>
      <template v-if="state === 'loading'"><h1>正在连接</h1><div class="skeleton"></div></template>
      <template v-else-if="state === 'offline'"><h1>连接失败</h1><p class="error">{{ authError }}</p><button class="primary" @click="initialize"><RefreshCw :size="18"/>重新连接</button></template>
      <template v-else>
        <div class="eyebrow"><KeyRound :size="16"/>{{ state === 'setup' ? '首次配置' : '管理认证' }}</div>
        <h1>{{ state === 'setup' ? '设置管理 Token' : '登录 CFPanel' }}</h1>
        <form class="form-stack" @submit.prevent="submitAuth">
          <label>Token<span class="input-action"><input v-model="auth.token" :type="showToken ? 'text' : 'password'" required :autocomplete="state === 'setup' ? 'new-password' : 'current-password'" aria-label="Token"/><button class="icon-button quiet" type="button" :title="showToken ? '隐藏 Token' : '显示 Token'" @click="showToken = !showToken"><EyeOff v-if="showToken" :size="18"/><Eye v-else :size="18"/></button></span></label>
          <label v-if="state === 'setup'">确认 Token<input v-model="auth.tokenConfirm" :type="showToken ? 'text' : 'password'" required autocomplete="new-password" aria-label="确认 Token"/></label>
          <button v-if="state === 'setup'" class="quiet" type="button" @click="generateToken"><RefreshCw :size="16"/>生成随机 Token</button>
          <p v-if="authError" class="error" role="alert">{{ authError }}</p>
          <button class="primary" :disabled="busy">{{ busy ? '正在处理' : state === 'setup' ? '保存并进入' : '登录' }}<ArrowRight :size="18"/></button>
        </form>
      </template>
    </section>
  </main>
  <div v-else class="shell">
    <div v-if="mobileNav" class="nav-scrim" @click="mobileNav = false"></div>
    <aside class="sidebar" :class="{ open: mobileNav }">
      <div class="brand"><CloudDownload :size="25"/><strong>CFPanel</strong><button class="icon-button quiet mobile-only" title="关闭导航" @click="mobileNav = false"><X :size="20"/></button></div>
      <nav aria-label="主导航"><button v-for="item in nav" :key="item.id" :class="{ selected: page === item.id }" :aria-current="page === item.id ? 'page' : undefined" @click="page = item.id"><component :is="item.icon" :size="19"/>{{ item.name }}</button></nav>
      <div class="sidebar-bottom"><div class="meta">{{ status?.version }}</div><button class="quiet" @click="logout"><LogOut :size="17"/>退出登录</button></div>
    </aside>
    <div class="workspace">
      <header class="topbar"><div class="row"><button class="icon-button quiet mobile-only" title="打开导航" @click="mobileNav = true"><Menu :size="21"/></button><strong>CFPanel</strong></div><div class="row"><span class="connection" :class="{ connected: connected || polling }">{{ connected ? '已连接' : polling ? '轮询同步' : '重新连接中' }}</span><span class="mono">:{{ status?.port }}</span><button class="icon-button quiet" title="刷新" :disabled="busy" @click="refreshPage"><RefreshCw :size="18"/></button></div></header>
      <main id="main" class="content" tabindex="-1">
        <div v-if="panelLatest?.available && panelLatest.latest && page !== 'panel-update'" class="update-notice" role="status"><span><ArrowUpCircle :size="18"/>CFPanel {{ panelLatest.latest }} 可更新</span><button class="quiet" @click="page = 'panel-update'; panelChecks.select('')">前往面板更新<ArrowRight :size="17"/></button></div>
        <div class="page-heading section-title"><h1>{{ title }}</h1><button v-if="page === 'overview'" class="primary" :disabled="createBlocked" @click="createTunnel"><Plus :size="18"/>创建隧道</button></div>
        <template v-if="page === 'overview'">
          <div class="summary"><div><span>cloudflared</span><strong>{{ binary?.usable ? binary.currentVersion : binary?.installed ? '不可运行' : '未安装' }}</strong></div><div><span>Cloudflare</span><strong>{{ authorizationLabels[cloudflare?.state || 'missing'] }}</strong></div><div><span>本机运行</span><strong>{{ locallyRunning }}</strong></div><div><span>远端隧道</span><strong>{{ remoteStatsKnown ? knownRemoteTunnels.length : '未知' }}</strong></div><div><span>远端连接</span><strong>{{ remoteStatsKnown ? remoteConnections : '未知' }}</strong></div><div><span>进行中任务</span><strong>{{ running.length }}</strong></div></div>
          <p v-if="tunnelSnapshot?.stale" class="notice" role="status">{{ remoteNotice }}</p>
          <section class="section"><div class="section-title"><h2>运行环境</h2><button class="quiet" @click="page = 'cloudflared'"><CloudDownload :size="17"/>cloudflared</button></div><dl class="details"><div><dt>平台</dt><dd>{{ binary?.platform }}</dd></div><div><dt>二进制模式</dt><dd>{{ binaryModeLabel }}</dd></div><div><dt>数据目录</dt><dd class="mono">{{ status?.dataDir }}</dd></div><div><dt>启动时间</dt><dd>{{ status?.startedAt ? new Date(status.startedAt).toLocaleString() : '' }}</dd></div></dl><p v-if="binary?.error" class="error">{{ binary.error }}</p></section>
          <div class="form-actions"><button class="quiet" @click="page = 'logs'"><FileText :size="18"/>查看日志<ArrowRight :size="16"/></button></div>
        </template>
        <CloudflareView v-if="page === 'cloudflare'" :status="cloudflare" :accounts="accountProfiles" :usable="!!binary?.usable" :tasks="tasks" :maintenance="binaryBusy" @changed="taskChanged" @navigate-dns="page = 'dns'"/>
        <DNSView v-if="page === 'dns'" :accounts="accountProfiles" :tasks="tasks" :maintenance="accountBusy || binaryBusy" @changed="taskChanged" @navigate-cloudflare="page = 'cloudflare'"/>
        <ApplicationsView v-if="page === 'applications'" :tasks="tasks" :refresh-key="refreshKey" :maintenance="backupBusy || running.some(task => task.kind.startsWith('cloudflare.api-token.'))" @changed="taskChanged"/>
        <TunnelsView v-if="page === 'tunnels'" ref="tunnelsView" :snapshot="tunnelSnapshot" :accounts="accountProfiles" :remote-notice="remoteNotice" :tasks="tasks" :filters="tunnelFilters" :account-busy="accountBusy || binaryBusy" :usable="!!binary?.usable" :authorized="anyAccountAuthorized" :maintenance="binaryMaintenance" :can-refresh="accountProfiles.some(account => account.certificatePresent) && !!binary?.usable && !accountBusy && !binaryBusy" :defaults="config?.tunnelDefaults" :default-auto-start="config?.runtime.autoStartDefault" :runtime-mode="config?.runtime.mode" @filters-changed="Object.assign(tunnelFilters, $event)" @changed="taskChanged"/>
        <BackupsView v-if="page === 'backups'" :tasks="tasks" :maintenance="busy || (!!running.length && !backupBusy)" :can-restore="canRestoreBackup" @changed="taskChanged"/>
        <LogsView v-if="page === 'logs'" :tasks="tasks" :refresh-key="refreshKey" @changed="taskChanged"/>
        <PanelUpdateView v-if="page === 'panel-update'" :checks="panelChecks" :current-version="status?.version || ''" :platform="binary?.platform || ''" :channel="config?.update.channel || 'auto'"/>
        <template v-if="page === 'cloudflared'">
          <section class="section"><div class="section-title"><h2>本地二进制</h2><span class="badge" :class="!binarySyncPending && binary?.usable ? 'succeeded' : 'interrupted'">{{ binarySyncPending ? '状态待同步' : binary?.usable ? '可运行' : binary?.installed ? '不可运行' : '未安装' }}</span></div><dl class="details"><div><dt>当前版本</dt><dd>{{ binary?.currentVersion || '未检测到' }}</dd></div><div><dt>平台</dt><dd>{{ binary?.platform }}</dd></div></dl><p v-if="binary?.error" class="error">{{ binary.error }}</p><p v-if="binarySyncPending" class="notice" role="status">{{ binarySyncError || '正在重新检测本地版本' }}</p></section>
          <section class="section"><div class="tool-frame">
            <div class="section-title"><h2>{{ packageManaged ? 'Termux 软件包' : '官方版本' }}</h2><button class="quiet" :disabled="busy || binaryBusy || binarySyncPending" @click="checkUpdate"><RefreshCw :size="17"/>检查更新</button></div>
            <dl v-if="packageManaged" class="details"><div><dt>安装方式</dt><dd class="mono">pkg install cloudflared</dd></div><div><dt>更新来源</dt><dd>Termux 软件源</dd></div></dl>
            <DownloadPicker v-else target="cloudflared" v-model:version="selectedVersion" v-model:source="selectedSource" :sources="sources" latest-label="最新稳定版" :disabled="busy || binaryBusy || binarySyncPending"/>
            <dl v-if="update" class="details"><div><dt>目标版本</dt><dd>{{ update.packageVersion || update.latest }}</dd></div><div><dt>检查时间</dt><dd>{{ new Date(update.checkedAt).toLocaleString() }}<span v-if="update.stale" class="badge interrupted">已过期</span></dd></div></dl>
            <p v-if="update?.reason" class="notice">{{ update.reason }}</p><p v-if="updateError || update?.error" class="error" role="alert">{{ updateError || update?.error }}</p>
            <p v-if="update && !update.available && !update.reason && !update.stale && !update.error" class="notice">{{ selectedVersion ? '当前版本不低于所选版本' : '当前版本已是最新' }}</p>
            <div class="form-actions"><button class="primary" :disabled="busy || binaryBusy || !canInstall" @click="restartRunning = true; confirmStopped = false; installOpen = true"><CloudDownload :size="18"/>{{ binary?.installed ? '更新 cloudflared' : packageManaged ? '安装 cloudflared' : '下载 cloudflared' }}</button></div>
          </div></section>
        </template>
        <SettingsView v-if="page === 'settings' && config" :config="config" :status="status" :platform="binary?.platform || ''" :maintenance="busy || binaryBusy || accountBusy" :managed-tunnels="!!tunnelSnapshot?.items.some(item => item.ownership === 'managed')" @changed="settingsChanged"/>
        <form v-if="page === 'account'" @submit.prevent="changeToken"><section class="section"><div class="tool-frame"><h2>修改管理 Token</h2><div class="form-stack narrow"><label>当前 Token<input v-model="tokenChange.oldToken" type="password" autocomplete="current-password" required/></label><label>新 Token<input v-model="tokenChange.newToken" type="password" autocomplete="new-password" required/></label><label>确认新 Token<input v-model="tokenChange.newTokenConfirm" type="password" autocomplete="new-password" required/></label><button class="primary" :disabled="busy"><ShieldCheck :size="18"/>保存并重新登录</button></div></div></section></form>
      </main>
    </div>
  </div>
  <EditorDialog v-if="installOpen && state === 'ready'" title="安装 cloudflared" :busy="busy" @close="installOpen = false">
    <form class="form-stack" @submit.prevent="install">
      <dl class="details"><div><dt>目标版本</dt><dd>{{ update?.packageVersion || update?.latest }}</dd></div><div><dt>{{ packageManaged ? '软件源' : '下载源' }}</dt><dd>{{ packageManaged ? 'Termux pkg' : sources.find(source => source.id === selectedSource)?.name }}</dd></div><div><dt>本机运行隧道</dt><dd>{{ runningTunnels }}</dd></div></dl>
      <p v-if="runningTunnels" class="notice">替换期间，本机运行隧道将短暂断开。</p>
      <p v-if="packageManaged" class="notice">软件包更新不支持自动降级；安装失败且程序不可用时，需要在 Termux 中修复。</p>
      <label class="check-label"><input v-model="restartRunning" type="checkbox"/>更新后恢复原运行隧道</label>
      <label v-if="!restartRunning" class="check-label"><input v-model="confirmStopped" type="checkbox"/>确认原运行隧道在更新后保持停止</label>
      <p v-if="updateError" class="error" role="alert">{{ updateError }}</p>
      <div class="form-actions"><button class="primary" :disabled="busy || binaryBusy || !canInstall || (!restartRunning && !confirmStopped)"><CloudDownload :size="18"/>确认安装</button></div>
    </form>
  </EditorDialog>
</template>
