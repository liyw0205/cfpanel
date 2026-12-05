<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ArrowUpCircle, Check, CloudDownload, RefreshCw } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import EditorDialog from './EditorDialog.vue'
import type { SourceTest } from '../types'

type UpdateInfo = { current: string; latest?: string; target: string; available: boolean; installable: boolean; reason?: string; error?: string; stale: boolean; checkedAt: string; url?: string }
type UpdateState = { taskId?: string; id?: string; phase: string; version?: string; error?: string; startedAt?: string; changedAt?: string }
type Source = { id: string; name: string }
const props = defineProps<{ currentVersion: string; platform: string; channel: string }>()
const observedVersion = ref(props.currentVersion)
watch(() => props.currentVersion, version => { observedVersion.value = version })
const info = ref<UpdateInfo>(), state = ref<UpdateState>({ phase: 'idle' }), sources = ref<Source[]>([]), releases = ref<{ tag_name: string; html_url?: string; body?: string; published_at?: string }[]>([])
const selectedVersion = ref(''), selectedSource = ref('direct'), sourceResult = ref<SourceTest>(), sourceError = ref(''), error = ref(''), busy = ref(false), dialogOpen = ref(false), acknowledged = ref(false)
let timer: ReturnType<typeof setInterval> | undefined
let sourceRequest = 0
let checkRequest = 0
watch([selectedVersion, selectedSource, () => props.channel], () => { sourceRequest++; sourceResult.value = undefined; sourceError.value = '' }, { flush: 'sync' })
watch([selectedVersion, () => props.channel], () => { checkRequest++; info.value = undefined; error.value = ''; dialogOpen.value = false; acknowledged.value = false }, { flush: 'sync' })
const channelLabels: Record<string, string> = { auto: '自动', stable: '稳定版', prerelease: '预发布版' }
const latestLabel = computed(() => props.channel === 'stable' ? '最新稳定版' : props.channel === 'prerelease' ? '最新预发布版' : '当前渠道最新版本')
const selectedRelease = computed(() => releases.value.find(release => release.tag_name === selectedVersion.value) || (!selectedVersion.value ? releases.value[0] : undefined))
const active = computed(() => ['downloading', 'verifying', 'restarting', 'rollback'].includes(state.value.phase))
const phaseLabels: Record<string, string> = { idle: '空闲', downloading: '下载更新包', verifying: '校验更新包', restarting: '正在重启并恢复隧道', rollback: '正在回滚', succeeded: '更新完成', failed: '更新失败', interrupted: '更新中断', rolled_back: '已回滚' }

