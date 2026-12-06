<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ArrowUpCircle, CloudDownload, RefreshCw } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import EditorDialog from './EditorDialog.vue'
import DownloadPicker from './DownloadPicker.vue'
import { pollRestart } from '../restartPolling'

type UpdateInfo = { current: string; latest?: string; target: string; available: boolean; installable: boolean; reason?: string; error?: string; stale: boolean; checkedAt: string; url?: string }
type UpdateState = { taskId?: string; id?: string; phase: string; version?: string; error?: string; startedAt?: string; changedAt?: string; bytes?: number; total?: number }
type Source = { id: string; name: string }
const props = defineProps<{ currentVersion: string; platform: string; channel: string }>()
const observedVersion = ref(props.currentVersion)
watch(() => props.currentVersion, version => { if (version !== observedVersion.value) { observedVersion.value = version; invalidateCandidate() } })
const info = ref<UpdateInfo>(), state = ref<UpdateState>({ phase: 'idle' }), sources = ref<Source[]>([]), releases = ref<{ tag_name: string; html_url?: string; body?: string; published_at?: string }[]>([])
const selectedVersion = ref(''), selectedSource = ref('direct'), error = ref(''), busy = ref(false), dialogOpen = ref(false), acknowledged = ref(false)
let timer: ReturnType<typeof setInterval> | undefined
let checkRequest = 0
let disposed = false, stateEpoch = 0, lastStateAt = 0, versionSyncNeeded = true
let stateRequest: Promise<void> | undefined, stateAbort: AbortController | undefined
let completion: UpdateState | undefined
const requests = new Set<AbortController>()
const stateReady = ref(false), syncError = ref('')
const reconnecting = ref(false), restartError = ref('')
let restartID = '', stopRestartPolling: (() => void) | undefined
watch([selectedVersion, () => props.channel], () => { checkRequest++; info.value = undefined; error.value = ''; dialogOpen.value = false; acknowledged.value = false }, { flush: 'sync' })
const channelLabels: Record<string, string> = { auto: '自动', stable: '稳定版', prerelease: '预发布版' }
const latestLabel = computed(() => props.channel === 'stable' ? '最新稳定版' : props.channel === 'prerelease' ? '最新预发布版' : '当前渠道最新版本')
const selectedRelease = computed(() => releases.value.find(release => release.tag_name === selectedVersion.value) || (!selectedVersion.value ? releases.value[0] : undefined))
const active = computed(() => ['downloading', 'verifying', 'restarting', 'rollback'].includes(state.value.phase))
const canInstall = computed(() => stateReady.value && !syncError.value && !restartError.value && !reconnecting.value && !active.value && !!info.value?.available && !!info.value?.installable && !info.value.stale && !info.value.error && info.value.current === observedVersion.value)
const downloadBytes = computed(() => Math.max(0, state.value.bytes || 0))
const downloadTotal = computed(() => Math.max(0, state.value.total || 0))
const downloadPercent = computed(() => Math.min(100, Math.floor(downloadBytes.value / downloadTotal.value * 100)))
const phaseLabels: Record<string, string> = { idle: '空闲', downloading: '下载更新包', verifying: '校验更新包', restarting: '正在重启并恢复隧道', rollback: '正在回滚', succeeded: '更新完成', failed: '更新失败', interrupted: '更新中断', rolled_back: '已回滚' }

