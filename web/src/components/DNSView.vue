<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ChevronLeft, ChevronRight, Globe, RefreshCw, Search } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import ErrorNotice from './ErrorNotice.vue'
import type { AccountProfile, DNSRecordPage, DNSZonePage, Task } from '../types'

const props = defineProps<{ accounts: AccountProfile[]; tasks: Task[]; maintenance: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string]; navigateCloudflare: [] }>()
const accountId = ref('legacy'), zoneId = ref(''), zoneSearchDraft = ref(''), zoneSearch = ref(''), recordSearchDraft = ref(''), recordSearch = ref(''), recordType = ref('')
const zones = ref<DNSZonePage>(), records = ref<DNSRecordPage>(), zonePage = ref(1), recordPage = ref(1)
const zoneBusy = ref(false), recordBusy = ref(false), zoneRefreshing = ref(false), recordRefreshing = ref(false), error = ref('')
const account = computed(() => props.accounts.find(item => item.id === accountId.value))
const selectedZone = computed(() => zones.value?.items.find(item => item.id === zoneId.value))
const tasksForAccount = computed(() => props.tasks.filter(task => task.targetId === `account:${accountId.value}`))
const activeTask = computed(() => tasksForAccount.value.find(task => ['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)))
const busy = computed(() => props.maintenance || !!activeTask.value)
const zoneMaxPage = computed(() => Math.max(1, zones.value?.totalPages || 1))
const recordMaxPage = computed(() => Math.max(1, records.value?.totalPages || 1))
let zoneAbort: AbortController | undefined, recordAbort: AbortController | undefined
let zoneGeneration = 0, recordGeneration = 0
const observedTasks = new Map<string, string>()
const pendingRefreshTasks = new Set<string>()

async function loadZones() {
  zoneAbort?.abort()
  const controller = new AbortController(), generation = ++zoneGeneration
  zoneAbort = controller; zoneBusy.value = true; error.value = ''
  try {
    const query = new URLSearchParams({ page: String(zonePage.value) })
    if (zoneSearch.value) query.set('search', zoneSearch.value)
    const result = await api<DNSZonePage>(`cloudflare/accounts/${accountId.value}/zones?${query}`, 'GET', undefined, undefined, controller.signal)
    if (generation !== zoneGeneration) return
    zones.value = result
    if (!result.items.some(zone => zone.id === zoneId.value)) {
      zoneId.value = ''
      records.value = undefined
    }
  } catch (reason) {
    if (generation === zoneGeneration && !(reason instanceof DOMException && reason.name === 'AbortError')) error.value = presentError(reason)
  } finally { if (generation === zoneGeneration) zoneBusy.value = false }
}

async function loadRecords() {
  recordAbort?.abort()
  if (!zoneId.value) { records.value = undefined; return }
  const controller = new AbortController(), generation = ++recordGeneration
  recordAbort = controller; recordBusy.value = true; error.value = ''
  try {
    const query = new URLSearchParams({ page: String(recordPage.value) })
    if (recordSearch.value) query.set('search', recordSearch.value)
    if (recordType.value) query.set('type', recordType.value)
    const result = await api<DNSRecordPage>(`cloudflare/accounts/${accountId.value}/zones/${zoneId.value}/records?${query}`, 'GET', undefined, undefined, controller.signal)
    if (generation !== recordGeneration) return
    records.value = result
  } catch (reason) {
    if (generation === recordGeneration && !(reason instanceof DOMException && reason.name === 'AbortError')) error.value = presentError(reason)
  } finally { if (generation === recordGeneration) recordBusy.value = false }
}

async function refreshZones() {
  if (busy.value || zoneRefreshing.value) return
  zoneRefreshing.value = true; error.value = ''
  try {
    const task = await api<Task>(`cloudflare/accounts/${accountId.value}/zones/refresh`, 'POST', { page: zonePage.value, search: zoneSearch.value })
    pendingRefreshTasks.add(task.taskId)
    emit('changed', task, '区域刷新任务已创建')
  } catch (reason) { error.value = presentError(reason) } finally { zoneRefreshing.value = false }
}

async function refreshRecords() {
  if (busy.value || recordRefreshing.value || !zoneId.value) return
  recordRefreshing.value = true; error.value = ''
  try {
    const task = await api<Task>(`cloudflare/accounts/${accountId.value}/zones/${zoneId.value}/records/refresh`, 'POST', { page: recordPage.value, search: recordSearch.value, type: recordType.value })
    pendingRefreshTasks.add(task.taskId)
    emit('changed', task, 'DNS 记录刷新任务已创建')
  } catch (reason) { error.value = presentError(reason) } finally { recordRefreshing.value = false }
}

function submitZoneSearch() { zoneSearch.value = zoneSearchDraft.value.trim(); zonePage.value = 1; void loadZones() }
function submitRecordSearch() { recordSearch.value = recordSearchDraft.value.trim(); recordPage.value = 1; void loadRecords() }
function chooseZone(id: string) { zoneId.value = id; records.value = undefined; recordPage.value = 1; recordSearchDraft.value = ''; recordSearch.value = ''; recordType.value = ''; void loadRecords() }
function taskState(task: Task) {
  const previous = observedTasks.get(task.taskId)
  observedTasks.set(task.taskId, task.state)
  if (!pendingRefreshTasks.has(task.taskId) || ['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)) return
  pendingRefreshTasks.delete(task.taskId)
  if (task.state !== 'succeeded' || task.targetId !== `account:${accountId.value}`) return
  if (task.kind === 'cloudflare.zones.refresh') void loadZones()
  if (task.kind === 'cloudflare.records.refresh' && task.result?.zoneId === zoneId.value) void loadRecords()
}

watch(() => props.accounts.map(item => `${item.id}:${item.dnsToken?.revision || 0}:${item.dnsToken?.state}`).join('|'), () => {
  if (!props.accounts.some(item => item.id === accountId.value)) accountId.value = props.accounts[0]?.id || ''
  else if (accountId.value) void loadZones()
})
watch(accountId, () => {
  zoneId.value = ''; zones.value = undefined; records.value = undefined; zonePage.value = 1; zoneSearch.value = ''; zoneSearchDraft.value = ''; recordPage.value = 1; recordSearch.value = ''; recordSearchDraft.value = ''; recordType.value = ''
  if (accountId.value) void loadZones()
})
watch(() => props.tasks, next => next.forEach(taskState))
watch(zonePage, () => { if (accountId.value) void loadZones() })
watch(recordPage, () => { if (zoneId.value) void loadRecords() })
onMounted(() => {
  if (!props.accounts.some(item => item.id === accountId.value)) accountId.value = props.accounts[0]?.id || ''
  if (accountId.value) void loadZones()
})
onUnmounted(() => { zoneAbort?.abort(); recordAbort?.abort() })
</script>

<template>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>区域</h2><div class="row dns-toolbar"><select v-model="accountId" aria-label="选择 Cloudflare 账号"><option v-for="item in accounts" :key="item.id" :value="item.id">{{ item.name }}</option></select><button class="icon-button quiet" title="刷新当前区域页" aria-label="刷新当前区域页" :disabled="busy || zoneRefreshing || !account?.dnsToken?.configured" @click="refreshZones"><RefreshCw :size="18"/></button></div></div>
    <dl class="details"><div><dt>账号身份</dt><dd>{{ account?.accountId ? '已固定' : '待验证' }}</dd></div><div><dt>DNS Token</dt><dd>{{ account?.dnsToken?.state === 'verified' ? '已验证' : account?.dnsToken?.state === 'invalid' ? '状态异常' : '未配置' }}</dd></div></dl>
    <p v-if="!account?.dnsToken?.configured" class="notice">该账号尚未配置 DNS API Token。<button class="quiet" @click="emit('navigateCloudflare')">前往 Cloudflare 授权配置</button></p>
    <form v-else class="dns-search" @submit.prevent="submitZoneSearch"><label class="search-input"><Search :size="18"/><input v-model="zoneSearchDraft" aria-label="搜索托管区域" placeholder="按完整域名搜索区域"/></label><button :disabled="busy || zoneBusy"><Search :size="17"/>搜索</button></form>
    <ErrorNotice v-if="error" :message="error"/>
    <div v-if="account?.dnsToken?.configured" class="table-scroll dns-zone-scroll">
      <table class="dns-table"><thead><tr><th>托管区域</th><th>状态</th><th>区域 ID</th></tr></thead><tbody>
        <tr v-for="zone in zones?.items || []" :key="zone.id" :class="{ 'dns-selected-row': zone.id === zoneId }"><td><button class="dns-zone-button" :aria-pressed="zone.id === zoneId" @click="chooseZone(zone.id)">{{ zone.name }}</button></td><td>{{ zone.paused ? '已暂停' : zone.status }}</td><td class="mono">{{ zone.id }}</td></tr>
      </tbody></table>
      <p v-if="!zoneBusy && zones?.items.length === 0" class="empty">{{ zones?.cacheMiss ? '尚无区域缓存，请刷新当前区域页' : '没有匹配的可访问区域' }}</p>
    </div>
    <div v-if="zones?.checkedAt" class="section-title dns-page-footer"><span class="meta">{{ zones.stale ? '缓存需刷新' : '最近读取' }}：{{ new Date(zones.checkedAt).toLocaleString() }} · {{ zones.totalCount }} 个可访问区域<span v-if="zones.truncated"> · 结果达到分页上限</span></span><div class="row"><button class="icon-button quiet" title="上一页" aria-label="上一页" :disabled="zonePage <= 1 || zoneBusy" @click="zonePage--"><ChevronLeft :size="18"/></button><span class="meta">{{ zones.page }} / {{ zoneMaxPage }}</span><button class="icon-button quiet" title="下一页" aria-label="下一页" :disabled="zonePage >= zoneMaxPage || zoneBusy" @click="zonePage++"><ChevronRight :size="18"/></button></div></div>
  </div></section>

  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>{{ selectedZone ? `DNS 记录 · ${selectedZone.name}` : 'DNS 记录' }}</h2><button class="icon-button quiet" title="刷新当前记录页" aria-label="刷新当前记录页" :disabled="busy || recordRefreshing || !selectedZone" @click="refreshRecords"><RefreshCw :size="18"/></button></div>
    <form v-if="selectedZone" class="dns-search dns-record-search" @submit.prevent="submitRecordSearch"><label class="search-input"><Search :size="18"/><input v-model="recordSearchDraft" aria-label="搜索 DNS 名称" placeholder="搜索完整域名"/></label><select v-model="recordType" aria-label="按 DNS 类型筛选"><option value="">全部类型</option><option v-for="type in ['A', 'AAAA', 'CNAME', 'TXT', 'MX', 'NS', 'SRV', 'CAA']" :key="type" :value="type">{{ type }}</option></select><button :disabled="busy || recordBusy"><Search :size="17"/>筛选</button></form>
    <div v-if="selectedZone" class="table-scroll">
      <table class="dns-table"><thead><tr><th>名称</th><th>类型</th><th>内容</th><th>TTL</th><th>代理</th><th v-if="records?.items.some(item => item.priority !== undefined)">优先级</th></tr></thead><tbody>
        <tr v-for="record in records?.items || []" :key="record.id"><td class="mono">{{ record.name }}</td><td>{{ record.type }}</td><td class="dns-content mono" :title="record.content">{{ record.content }}</td><td>{{ record.ttl === 1 ? '自动' : record.ttl }}</td><td>{{ ['A', 'AAAA', 'CNAME'].includes(record.type) ? record.proxied ? '已启用' : '关闭' : '不适用' }}</td><td v-if="records?.items.some(item => item.priority !== undefined)">{{ record.priority ?? '—' }}</td></tr>
      </tbody></table>
      <p v-if="!recordBusy && records?.items.length === 0" class="empty">{{ records?.cacheMiss ? '尚无记录缓存，请刷新当前记录页' : '没有匹配的 DNS 记录' }}</p>
    </div>
    <p v-else class="empty">选择上方区域以查看 DNS 记录。</p>
    <div v-if="records?.checkedAt" class="section-title dns-page-footer"><span class="meta">{{ records.stale ? '缓存需刷新' : '最近读取' }}：{{ new Date(records.checkedAt).toLocaleString() }} · {{ records.totalCount }} 条记录<span v-if="records.truncated"> · 结果达到分页上限</span></span><div class="row"><button class="icon-button quiet" title="上一页" aria-label="上一页" :disabled="recordPage <= 1 || recordBusy" @click="recordPage--"><ChevronLeft :size="18"/></button><span class="meta">{{ records.page }} / {{ recordMaxPage }}</span><button class="icon-button quiet" title="下一页" aria-label="下一页" :disabled="recordPage >= recordMaxPage || recordBusy" @click="recordPage++"><ChevronRight :size="18"/></button></div></div>
  </div></section>
</template>