async function load() {
  busy.value = true; error.value = ''
  try {
    const [s, current] = await Promise.all([api<{ items: Source[] }>('panel-update/sources'), api<UpdateState>('panel-update/state')])
    sources.value = s.items; state.value = current
    if (active.value) beginPolling()
  } catch (e) { error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
async function check() {
  const request = ++checkRequest
  busy.value = true; error.value = ''
  try { const result = await api<UpdateInfo>(`panel-update${selectedVersion.value ? `?version=${encodeURIComponent(selectedVersion.value)}` : ''}`); if (request === checkRequest) { info.value = result; if (result.current) observedVersion.value = result.current } }
  catch (e) { if (request === checkRequest) error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
async function loadReleases() {
  busy.value = true; error.value = ''
  try { releases.value = (await api<{ items: { tag_name: string; html_url?: string; body?: string; published_at?: string }[] }>('panel-update/releases')).items }
  catch (e) { error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
async function testSource() {
  const request = ++sourceRequest
  const selection = { source: selectedSource.value, version: selectedVersion.value }
  busy.value = true; sourceResult.value = undefined; sourceError.value = ''
  try {
    const result = await api<SourceTest>('panel-update/sources/test', 'POST', selection)
    if (request !== sourceRequest) return
    if (result.ok) sourceResult.value = result
    else sourceError.value = result.error || '下载源不可达'
  }
  catch (e) { if (request === sourceRequest) sourceError.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
async function install() {
  busy.value = true; error.value = ''
  try {
    state.value = await api<UpdateState>('panel-update/install', 'POST', { version: info.value?.latest || selectedVersion.value, source: selectedSource.value, confirmRestart: acknowledged.value })
    dialogOpen.value = false; acknowledged.value = false; notify('更新已开始，CFPanel 将重启'); beginPolling()
  } catch (e) { error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
function beginPolling() {
  if (timer) return
  timer = setInterval(async () => {
    try {
      state.value = await api<UpdateState>('panel-update/state')
      if (!active.value && timer) { clearInterval(timer); timer = undefined; await check() }
    } catch { /* The service is expected to disappear during replacement. */ }
  }, 1000)
}
onMounted(() => { load().then(() => { if (state.value.phase !== 'idle') beginPolling() }) })
onUnmounted(() => { sourceRequest++; checkRequest++; if (timer) clearInterval(timer) })
</script>

<template>
  <section class="section">
    <div class="section-title"><h2>当前程序</h2><span class="badge" :class="active ? 'interrupted' : state.phase === 'succeeded' ? 'succeeded' : 'interrupted'">{{ phaseLabels[state.phase] || state.phase }}</span></div>
    <dl class="details"><div><dt>版本</dt><dd>{{ observedVersion || '未知' }}</dd></div><div><dt>平台</dt><dd>{{ platform || info?.target || '未知' }}</dd></div><div><dt>渠道</dt><dd>{{ channelLabels[channel] || channel }}</dd></div><div v-if="state.version"><dt>更新目标</dt><dd>{{ state.version }}</dd></div></dl>
    <p v-if="state.error" class="error" role="alert">{{ state.error }}</p>
  </section>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>CFPanel 发布</h2><div class="row"><button class="quiet" :disabled="busy || active" @click="loadReleases"><RefreshCw :size="17"/>版本列表</button><button class="quiet" :disabled="busy || active" @click="check"><RefreshCw :size="17"/>检查更新</button></div></div>
    <div class="form-grid"><label>版本<div class="inline-control"><select v-model="selectedVersion" :disabled="active"><option value="">{{ latestLabel }}</option><option v-for="release in releases" :key="release.tag_name" :value="release.tag_name">{{ release.tag_name }}</option></select><button class="icon-button quiet" title="获取版本列表" :disabled="busy || active" @click="loadReleases"><RefreshCw :size="18"/></button></div></label><label>下载源<div class="inline-control"><select v-model="selectedSource" :disabled="active"><option v-for="source in sources" :key="source.id" :value="source.id">{{ source.name }}</option></select><button class="icon-button quiet" title="检测下载源" :disabled="busy || active" @click="testSource"><RefreshCw :size="18"/></button></div></label></div>
    <section v-if="selectedRelease" class="release-notes" aria-live="polite"><div class="section-title"><h3>{{ selectedRelease.tag_name }} 更新说明</h3><a v-if="selectedRelease.html_url" :href="selectedRelease.html_url" target="_blank" rel="noreferrer">GitHub Release</a></div><p v-if="selectedRelease.published_at" class="meta">{{ new Date(selectedRelease.published_at).toLocaleString() }}</p><pre v-if="selectedRelease.body">{{ selectedRelease.body }}</pre><p v-else class="empty">此版本没有发布说明。</p></section>
    <dl v-if="sourceResult" class="details" aria-live="polite"><div><dt>探测版本</dt><dd>{{ sourceResult.version }}</dd></div><div><dt>资产</dt><dd class="mono">{{ sourceResult.asset }}</dd></div><div><dt>响应样本</dt><dd>{{ sourceResult.bytes }} B</dd></div><div><dt>耗时</dt><dd>{{ sourceResult.latencyMs }} ms</dd></div></dl>
    <p v-if="sourceError" class="error" role="alert">{{ sourceError }}</p>
    <dl v-if="info" class="details"><div><dt>当前版本</dt><dd>{{ info.current }}</dd></div><div><dt>最新版本</dt><dd>{{ info.latest || '无可访问发布' }}</dd></div><div><dt>检查时间</dt><dd>{{ info.checkedAt ? new Date(info.checkedAt).toLocaleString() : '未检查' }}<span v-if="info.stale" class="badge interrupted">已过期</span></dd></div><div v-if="info.url"><dt>发布页</dt><dd><a :href="info.url" target="_blank" rel="noreferrer">查看发布说明</a></dd></div></dl>
    <p v-if="info?.reason" class="notice">{{ info.reason }}</p><p v-if="info?.error || error" class="error" role="alert">{{ info?.error || error }}</p>
    <p v-if="info && !info.available && !info.reason && !info.error" class="notice">当前版本已是最新</p>
    <p v-if="state.phase === 'rolled_back'" class="notice">旧版本已恢复，更新前运行的 process 隧道已按快照恢复。</p>
    <div class="form-actions"><button class="primary" :disabled="busy || active || !info?.installable" @click="acknowledged = false; dialogOpen = true"><CloudDownload :size="18"/>更新 CFPanel</button></div>
  </div></section>
  <EditorDialog v-if="dialogOpen" title="更新 CFPanel" :busy="busy" @close="dialogOpen = false">
    <form class="form-stack" @submit.prevent="install">
      <dl class="details"><div><dt>目标版本</dt><dd>{{ info?.latest || selectedVersion }}</dd></div><div><dt>下载源</dt><dd>{{ sources.find(source => source.id === selectedSource)?.name }}</dd></div></dl>
      <p class="notice">面板会短暂重启。程序将由独立 helper 替换并进行就绪检查，失败时恢复旧版本。Cloudflare 证书、Token、隧道凭据与配置会保留。</p>
      <label class="check-label"><input v-model="acknowledged" type="checkbox"/>我确认现在重启 CFPanel</label>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <div class="form-actions"><button class="primary" :disabled="busy || !info?.installable || !acknowledged"><ArrowUpCircle :size="18"/>确认更新</button></div>
    </form>
  </EditorDialog>
</template>
