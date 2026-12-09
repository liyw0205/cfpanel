<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Database, ExternalLink, History, ListOrdered, Plus, RefreshCw, Search, Settings2 } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { AppAccount, AppAccounts, AppSnapshot, CloudApplication, WorkerRecord } from '../appTypes'
import APITokenSettings from './APITokenSettings.vue'
import EditorDialog from './EditorDialog.vue'
import WorkerCreateDialog from './WorkerCreateDialog.vue'
import WorkerDetailsDialog from './WorkerDetailsDialog.vue'
import WorkerHistoryArchive from './WorkerHistoryArchive.vue'
import PagesCreateDialog from './PagesCreateDialog.vue'
import PagesDetailsDialog from './PagesDetailsDialog.vue'
import ResourceManagerDialog from './ResourceManagerDialog.vue'
import SourceUpdatesButton from './SourceUpdatesButton.vue'
import QueueManagerDialog from './QueueManagerDialog.vue'

const props = defineProps<{ tasks: Task[]; refreshKey?: number; maintenance?: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string] }>()
const accounts = ref<AppAccount[]>([]), selectedId = ref('legacy'), provider = ref<'workers' | 'pages'>('workers'), query = ref('')
const snapshot = ref<AppSnapshot>(), loading = ref(false), submitting = ref(false), create = ref(false), name = ref('')
const selectedWorker = ref('')
const createWorker = ref(false)
const historyOpen = ref(false)
const resourcesOpen = ref(false)
const queuesOpen = ref(false)
const selectedPages = ref(''), createPages = ref(false)
const failed = ref(false)
const profile = computed(() => accounts.value.find(item => item.id === selectedId.value))
const account = computed(() => {
  const item = profile.value, status = item?.tokens?.[provider.value]
  return item && status ? { ...item, ...status, revision: status.effectiveRevision } : item
})
const refreshTask = computed(() => props.tasks.find(task => task.kind === 'apps.refresh' && task.targetId === `account:${selectedId.value}` && activeTaskStates.includes(task.state)))
const workerTask = computed(() => props.tasks.find(task => (task.kind.startsWith('apps.worker.') || task.kind.startsWith('apps.pages.')) && task.targetId === `account:${selectedId.value}` && activeTaskStates.includes(task.state)))
const blocked = computed(() => props.maintenance || submitting.value || !!refreshTask.value || !!workerTask.value)
const records = computed(() => new Map((snapshot.value?.records || []).map(record => [record.name, record])))
const items = computed(() => {
  const merged = new Map<string, CloudApplication>((snapshot.value?.items || []).map(item => [item.name, item]))
  for (const record of records.value.values()) {
    if (!merged.has(record.name)) merged.set(record.name, { name: record.name, provider: provider.value, createdAt: record.createdAt })
  }
  return [...merged.values()].filter(item => [item.name, ...(item.domains || [])].join(' ').toLowerCase().includes(query.value.trim().toLowerCase()))
})
function statusLabel(record?: WorkerRecord) {
  if (!record) return ''
  if (record.deleteIntent || record.pagesDeleteIntent) return '删除待核验'
  if (record.domainIntent) return '域名待核验'
  if (record.accessIntent) return '访问设置待核验'
  if (record.status === 'unknown' || record.status === 'deploying') return '待核验'
  if (record.status === 'failed') return '部署失败'
  return record.ownership === 'created' ? '面板创建' : '已接管'
}
let generation = 0, accountGeneration = 0, disposed = false, nextAutomatic = 0, timer: ReturnType<typeof setInterval> | undefined
let controller: AbortController | undefined
const mountedAt = Date.now()
async function loadAccounts() {
  const epoch = ++accountGeneration
  try { const result = await api<AppAccounts>('apps/accounts'); if (!disposed && epoch === accountGeneration) accounts.value = result.items }
  catch (e) { if (!disposed && epoch === accountGeneration) reportError(e) }
}
async function load() {
  const epoch = ++generation
  controller?.abort()
  if (!account.value?.configured || !account.value.accountId) { snapshot.value = undefined; loading.value = false; return }
  loading.value = true
  const abort = new AbortController(); controller = abort
  try {
    const result = await api<AppSnapshot>(`apps/accounts/${selectedId.value}/applications?provider=${provider.value}`, 'GET', undefined, undefined, abort.signal)
    if (disposed || epoch !== generation) return
    snapshot.value = result
    if ((result.stale || result.cacheMiss) && !failed.value) void refresh(true)
  } catch (e) { if (!disposed && epoch === generation && !abort.signal.aborted) reportError(e) }
  finally { if (epoch === generation) loading.value = false }
}
async function refresh(automatic = false) {
  if (disposed || blocked.value || !account.value?.configured || !account.value.accountId || automatic && (failed.value || Date.now() < nextAutomatic)) return
  submitting.value = true; nextAutomatic = Date.now() + 60000
  try {
    const task = await api<Task>(`apps/accounts/${selectedId.value}/refresh`, 'POST', { provider: provider.value, automatic })
    emit('changed', task, automatic ? undefined : '正在刷新应用列表')
  } catch (e) { if (!automatic) reportError(e) }
  finally { submitting.value = false }
}
async function addAccount() {
  submitting.value = true
  try {
    const item = await api<{ id: string }>('cloudflare/accounts', 'POST', { name: name.value.trim() })
    await loadAccounts(); selectedId.value = item.id; create.value = false; name.value = ''; emit('changed', undefined, '账号已添加')
  } catch (e) { reportError(e) } finally { submitting.value = false }
}
watch([selectedId, provider], () => { resourcesOpen.value = false; queuesOpen.value = false; historyOpen.value = false; selectedWorker.value = ''; createWorker.value = false; selectedPages.value = ''; createPages.value = false; snapshot.value = undefined; failed.value = false; nextAutomatic = 0; void load() })
watch(() => account.value && [account.value.accountId, account.value.configured, account.value.source, account.value.revision].join(':'), load)
watch(() => props.refreshKey, () => { failed.value = false; void loadAccounts().then(load) })
const terminal = new Map<string, string>()
watch(() => props.tasks, tasks => {
  for (const task of tasks) {
    const old = terminal.get(task.taskId); terminal.set(task.taskId, task.state)
    if (old === task.state || activeTaskStates.includes(task.state) || !old && Date.parse(task.startedAt) < mountedAt) continue
    if (task.kind === 'apps.refresh' && task.targetId === `account:${selectedId.value}` && task.result?.provider === provider.value) {
      failed.value = task.state !== 'succeeded'; void load()
    } else if ((task.kind.startsWith('apps.worker.') || task.kind.startsWith('apps.pages.')) && task.targetId === `account:${selectedId.value}`) {
      if (task.kind === 'apps.worker.create' || task.kind === 'apps.pages.create' || task.state === 'succeeded' && task.result?.deleted === true) { failed.value = false; nextAutomatic = 0 }
      void load()
    } else if (task.kind.startsWith('apps.token.') || task.kind.startsWith('cloudflare.api-token.') || task.kind === 'apps.account.bind' || task.kind === 'backup.restore') {
      failed.value = false; nextAutomatic = 0; void loadAccounts().then(load)
    }
  }
}, { immediate: true })
function visible() { if (document.visibilityState === 'visible' && !loading.value && !blocked.value && Date.now() >= nextAutomatic) void load() }
onMounted(() => { void loadAccounts(); timer = setInterval(visible, 15000); document.addEventListener('visibilitychange', visible) })
onUnmounted(() => { disposed = true; generation++; controller?.abort(); clearInterval(timer); document.removeEventListener('visibilitychange', visible) })
</script>

