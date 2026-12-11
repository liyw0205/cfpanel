<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Archive, Boxes, Cloud, CloudDownload, FileText, Globe, List, Network, RefreshCw, Search } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import { panelUpdateTasks, type PanelUpdateState } from '../panelUpdateLogs'
import type { Task, TunnelEvent } from '../types'
import { taskCategories, taskCategory, taskNames, activeTaskStates } from '../taskFeedback'
import TaskList from './TaskList.vue'
import TunnelEvents from './TunnelEvents.vue'

const props = defineProps<{ tasks: Task[]; refreshKey?: number; tunnelEvents?: TunnelEvent[] }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string] }>()
const category = ref('all'), state = ref('all'), query = ref('')
const updates = ref<PanelUpdateState[]>([]), historyError = ref(''), loading = ref(false)
let timer: ReturnType<typeof setInterval> | undefined, controller: AbortController | undefined, disposed = false
const allTasks = computed(() => [...props.tasks, ...panelUpdateTasks(updates.value)].sort((a, b) => Date.parse(b.startedAt) - Date.parse(a.startedAt)))
async function loadHistory() {
  if (loading.value || disposed) return
  loading.value = true
  controller = new AbortController()
  const timeout = setTimeout(() => controller?.abort(), 10000)
  try {
    const result = await api<{ items: PanelUpdateState[] }>('panel-update/history', 'GET', undefined, undefined, controller.signal)
    if (!disposed) { updates.value = result.items; historyError.value = '' }
  } catch (e) { if (!disposed) historyError.value = `面板更新日志读取失败：${presentError(e)}` }
  finally { clearTimeout(timeout); loading.value = false; controller = undefined }
}
function syncVisible() { if (document.visibilityState === 'visible') loadHistory() }
watch(() => props.refreshKey, loadHistory)
onMounted(() => { loadHistory(); timer = setInterval(syncVisible, 5000); document.addEventListener('visibilitychange', syncVisible) })
onUnmounted(() => { disposed = true; clearInterval(timer); controller?.abort(); document.removeEventListener('visibilitychange', syncVisible) })
const tabs = computed(() => [
  { id: 'connections', name: '连接事件', icon: Network },
  { id: 'all', name: '全部', icon: List }, { id: 'tunnel', name: '隧道', icon: Network },
  { id: 'authorization', name: '授权', icon: Cloud }, { id: 'dns', name: 'DNS', icon: Globe }, { id: 'binary', name: 'cloudflared', icon: CloudDownload },
  { id: 'applications', name: '应用', icon: Boxes },
  { id: 'panel', name: '面板更新', icon: RefreshCw }, { id: 'backup', name: '备份', icon: Archive },
  ...(props.tasks.some(task => taskCategory(task.kind) === 'other') ? [{ id: 'other', name: '其他', icon: FileText }] : []),
])
const visible = computed(() => allTasks.value.filter(task => {
  const matchesState = state.value === 'all' || (state.value === 'active' ? activeTaskStates.includes(task.state) : state.value === 'attention' ? ['failed', 'partial', 'interrupted', 'rolled_back'].includes(task.state) : task.state === state.value)
  const text = [taskNames[task.kind], taskCategories[taskCategory(task.kind)], task.taskId, task.targetId, task.error, task.result?.name].join(' ').toLowerCase()
  return (category.value === 'all' || taskCategory(task.kind) === category.value) && matchesState && text.includes(query.value.toLowerCase().trim())
}))
function count(id: string) { return id === 'connections' ? props.tunnelEvents?.length || 0 : allTasks.value.filter(task => id === 'all' || taskCategory(task.kind) === id).length }
function switchTab(event: KeyboardEvent) {
  const index = tabs.value.findIndex(tab => tab.id === category.value)
  let next: number
  if (event.key === 'ArrowRight') next = (index + 1) % tabs.value.length
  else if (event.key === 'ArrowLeft') next = (index + tabs.value.length - 1) % tabs.value.length
  else if (event.key === 'Home') next = 0
  else if (event.key === 'End') next = tabs.value.length - 1
  else return
  event.preventDefault(); category.value = tabs.value[next]!.id
  document.getElementById(`log-tab-${category.value}`)?.focus()
}
</script>

<template>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>操作日志</h2><span class="meta">{{ visible.length }} 条记录</span></div>
    <p v-if="historyError" class="error" role="alert">{{ historyError }}<button class="icon-button quiet" title="重试读取更新日志" :disabled="loading" @click="loadHistory"><RefreshCw :size="18"/></button></p>
    <div class="tunnel-modes log-tabs" role="tablist" aria-label="日志分类" @keydown="switchTab">
      <button v-for="tab in tabs" :id="`log-tab-${tab.id}`" :key="tab.id" role="tab" :aria-selected="category === tab.id" aria-controls="operation-log-list" :tabindex="category === tab.id ? 0 : -1" :class="{ selected: category === tab.id }" @click="category = tab.id"><component :is="tab.icon" :size="18"/>{{ tab.name }}<span class="meta log-count">{{ count(tab.id) }}</span></button>
    </div>
    <div class="log-filters"><label class="search-input"><Search :size="18"/><input v-model="query" aria-label="搜索操作日志" placeholder="搜索操作、名称或 ID"/></label><select v-model="state" aria-label="日志状态筛选"><option value="all">全部状态</option><option value="active">进行中</option><option value="succeeded">已完成</option><option value="attention">失败 / 部分完成 / 中断 / 回滚</option><option value="cancelled">已取消</option></select></div>
    <div id="operation-log-list" role="tabpanel" :aria-labelledby="`log-tab-${category}`"><TunnelEvents v-if="category === 'connections'" :items="(tunnelEvents || []).filter(item => `${item.name} ${item.tunnelId}`.toLowerCase().includes(query.toLowerCase().trim()))"/><TaskList v-else :tasks="visible" :all-tasks="allTasks" @changed="(task, message) => emit('changed', task, message)"/></div>
  </div></section>
</template>