function invalidateCandidate() {
  checkRequest++
  info.value = undefined
  dialogOpen.value = false; acknowledged.value = false
}
async function request<T>(path: string, method = 'GET', body?: unknown, controller = new AbortController()): Promise<T> {
  requests.add(controller)
  const timeout = setTimeout(() => controller.abort(), 10000)
  try { return await api<T>(path, method, body, undefined, controller.signal) }
  finally { clearTimeout(timeout); requests.delete(controller) }
}
async function load() {
  busy.value = true; error.value = ''
  try {
    const s = await request<{ items: Source[] }>('panel-update/sources')
    if (!disposed) sources.value = s.items
  } catch (e) { if (!disposed) error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
async function check() {
  const generation = ++checkRequest
  busy.value = true; error.value = ''; info.value = undefined
  try {
    const [result, current] = await Promise.all([request<UpdateInfo>(`panel-update${selectedVersion.value ? `?version=${encodeURIComponent(selectedVersion.value)}` : ''}`), request<{ version: string }>('status')])
    if (generation === checkRequest && !disposed) { info.value = result; observedVersion.value = current.version }
  }
  catch (e) { if (generation === checkRequest && !disposed) error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
async function install() {
  if (busy.value || !canInstall.value || !acknowledged.value) return
  busy.value = true; error.value = ''
  stateEpoch++; stateAbort?.abort()
  try {
    const current = await request<UpdateState>('panel-update/install', 'POST', { version: info.value?.latest || selectedVersion.value, source: selectedSource.value, confirmRestart: acknowledged.value })
    if (disposed) return
    stateEpoch++; stateAbort?.abort()
    state.value = current; completion = undefined; stateReady.value = true; syncError.value = ''; invalidateCandidate()
    notify('更新已开始，CFPanel 将重启')
    if (['restarting', 'succeeded'].includes(current.phase)) beginRestartCheck(current)
  } catch (e) { if (!disposed) error.value = e instanceof Error ? e.message : String(e) }
  finally {
    busy.value = false
    await stateRequest
    if (!disposed) await refreshState()
  }
}
function refreshState(): Promise<void> {
  if (stateRequest) return stateRequest
  if (disposed || reconnecting.value || restartError.value) return Promise.resolve()
  const epoch = stateEpoch, controller = new AbortController()
  stateAbort = controller
  const pending = (async () => {
    try {
      const next = await request<UpdateState>('panel-update/state', 'GET', undefined, controller)
      if (disposed || epoch !== stateEpoch) return
      const previous = state.value, wasActive = active.value
      state.value = { ...next, phase: next.phase || 'idle' }
      const changed = previous.id !== next.id || previous.phase !== state.value.phase
      const terminal = ['succeeded', 'failed', 'interrupted', 'rolled_back'].includes(state.value.phase)
      if (changed) completion = wasActive && terminal ? state.value : undefined
      if (changed && (active.value || terminal)) { invalidateCandidate(); error.value = '' }
      if (changed && terminal) versionSyncNeeded = true
      if (state.value.phase === 'restarting' || completion?.phase === 'succeeded') {
        beginRestartCheck(state.value)
        return
      }
      if (versionSyncNeeded) {
        const current = await request<{ version: string }>('status', 'GET', undefined, controller)
        if (disposed || epoch !== stateEpoch) return
        if (current.version !== observedVersion.value) { observedVersion.value = current.version; invalidateCandidate() }
        versionSyncNeeded = false
      }
      stateReady.value = true; syncError.value = ''
      if (completion) {
        const finished = completion
        completion = undefined
        if (finished.phase === 'succeeded') notify('CFPanel 更新完成')
        else if (finished.phase === 'rolled_back') notify('CFPanel 已回滚至旧版本')
        else reportError(finished.error || 'CFPanel 更新未完成')
      }
    } catch {
      if (!disposed && epoch === stateEpoch) syncError.value = '更新状态暂不可用，正在重连'
    }
  })().finally(() => { if (stateRequest === pending) { stateRequest = undefined; stateAbort = undefined; lastStateAt = Date.now() } })
  stateRequest = pending
  return pending
}
function beginRestartCheck(current: UpdateState, retry = false) {
  const id = current.id || current.taskId, version = current.version
  if (disposed || (!retry && restartID === id)) return
  if (!id || !version) { restartError.value = '更新目标信息不完整，请重新读取更新状态'; return }
  stopRestartPolling?.(); stateEpoch++; stateAbort?.abort(); completion = undefined
  restartID = id; reconnecting.value = true; restartError.value = ''; syncError.value = ''; stateReady.value = false
  stopRestartPolling = pollRestart({
    probe: async signal => {
      const next = await api<UpdateState>('panel-update/state', 'GET', undefined, undefined, signal)
      if (disposed || signal.aborted || (next.id || next.taskId) !== id) return { state: 'waiting' }
      state.value = next
      if (['failed', 'interrupted', 'rolled_back'].includes(next.phase)) {
        return { state: 'failed', message: next.phase === 'rolled_back' ? 'CFPanel 已回滚至旧版本' : next.error || 'CFPanel 更新未完成' }
      }
      if (next.phase !== 'succeeded') return { state: 'waiting' }
      const [actual, response] = await Promise.all([
        api<{ version: string }>('status', 'GET', undefined, undefined, signal),
        fetch('/readyz', { credentials: 'same-origin', cache: 'no-store', signal }),
      ])
      if (!response.ok) return { state: 'waiting' }
      const ready = await response.json()
      if (disposed || signal.aborted || !ready.ready || actual.version !== version) return { state: 'waiting' }
      observedVersion.value = actual.version
      return { state: 'ready' }
    },
    onReady: () => { reconnecting.value = false; stateReady.value = true; notify('CFPanel 更新完成'); location.reload() },
    onTimeout: () => { reconnecting.value = false; restartError.value = '重启连接超时（10 秒），请检查后端服务后重试连接'; syncError.value = ''; reportError(restartError.value) },
    onFailed: message => { reconnecting.value = false; versionSyncNeeded = true; if (state.value.phase === 'rolled_back') notify(message); else reportError(message) },
  })
}
function syncVisible() {
  if (document.visibilityState === 'visible') refreshState()
}
function beginPolling() {
  if (timer) return
  timer = setInterval(() => {
    if (document.visibilityState === 'visible' && (active.value || Date.now() - lastStateAt >= 5000)) refreshState()
  }, 1000)
}
onMounted(() => { load(); refreshState(); beginPolling(); document.addEventListener('visibilitychange', syncVisible) })
onUnmounted(() => { disposed = true; stateEpoch++; checkRequest++; if (timer) clearInterval(timer); stopRestartPolling?.(); requests.forEach(controller => controller.abort()); document.removeEventListener('visibilitychange', syncVisible) })
</script>

<template>
  <section class="section">
    <div class="section-title"><h2>当前程序</h2><span class="badge" :class="restartError ? 'failed' : !syncError && !active && !reconnecting && state.phase === 'succeeded' ? 'succeeded' : 'interrupted'">{{ restartError ? '连接超时' : reconnecting ? '正在连接更新后的面板' : syncError ? '状态待同步' : stateReady ? phaseLabels[state.phase] || state.phase : '正在同步' }}</span></div>
    <dl class="details"><div><dt>版本</dt><dd>{{ observedVersion || '未知' }}</dd></div><div><dt>平台</dt><dd>{{ platform || info?.target || '未知' }}</dd></div><div><dt>渠道</dt><dd>{{ channelLabels[channel] || channel }}</dd></div><div v-if="state.version"><dt>更新目标</dt><dd>{{ state.version }}</dd></div></dl>
    <p v-if="state.error" class="error" role="alert">{{ state.error }}</p>
    <p v-if="syncError" class="notice" role="status">{{ syncError }}</p>
    <div v-if="state.phase === 'downloading' || downloadBytes > 0" class="download-progress panel-download-progress">
      <progress v-if="downloadTotal > 0" :value="Math.min(downloadBytes, downloadTotal)" :max="downloadTotal" aria-label="CFPanel 下载进度"></progress><progress v-else aria-label="CFPanel 下载进度"></progress>
      <span>{{ (downloadBytes / 1048576).toFixed(1) }} MiB<span v-if="downloadTotal > 0"> / {{ (downloadTotal / 1048576).toFixed(1) }} MiB · {{ downloadPercent }}%</span></span>
    </div>
    <p v-if="restartError" class="error" role="alert">{{ restartError }}</p>
    <div v-if="restartError" class="form-actions"><button @click="beginRestartCheck(state, true)"><RefreshCw :size="18"/>重试连接</button></div>
  </section>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>CFPanel 发布</h2><button class="quiet" :disabled="busy || active || reconnecting || !!restartError" @click="check"><RefreshCw :size="17"/>检查更新</button></div>
    <DownloadPicker target="panel" v-model:version="selectedVersion" v-model:source="selectedSource" :sources="sources" :latest-label="latestLabel" :disabled="busy || active || reconnecting || !!restartError" :key="channel" @releases="releases = $event"/>
    <section v-if="selectedRelease" class="release-notes" aria-live="polite"><div class="section-title"><h3>{{ selectedRelease.tag_name }} 更新说明</h3><a v-if="selectedRelease.html_url" :href="selectedRelease.html_url" target="_blank" rel="noreferrer">GitHub Release</a></div><p v-if="selectedRelease.published_at" class="meta">{{ new Date(selectedRelease.published_at).toLocaleString() }}</p><pre v-if="selectedRelease.body">{{ selectedRelease.body }}</pre><p v-else class="empty">此版本没有发布说明。</p></section>
    <dl v-if="info" class="details"><div><dt>当前版本</dt><dd>{{ info.current }}</dd></div><div><dt>最新版本</dt><dd>{{ info.latest || '无可访问发布' }}</dd></div><div><dt>检查时间</dt><dd>{{ info.checkedAt ? new Date(info.checkedAt).toLocaleString() : '未检查' }}<span v-if="info.stale" class="badge interrupted">已过期</span></dd></div><div v-if="info.url"><dt>发布页</dt><dd><a :href="info.url" target="_blank" rel="noreferrer">查看发布说明</a></dd></div></dl>
    <p v-if="info?.reason" class="notice">{{ info.reason }}</p><p v-if="info?.error || error" class="error" role="alert">{{ info?.error || error }}</p>
    <p v-if="info && !info.available && !info.reason && !info.error && !info.stale" class="notice">当前版本已是最新</p>
    <p v-if="state.phase === 'rolled_back'" class="notice">旧版本已恢复，更新前运行的 process 隧道已按快照恢复。</p>
    <div class="form-actions"><button class="primary" :disabled="busy || !canInstall" @click="acknowledged = false; dialogOpen = true"><CloudDownload :size="18"/>更新 CFPanel</button></div>
  </div></section>
  <EditorDialog v-if="dialogOpen" title="更新 CFPanel" :busy="busy" @close="dialogOpen = false">
    <form class="form-stack" @submit.prevent="install">
      <dl class="details"><div><dt>目标版本</dt><dd>{{ info?.latest || selectedVersion }}</dd></div><div><dt>下载源</dt><dd>{{ sources.find(source => source.id === selectedSource)?.name }}</dd></div></dl>
      <p class="notice">面板会短暂重启。程序将由独立 helper 替换并进行就绪检查，失败时恢复旧版本。Cloudflare 证书、Token、隧道凭据与配置会保留。</p>
      <label class="check-label"><input v-model="acknowledged" type="checkbox"/>我确认现在重启 CFPanel</label>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <div class="form-actions"><button class="primary" :disabled="busy || !canInstall || !acknowledged"><ArrowUpCircle :size="18"/>确认更新</button></div>
    </form>
  </EditorDialog>
</template>
