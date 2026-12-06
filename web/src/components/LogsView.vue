<script setup lang="ts">
import { computed, ref } from 'vue'
import { Archive, Cloud, CloudDownload, FileText, Globe, List, Network, Search } from '@lucide/vue'
import type { Task } from '../types'
import { taskCategories, taskCategory, taskNames, activeTaskStates } from '../taskFeedback'
import TaskList from './TaskList.vue'

const props = defineProps<{ tasks: Task[] }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string] }>()
const category = ref('all'), state = ref('all'), query = ref('')
const tabs = computed(() => [
  { id: 'all', name: '全部', icon: List }, { id: 'tunnel', name: '隧道', icon: Network },
  { id: 'authorization', name: '授权', icon: Cloud }, { id: 'dns', name: 'DNS', icon: Globe }, { id: 'binary', name: 'cloudflared', icon: CloudDownload },
  { id: 'backup', name: '备份', icon: Archive },
  ...(props.tasks.some(task => taskCategory(task.kind) === 'other') ? [{ id: 'other', name: '其他', icon: FileText }] : []),
])
const visible = computed(() => props.tasks.filter(task => {
  const matchesState = state.value === 'all' || (state.value === 'active' ? activeTaskStates.includes(task.state) : state.value === 'attention' ? ['failed', 'partial', 'interrupted'].includes(task.state) : task.state === state.value)
  const text = [taskNames[task.kind], taskCategories[taskCategory(task.kind)], task.taskId, task.targetId, task.error, task.result?.name].join(' ').toLowerCase()
  return (category.value === 'all' || taskCategory(task.kind) === category.value) && matchesState && text.includes(query.value.toLowerCase().trim())
}))
function count(id: string) { return props.tasks.filter(task => id === 'all' || taskCategory(task.kind) === id).length }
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
    <div class="tunnel-modes log-tabs" role="tablist" aria-label="日志分类" @keydown="switchTab">
      <button v-for="tab in tabs" :id="`log-tab-${tab.id}`" :key="tab.id" role="tab" :aria-selected="category === tab.id" aria-controls="operation-log-list" :tabindex="category === tab.id ? 0 : -1" :class="{ selected: category === tab.id }" @click="category = tab.id"><component :is="tab.icon" :size="18"/>{{ tab.name }}<span class="meta log-count">{{ count(tab.id) }}</span></button>
    </div>
    <div class="log-filters"><label class="search-input"><Search :size="18"/><input v-model="query" aria-label="搜索操作日志" placeholder="搜索操作、名称或 ID"/></label><select v-model="state" aria-label="日志状态筛选"><option value="all">全部状态</option><option value="active">进行中</option><option value="succeeded">已完成</option><option value="attention">失败 / 部分完成 / 中断</option><option value="cancelled">已取消</option></select></div>
    <div id="operation-log-list" role="tabpanel" :aria-labelledby="`log-tab-${category}`"><TaskList :tasks="visible" :all-tasks="tasks" @changed="(task, message) => emit('changed', task, message)"/></div>
  </div></section>
</template>
