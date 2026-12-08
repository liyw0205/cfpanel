<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ChevronLeft, ChevronRight, ExternalLink, FileText, RefreshCw } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import { pagesDeploymentActive } from '../pagesBuild.mjs'
import type { PagesDeployment, PagesHistorySnapshot, PagesLogsSnapshot } from '../appTypes'
import type { Task } from '../types'
import EditorDialog from './EditorDialog.vue'

const props = defineProps<{ accountId: string; projectName: string; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, message?: string]; busy: [value: boolean] }>()
const snapshot = ref<PagesHistorySnapshot>(), environment = ref(''), pageNumber = ref(1), selected = ref<PagesDeployment>(), logs = ref<PagesLogsSnapshot>()
const reading = ref(false), submitting = ref(false), pending = ref(false), failed = ref(false), logsFailed = ref(false), taskId = ref(''), operation = ref<'history' | 'logs'>('history')
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/pages/${encodeURIComponent(props.projectName)}/deployments`
const busy = computed(() => !!props.maintenance || reading.value || submitting.value || pending.value)
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const labels: Record<string, string> = { success: '成功', failure: '失败', canceled: '已取消', active: '进行中', idle: '等待中', queued: '排队中' }
const phases: Record<string, string> = { queued: '排队', initialize: '初始化', clone_repo: '获取源码', build: '构建', deploy: '部署' }
let disposed = false, automaticAt = 0, timer: ReturnType<typeof setInterval> | undefined
const controller = new AbortController(), finished = new Set<string>()
watch(() => reading.value || submitting.value || pending.value, value => emit('busy', value), { immediate: true })
function displayTime(value: string) { const date = new Date(value); return Number.isNaN(date.getTime()) ? '未知' : date.toLocaleString() }
async function load(scope: 'history' | 'logs') {
  reading.value = true
  try {
    if (scope === 'history') {
      const result = await api<PagesHistorySnapshot>(`${base}?environment=${environment.value}&page=${pageNumber.value}`, 'GET', undefined, undefined, controller.signal)
      if (!disposed && !result.cacheMiss) snapshot.value = result
      return result.cacheMiss || result.stale
    }
    const result = await api<PagesLogsSnapshot>(`${base}/${encodeURIComponent(selected.value!.id)}/logs`, 'GET', undefined, undefined, controller.signal)
    if (!disposed && !result.cacheMiss) { logs.value = result; if (result.deployment) selected.value = result.deployment }
    return result.cacheMiss || result.stale
  } catch (cause) { if (!disposed) { if (scope === 'history') failed.value = true; else logsFailed.value = true; reportError(cause) }; return false }
  finally { reading.value = false }
}
async function finish(result: Task) {
  if (disposed || finished.has(result.taskId)) return
  finished.add(result.taskId); pending.value = false
  if (operation.value === 'history') {
    failed.value = result.state !== 'succeeded'
    if (failed.value && snapshot.value) { pageNumber.value = snapshot.value.page; environment.value = snapshot.value.environment }
  }
  else logsFailed.value = result.state !== 'succeeded'
  if (result.state === 'succeeded') await load(operation.value)
}
async function refresh(scope: 'history' | 'logs', automatic = false, requestedPage = pageNumber.value, requestedEnvironment = environment.value) {
  if (disposed || busy.value || scope === 'logs' && !selected.value) return
  submitting.value = true; operation.value = scope
  if (scope === 'history') failed.value = false; else logsFailed.value = false
  try {
    const result = await api<Task>(scope === 'history' ? `${base}/refresh` : `${base}/${encodeURIComponent(selected.value!.id)}/logs/refresh`, 'POST', { automatic, ...(scope === 'history' ? { page: requestedPage, environment: requestedEnvironment } : {}) })
    if (scope === 'history') { pageNumber.value = requestedPage; environment.value = requestedEnvironment }
    taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state); automaticAt = Date.now() + 30000
    emit('changed', result, automatic ? undefined : scope === 'history' ? '正在刷新 Pages 部署记录' : '正在读取 Pages 构建日志')
    if (!pending.value) await finish(result)
  } catch (cause) { if (!disposed) { if (scope === 'history') failed.value = true; else logsFailed.value = true; reportError(cause) } }
  finally { submitting.value = false }
}
async function openLogs(deployment: PagesDeployment) {
  if (busy.value) return
  selected.value = deployment; logs.value = undefined; logsFailed.value = false
  const needsRead = await load('logs')
  if (needsRead && !disposed) void refresh('logs', true)
}
function closeLogs() { if (!busy.value) { selected.value = undefined; logs.value = undefined; logsFailed.value = false } }
function automatic() {
  if (disposed || document.visibilityState !== 'visible' || busy.value || Date.now() < automaticAt) return
  if (selected.value) { if (!logsFailed.value && pagesDeploymentActive(selected.value)) void refresh('logs', true) }
  else if (!failed.value && snapshot.value?.items.some(pagesDeploymentActive)) void refresh('history', true)
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
onMounted(async () => { const needsRead = await load('history'); if (needsRead && !disposed) void refresh('history', true); timer = setInterval(automatic, 15000) })
onUnmounted(() => { disposed = true; controller.abort(); clearInterval(timer); logs.value = undefined; emit('busy', false) })
</script>

<template>
  <div class="form-stack pages-history-pane">
    <div class="section-title"><div class="tunnel-modes" role="group" aria-label="部署记录环境"><button v-for="item in [{ value: '', label: '全部' }, { value: 'production', label: '生产' }, { value: 'preview', label: '预览' }]" :key="item.value" type="button" :class="{ selected: environment === item.value }" :aria-pressed="environment === item.value" :disabled="busy" @click="refresh('history', false, 1, item.value)">{{ item.label }}</button></div><button type="button" class="icon-button quiet" aria-label="刷新部署记录" title="刷新部署记录" :disabled="busy" @click="refresh('history')"><RefreshCw :size="18"/></button></div>
    <p v-if="failed" class="meta">部署记录暂未更新，已有列表保留；详情见日志。</p>
    <p v-if="!snapshot && !failed" class="meta" role="status">正在读取部署记录</p>
    <template v-if="snapshot">
      <p v-if="!snapshot.items.length" class="meta">此环境暂无部署记录</p>
      <div v-else class="table-scroll"><table class="pages-history-table"><thead><tr><th>部署</th><th>环境</th><th>阶段 / 状态</th><th>分支 / 提交</th><th>创建时间</th><th>操作</th></tr></thead><tbody><tr v-for="item in snapshot.items" :key="item.id"><td class="mono" :title="item.id">{{ item.id }}</td><td>{{ item.environment === 'production' ? '生产' : '预览' }}</td><td>{{ phases[item.latest_stage?.name] || item.latest_stage?.name || '未知' }} / {{ labels[item.latest_stage?.status] || item.latest_stage?.status || '未知' }}</td><td><span>{{ item.deployment_trigger?.metadata?.branch || '无' }}</span><span class="meta mono" :title="item.deployment_trigger?.metadata?.commit_message">{{ item.deployment_trigger?.metadata?.commit_hash?.slice(0, 12) }}</span></td><td>{{ displayTime(item.created_on) }}</td><td><div class="row-actions"><button type="button" class="icon-button quiet" :aria-label="`查看 ${item.id} 构建日志`" title="查看构建日志" :disabled="busy" @click="openLogs(item)"><FileText :size="18"/></button><a v-if="item.url" class="icon-button quiet" :href="item.url" target="_blank" rel="noopener noreferrer" title="访问部署" :aria-label="`访问 ${item.id} 部署`"><ExternalLink :size="18"/></a></div></td></tr></tbody></table></div>
      <div class="pages-history-pagination"><button type="button" class="icon-button quiet" aria-label="上一页部署" title="上一页" :disabled="busy || pageNumber <= 1" @click="refresh('history', false, pageNumber - 1)"><ChevronLeft :size="18"/></button><span class="meta">第 {{ snapshot.page }} 页</span><button type="button" class="icon-button quiet" aria-label="下一页部署" title="下一页" :disabled="busy || !snapshot.hasNext" @click="refresh('history', false, pageNumber + 1)"><ChevronRight :size="18"/></button></div>
    </template>
    <EditorDialog v-if="selected" :title="`构建日志：${selected.id}`" :busy="busy" wide @close="closeLogs">
      <div class="form-stack"><div class="pages-logs-heading"><span class="meta">{{ selected.environment === 'production' ? '生产' : '预览' }} / {{ selected.deployment_trigger?.metadata?.branch || '无分支' }}</span><button type="button" class="icon-button quiet" aria-label="刷新构建日志" title="刷新构建日志" :disabled="busy" @click="refresh('logs')"><RefreshCw :size="18"/></button></div>
        <p v-if="logsFailed" class="meta">构建日志暂未更新，已读取内容保留；详情见应用日志。</p>
        <p v-if="!logs && !logsFailed" class="meta" role="status">正在读取构建日志</p>
        <template v-if="logs"><p v-if="logs.truncated" class="notice">日志较长，仅显示部分内容。</p><p v-if="!logs.data.length" class="meta">暂时没有构建日志</p><pre v-else class="pages-build-log" aria-label="构建日志内容"><template v-for="(line, index) in logs.data" :key="index">{{ line.ts }}  {{ line.line }}{{ '\n' }}</template></pre></template>
      </div>
    </EditorDialog>
  </div>
</template>

<style scoped>
.pages-history-pane > .section-title { margin-bottom: 0; }
.pages-history-pane .tunnel-modes { margin: 0; }
.pages-history-table { table-layout: fixed; min-width: 740px; width: 100%; }
.pages-history-table th:nth-child(1) { width: 140px; }
.pages-history-table th:nth-child(2) { width: 60px; }
.pages-history-table th:nth-child(3) { width: 116px; }
.pages-history-table th:nth-child(4) { width: 152px; }
.pages-history-table th:nth-child(5) { width: 168px; }
.pages-history-table th:nth-child(6) { width: 104px; }
.pages-history-table td { overflow-wrap: anywhere; }
.pages-history-table td:nth-child(4) span { display: block; }
.row-actions { display: flex; align-items: center; gap: 4px; }
.pages-history-pagination { display: flex; align-items: center; justify-content: center; gap: 12px; }
.pages-logs-heading { display: grid; grid-template-columns: minmax(0,1fr) 40px; gap: 16px; align-items: start; }
.pages-logs-heading > span { overflow-wrap: anywhere; }
.pages-build-log { margin: 0; padding: 12px; min-width: 0; min-height: 240px; max-height: 55vh; overflow: auto; background: var(--subtle); border: 1px solid var(--line); border-radius: 8px; white-space: pre-wrap; overflow-wrap: anywhere; font-size: 12px; line-height: 20px; }
</style>