<template>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>应用管理</h2><div class="row"><button class="icon-button quiet" title="Cloudflare Queues" aria-label="Cloudflare Queues" :disabled="blocked || !account?.configured || !account.accountId" @click="queuesOpen = true"><ListOrdered :size="18"/></button><button class="icon-button quiet" title="云端资源管理" aria-label="云端资源管理" :disabled="blocked || !profile?.accountId" @click="resourcesOpen = true"><Database :size="18"/></button><select v-model="selectedId" aria-label="应用账号"><option v-for="item in accounts" :key="item.id" :value="item.id">{{ item.name }}</option></select><button class="icon-button quiet" title="添加账号" aria-label="添加账号" :disabled="blocked" @click="create = true"><Plus :size="18"/></button></div></div>
    <div class="tunnel-modes" role="group" aria-label="应用平台"><button :class="{ selected: provider === 'workers' }" :aria-pressed="provider === 'workers'" @click="provider = 'workers'">Workers</button><button :class="{ selected: provider === 'pages' }" :aria-pressed="provider === 'pages'" @click="provider = 'pages'">Pages</button></div>
    <div class="section-title"><label class="search-input"><Search :size="18"/><input v-model="query" placeholder="搜索应用或域名" aria-label="搜索应用"/></label><div class="row"><APITokenSettings :account-id="selectedId" :service="provider" :tasks="tasks" :maintenance="maintenance" :refresh-key="refreshKey" @changed="(task, message) => emit('changed', task, message)"/><button v-if="provider === 'workers'" class="icon-button quiet" title="Worker 历史快照" aria-label="Worker 历史快照" :disabled="blocked || !profile?.accountId" @click="historyOpen = true"><History :size="18"/></button><button class="quiet" :disabled="blocked || !account?.configured || !account.accountId" @click="provider === 'workers' ? createWorker = true : createPages = true"><Plus :size="17"/>{{ provider === 'workers' ? '新建 Worker' : '新建 Pages' }}</button><button class="icon-button quiet" title="刷新应用列表" aria-label="刷新应用列表" :disabled="blocked || !account?.configured || !account.accountId" @click="refresh(false)"><RefreshCw :size="18"/></button></div></div>
    <p v-if="!account?.configured" class="notice">当前平台没有可用 Token。</p>
    <p v-else-if="!account.accountId" class="notice">请先绑定此账号的 Account ID。</p>
    <p v-else-if="refreshTask || loading" class="meta" role="status">正在读取应用列表</p>
    <p v-else-if="failed" class="meta">列表暂未更新，可重试刷新；详情见日志。</p>
    <p v-if="snapshot?.discoveryLimited" class="meta">兼容列表 · 仅包含已部署脚本</p>
    <div v-if="snapshot && (!snapshot.cacheMiss || records.size)" class="table-scroll"><table class="application-table"><thead><tr><th>应用</th><th>{{ provider === 'pages' ? '域名' : '最近修改' }}</th><th>创建时间</th><th>操作</th></tr></thead><tbody>
      <tr v-for="item in items" :key="item.name"><td><span class="mono">{{ item.name }}</span><div v-if="records.has(item.name)" class="meta">{{ statusLabel(records.get(item.name)) }}</div><SourceUpdatesButton :origin="records.get(item.name)?.buildSource?.receipt.origin" :disabled="blocked" configure @configure="provider === 'workers' ? selectedWorker = item.name : selectedPages = item.name"/></td><td>{{ provider === 'pages' ? item.domains?.join('、') || '尚未配置' : item.modifiedAt ? new Date(item.modifiedAt).toLocaleString() : '未同步' }}</td><td>{{ item.createdAt ? new Date(item.createdAt).toLocaleString() : '未知' }}</td><td><div class="row"><button class="icon-button quiet" type="button" :title="provider === 'workers' ? '查看 Worker 配置' : '查看 Pages 项目'" :aria-label="`查看 ${item.name} 配置`" :disabled="blocked" @click="provider === 'workers' ? selectedWorker = item.name : selectedPages = item.name"><Settings2 :size="18"/></button><a v-if="provider === 'pages' && item.url" class="icon-button quiet action-link" :title="`访问 ${item.name}`" :aria-label="`访问 ${item.name}`" :href="item.url" target="_blank" rel="noopener noreferrer"><ExternalLink :size="18"/></a></div></td></tr>
      <tr v-if="!items.length"><td colspan="4" class="meta">{{ query ? '没有匹配的应用' : snapshot?.discoveryLimited ? '兼容接口未返回已部署脚本' : '此账号暂无应用' }}</td></tr>
    </tbody></table></div>
  </div></section>
  <WorkerCreateDialog v-if="createWorker" :account-id="selectedId" :tasks="tasks" :maintenance="maintenance" @changed="(task, message) => emit('changed', task, message)" @close="createWorker = false"/>
  <ResourceManagerDialog v-if="resourcesOpen" :key="`${selectedId}:${provider}`" :account-id="selectedId" :provider="provider" :tasks="tasks" :disabled="maintenance" @changed="(task,message) => emit('changed',task,message)" @close="resourcesOpen = false"/>
  <QueueManagerDialog v-if="queuesOpen" :key="`${selectedId}:${provider}`" :account-id="selectedId" :provider="provider" :tasks="tasks" :disabled="maintenance" @changed="(task, message) => emit('changed', task, message)" @close="queuesOpen = false"/>
  <WorkerHistoryArchive v-if="historyOpen" :account-id="selectedId" :maintenance="maintenance" @close="historyOpen = false"/>
  <WorkerDetailsDialog v-if="selectedWorker" :key="`${selectedId}:${selectedWorker}`" :account-id="selectedId" :worker-name="selectedWorker" :tasks="tasks" :maintenance="maintenance" @changed="(task, message) => emit('changed', task, message)" @close="selectedWorker = ''"/>
  <PagesCreateDialog v-if="createPages" :account-id="selectedId" :tasks="tasks" :maintenance="maintenance" @changed="(task, message) => emit('changed', task, message)" @close="createPages = false"/>
  <PagesDetailsDialog v-if="selectedPages" :key="`${selectedId}:${selectedPages}`" :account-id="selectedId" :project-name="selectedPages" :tasks="tasks" :maintenance="maintenance" @changed="(task, message) => emit('changed', task, message)" @close="selectedPages = ''"/>
  <EditorDialog v-if="create" title="添加 Cloudflare 账号" :busy="submitting" @close="create = false"><form class="form-stack" @submit.prevent="addAccount"><label>账号名称<input v-model="name" required maxlength="64"/></label><button class="primary" :disabled="submitting || !name.trim()"><Plus :size="18"/>添加</button></form></EditorDialog>
</template>
