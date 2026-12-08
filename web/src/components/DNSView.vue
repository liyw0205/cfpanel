<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ChevronLeft, ChevronRight, Globe, Pencil, Plus, RefreshCw, Search, ShieldCheck, Trash2, X } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import ErrorNotice from './ErrorNotice.vue'
import EditorDialog from './EditorDialog.vue'
import APITokenSettings from './APITokenSettings.vue'
import DNSAdvancedFields from './DNSAdvancedFields.vue'
import { dnsAdvancedForms, dnsAdvancedDraft, validateDNSAdvanced, type DNSAdvancedData } from '../dns-advanced'
import type { AccountProfile, DNSPendingWrite, DNSRecord, DNSRecordPage, DNSZonePage, Task } from '../types'

const props = defineProps<{ accounts: AccountProfile[]; tasks: Task[]; maintenance: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string]; navigateCloudflare: [] }>()
const accountId = ref('legacy'), zoneId = ref(''), zoneSearchDraft = ref(''), zoneSearch = ref(''), recordSearchDraft = ref(''), recordSearch = ref(''), recordType = ref('')
const zones = ref<DNSZonePage>(), records = ref<DNSRecordPage>(), zonePage = ref(1), recordPage = ref(1)
const zoneBusy = ref(false), recordBusy = ref(false), zoneRefreshing = ref(false), recordRefreshing = ref(false), error = ref('')
const zoneRefreshError = ref(''), recordRefreshError = ref('')
const pendingWrites = ref<DNSPendingWrite[]>([]), pendingBusy = ref(false), writeBusy = ref(false), writeError = ref('')
const dialogMode = ref<'create' | 'edit' | 'delete' | 'dismiss' | ''>('')
const editingRecord = ref<DNSRecord>(), dismissingWrite = ref<DNSPendingWrite>(), confirmDismiss = ref(false)
const confirmDelegation = ref(false)
const advanced = ref<DNSAdvancedData>({})
const draft = ref({ type: 'A', name: '', content: '', ttl: 1, proxied: false, priority: 10, caaFlags: 0, caaTag: 'issue', caaValue: '', srvPriority: 10, srvWeight: 5, srvPort: 5060, srvTarget: '' })
const account = computed(() => props.accounts.find(item => item.id === accountId.value))
const selectedZone = computed(() => zones.value?.items.find(item => item.id === zoneId.value))
const zoneWriteState = computed(() => zoneId.value && account.value?.dnsToken?.writeZoneId === zoneId.value ? account.value.dnsToken.writeState : 'unknown')
const tasksForAccount = computed(() => props.tasks.filter(task => task.targetId === `account:${accountId.value}`))
const activeTask = computed(() => tasksForAccount.value.find(task => ['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)))
const busy = computed(() => props.maintenance || !!activeTask.value)
const loadingZones = computed(() => zoneBusy.value || zoneRefreshing.value || activeTask.value?.kind === 'cloudflare.zones.refresh')
const loadingRecords = computed(() => recordBusy.value || recordRefreshing.value || activeTask.value?.kind === 'cloudflare.records.refresh')
const canWrite = computed(() => !!selectedZone.value && account.value?.dnsToken?.state === 'verified' && !busy.value && !writeBusy.value)
const zoneMaxPage = computed(() => Math.max(1, zones.value?.totalPages || 1))
const recordMaxPage = computed(() => Math.max(1, records.value?.totalPages || 1))
const writeTypes = ['A', 'AAAA', 'CNAME', 'TXT', 'MX', 'CAA', 'SRV', 'NS', 'PTR', ...Object.keys(dnsAdvancedForms)]
let zoneAbort: AbortController | undefined, recordAbort: AbortController | undefined, pendingAbort: AbortController | undefined
let zoneGeneration = 0, recordGeneration = 0, pendingGeneration = 0
const observedTasks = new Map<string, string>()
const pendingRefreshTasks = new Map<string, string>()
const pendingWriteTasks = new Set<string>()
const refreshRequests = new Set<AbortController>(), nextAutoRefresh = new Map<string, number>()
const zoneKey = computed(() => JSON.stringify([accountId.value, account.value?.dnsToken?.source, account.value?.dnsToken?.revision, zonePage.value, zoneSearch.value]))
const recordKey = computed(() => JSON.stringify([accountId.value, account.value?.dnsToken?.source, account.value?.dnsToken?.revision, zoneId.value, recordPage.value, recordSearch.value, recordType.value]))
let loadedZoneKey = '', loadedRecordKey = '', disposed = false
let mutationKey = '', mutationFingerprint = ''

async function loadZones() {
  if (disposed) return
  zoneAbort?.abort()
  const controller = new AbortController(), generation = ++zoneGeneration, key = zoneKey.value
  if (!account.value?.dnsToken?.configured) { zones.value = undefined; zoneBusy.value = false; loadedZoneKey = ''; loadedRecordKey = ''; zoneRefreshError.value = ''; chooseZone(''); return }
  if (loadedZoneKey !== key) zoneRefreshError.value = ''
  zoneAbort = controller; zoneBusy.value = true; error.value = ''
  try {
    const query = new URLSearchParams({ page: String(zonePage.value) })
    if (zoneSearch.value) query.set('search', zoneSearch.value)
    const result = await api<DNSZonePage>(`cloudflare/accounts/${accountId.value}/zones?${query}`, 'GET', undefined, undefined, controller.signal)
    if (generation !== zoneGeneration || key !== zoneKey.value) return
    zones.value = result; loadedZoneKey = key
    if (!result.cacheMiss && !result.stale) zoneRefreshError.value = ''
    if (!result.items.some(zone => zone.id === zoneId.value)) {
      chooseZone(result.items[0]?.id || '')
    } else if (loadedRecordKey !== recordKey.value) void loadRecords()
  } catch (reason) {
    if (generation === zoneGeneration && key === zoneKey.value && !(reason instanceof DOMException && reason.name === 'AbortError')) error.value = presentError(reason)
  } finally { if (generation === zoneGeneration) { zoneBusy.value = false; autoRefresh() } }
}

async function loadRecords() {
  if (disposed) return
  recordAbort?.abort()
  const controller = new AbortController(), generation = ++recordGeneration, key = recordKey.value
  if (!zoneId.value) { records.value = undefined; recordBusy.value = false; return }
  if (loadedRecordKey !== key) recordRefreshError.value = ''
  recordAbort = controller; recordBusy.value = true; error.value = ''
  try {
    const query = new URLSearchParams({ page: String(recordPage.value) })
    if (recordSearch.value) query.set('search', recordSearch.value)
    if (recordType.value) query.set('type', recordType.value)
    const result = await api<DNSRecordPage>(`cloudflare/accounts/${accountId.value}/zones/${zoneId.value}/records?${query}`, 'GET', undefined, undefined, controller.signal)
    if (generation !== recordGeneration || key !== recordKey.value) return
    records.value = result; loadedRecordKey = key
    if (!result.cacheMiss && !result.stale) recordRefreshError.value = ''
    void loadPendingWrites()
  } catch (reason) {
    if (generation === recordGeneration && key === recordKey.value && !(reason instanceof DOMException && reason.name === 'AbortError')) error.value = presentError(reason)
  } finally { if (generation === recordGeneration) { recordBusy.value = false; autoRefresh() } }
}

async function loadPendingWrites() {
  pendingAbort?.abort()
  const controller = new AbortController(), generation = ++pendingGeneration
  pendingAbort = controller
  const currentAccount = accountId.value, currentZone = zoneId.value
  if (!currentAccount || !currentZone) { pendingWrites.value = []; pendingBusy.value = false; return }
  pendingBusy.value = true
  try {
    const result = await api<{ items: DNSPendingWrite[] }>(`cloudflare/accounts/${currentAccount}/zones/${currentZone}/records/pending`, 'GET', undefined, undefined, controller.signal)
    if (generation === pendingGeneration && currentAccount === accountId.value && currentZone === zoneId.value) pendingWrites.value = result.items
  } catch (reason) {
    if (generation === pendingGeneration && currentAccount === accountId.value && currentZone === zoneId.value && !(reason instanceof DOMException && reason.name === 'AbortError')) error.value = presentError(reason)
  } finally { if (generation === pendingGeneration) pendingBusy.value = false }
}

async function refreshPage(kind: 'zones' | 'records', automatic: boolean) {
  const isZones = kind === 'zones', refreshing = isZones ? zoneRefreshing : recordRefreshing, notice = isZones ? zoneRefreshError : recordRefreshError
  if (disposed || busy.value || zoneRefreshing.value || recordRefreshing.value || !account.value?.dnsToken?.configured || !isZones && !zoneId.value) return
  const key = isZones ? zoneKey.value : recordKey.value, currentAccount = accountId.value
  const path = `cloudflare/accounts/${currentAccount}/zones${isZones ? '' : `/${zoneId.value}/records`}/refresh`
  const body = isZones ? { page: zonePage.value, search: zoneSearch.value, automatic } : { page: recordPage.value, search: recordSearch.value, type: recordType.value, automatic }
  const controller = new AbortController(), timeout = setTimeout(() => controller.abort(), 10000)
  refreshRequests.add(controller)
  refreshing.value = true; error.value = ''; notice.value = ''
  nextAutoRefresh.set(key, Date.now() + 60000)
  try {
    const task = await api<Task>(path, 'POST', body, undefined, controller.signal)
    if (disposed) return
    pendingRefreshTasks.set(task.taskId, key)
    emit('changed', task, automatic ? undefined : isZones ? '区域刷新任务已创建' : 'DNS 记录刷新任务已创建')
    const latest = props.tasks.find(item => item.taskId === task.taskId)
    taskState(latest && !['queued', 'running', 'waiting_user', 'cancelling'].includes(latest.state) ? latest : task)
  } catch (reason) {
    if (!disposed && key === (isZones ? zoneKey.value : recordKey.value)) {
      notice.value = isZones ? '区域暂未更新，可重试刷新。' : 'DNS 记录暂未更新，可重试刷新。'
      if (!automatic) error.value = presentError(reason)
    }
  } finally { clearTimeout(timeout); refreshRequests.delete(controller); refreshing.value = false; autoRefresh() }
}
function refreshZones() { return refreshPage('zones', false) }
function refreshRecords() { return refreshPage('records', false) }
function autoRefresh() {
  if (disposed || document.visibilityState !== 'visible' || busy.value || pendingRefreshTasks.size || zoneBusy.value || recordBusy.value || zoneRefreshing.value || recordRefreshing.value || !account.value?.accountId || !['verified', 'unverified'].includes(account.value?.dnsToken?.state || '')) return
  if (loadedZoneKey === zoneKey.value && (zones.value?.cacheMiss || zones.value?.stale) && Date.now() >= (nextAutoRefresh.get(zoneKey.value) || 0)) {
    void refreshPage('zones', true)
  } else if (zoneId.value && loadedRecordKey === recordKey.value && (records.value?.cacheMiss || records.value?.stale) && Date.now() >= (nextAutoRefresh.get(recordKey.value) || 0)) {
    void refreshPage('records', true)
  }
}

function submitZoneSearch() { zoneSearch.value = zoneSearchDraft.value.trim(); zonePage.value = 1; void loadZones() }
function submitRecordSearch() { recordSearch.value = recordSearchDraft.value.trim(); recordPage.value = 1; void loadRecords() }
function chooseZone(id: string) { closeDialog(); pendingAbort?.abort(); pendingGeneration++; pendingWrites.value = []; pendingBusy.value = false; zoneId.value = id; records.value = undefined; recordRefreshError.value = ''; recordPage.value = 1; recordSearchDraft.value = ''; recordSearch.value = ''; recordType.value = ''; void loadRecords() }
function taskState(task: Task) {
  const previousState = observedTasks.get(task.taskId)
  observedTasks.set(task.taskId, task.state)
  if (['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)) return
  const completedObservedTask = !!previousState && ['queued', 'running', 'waiting_user', 'cancelling'].includes(previousState)
  const refreshKey = pendingRefreshTasks.get(task.taskId)
  if (pendingRefreshTasks.delete(task.taskId) || completedObservedTask && ['cloudflare.zones.refresh', 'cloudflare.records.refresh'].includes(task.kind)) {
    if (task.state !== 'succeeded' && refreshKey === (task.kind === 'cloudflare.zones.refresh' ? zoneKey.value : recordKey.value)) {
      if (task.kind === 'cloudflare.zones.refresh') zoneRefreshError.value = '区域暂未更新，可重试刷新。'
      else recordRefreshError.value = 'DNS 记录暂未更新，可重试刷新。'
    }
    if (task.state === 'succeeded' && task.targetId === `account:${accountId.value}`) {
      if (task.kind === 'cloudflare.zones.refresh') void loadZones()
      if (task.kind === 'cloudflare.records.refresh' && task.result?.zoneId === zoneId.value) void loadRecords()
    }
    return
  }
  const localWrite = pendingWriteTasks.delete(task.taskId)
  if ((!localWrite && !(completedObservedTask && task.kind.startsWith('cloudflare.records.'))) || task.targetId !== `account:${accountId.value}` || task.result?.zoneId && task.result.zoneId !== zoneId.value) return
  void loadPendingWrites()
  if (task.state === 'succeeded' && task.result?.needsReview !== true && task.result?.cacheRefreshed !== false) {
    if (task.result?.viewSearch !== undefined && (task.result.viewSearch !== recordSearch.value.toLowerCase() || task.result.viewType !== recordType.value)) {
      void refreshRecords()
      return
    }
    if (typeof task.result?.viewPage === 'number') recordPage.value = task.result.viewPage
    void loadRecords()
  }
}

watch(() => props.accounts.map(item => `${item.id}:${item.dnsToken?.source}:${item.dnsToken?.revision || 0}:${item.dnsToken?.state}:${item.dnsToken?.writeState || 'unknown'}:${item.dnsToken?.writeCheckedAt || ''}`).join('|'), () => {
  if (!props.accounts.some(item => item.id === accountId.value)) accountId.value = props.accounts[0]?.id || ''
  else if (accountId.value) void loadZones()
})
watch(accountId, () => {
  closeDialog(); recordAbort?.abort(); pendingAbort?.abort(); recordGeneration++; pendingGeneration++; recordBusy.value = false; pendingBusy.value = false
  loadedZoneKey = ''; loadedRecordKey = ''; zoneRefreshError.value = ''; recordRefreshError.value = ''
  zoneId.value = ''; zones.value = undefined; records.value = undefined; pendingWrites.value = []; zonePage.value = 1; zoneSearch.value = ''; zoneSearchDraft.value = ''; recordPage.value = 1; recordSearch.value = ''; recordSearchDraft.value = ''; recordType.value = ''
  if (accountId.value) void loadZones()
})
watch(() => props.tasks, next => next.forEach(taskState))
watch(busy, value => { if (!value) autoRefresh() })
watch(zonePage, () => { if (accountId.value) void loadZones() })
watch(recordPage, () => { if (zoneId.value) void loadRecords() })
watch(recordType, () => { if (zoneId.value) submitRecordSearch() })
watch(() => draft.value.proxied, enabled => { if (enabled) draft.value.ttl = 1 })
watch(() => draft.value.type, type => {
  advanced.value = dnsAdvancedDraft(type, editingRecord.value?.type === type ? editingRecord.value.data : {})
  if (type === 'MX' && draft.value.priority < 0) draft.value.priority = 10
  if (type !== 'A' && type !== 'AAAA' && type !== 'CNAME') draft.value.proxied = false
})
watch(() => [draft.value.name, draft.value.content], () => { confirmDelegation.value = false })
onMounted(() => {
  document.addEventListener('visibilitychange', autoRefresh)
  props.tasks.forEach(task => observedTasks.set(task.taskId, task.state))
  if (!props.accounts.some(item => item.id === accountId.value)) accountId.value = props.accounts[0]?.id || ''
  if (accountId.value) void loadZones()
})
onUnmounted(() => { disposed = true; zoneGeneration++; recordGeneration++; pendingGeneration++; zoneAbort?.abort(); recordAbort?.abort(); pendingAbort?.abort(); refreshRequests.forEach(controller => controller.abort()); document.removeEventListener('visibilitychange', autoRefresh) })

function closeDialog() {
  confirmDelegation.value = false
  dialogMode.value = ''; writeError.value = ''; editingRecord.value = undefined; dismissingWrite.value = undefined
  draft.value.content = ''
}

function openCreate() {
  editingRecord.value = undefined
  writeError.value = ''
  draft.value = { type: writeTypes.includes(recordType.value) ? recordType.value : 'A', name: '', content: '', ttl: 1, proxied: false, priority: 10, caaFlags: 0, caaTag: 'issue', caaValue: '', srvPriority: 10, srvWeight: 5, srvPort: 5060, srvTarget: '' }
  dialogMode.value = 'create'
  advanced.value = dnsAdvancedDraft(draft.value.type)
}

function openEdit(record: DNSRecord) {
  if (record.readOnly || !record.fingerprint) return
  editingRecord.value = record
  confirmDelegation.value = false
  writeError.value = ''
  const data = record.data || {}
  draft.value = {
    type: record.type, name: record.name, content: record.content, ttl: record.ttl, proxied: record.proxied, priority: record.priority ?? 10,
    caaFlags: typeof data.flags === 'number' ? data.flags : 0,
    caaTag: typeof data.tag === 'string' ? data.tag : 'issue',
    caaValue: typeof data.value === 'string' ? data.value : '',
    srvPriority: typeof data.priority === 'number' ? data.priority : 10,
    srvWeight: typeof data.weight === 'number' ? data.weight : 5,
    srvPort: typeof data.port === 'number' ? data.port : 5060,
    srvTarget: typeof data.target === 'string' ? data.target : '',
  }
  dialogMode.value = 'edit'
  advanced.value = dnsAdvancedDraft(record.type, data)
}

function openDelete(record: DNSRecord) {
  if (record.readOnly || !record.fingerprint) return
  editingRecord.value = record
  writeError.value = ''
  dialogMode.value = 'delete'
}

function makeIdempotencyKey() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('')
}

async function submitWrite() {
  if (!canWrite.value || !selectedZone.value || !['create', 'edit', 'delete'].includes(dialogMode.value)) return
  const action = dialogMode.value
  if (action !== 'delete') {
    const validation = validateStructuredDraft()
    if (validation) { writeError.value = validation; return }
    if (action === 'edit' && draft.value.type === 'NS' && !confirmDelegation.value) return
  }
  const page = recordPage.value, search = recordSearch.value, filterType = recordType.value
  const body: Record<string, unknown> = { page, search, filterType }
  let path = `cloudflare/accounts/${accountId.value}/zones/${zoneId.value}/records`
  let method = 'POST'
  if (action === 'create' || action === 'edit') {
    const input: Record<string, unknown> = { type: draft.value.type, name: draft.value.name, ttl: draft.value.ttl, proxied: draft.value.proxied }
    if (draft.value.type === 'CAA') input.data = { flags: draft.value.caaFlags, tag: draft.value.caaTag, value: draft.value.caaValue }
    else if (draft.value.type === 'SRV') input.data = { priority: draft.value.srvPriority, weight: draft.value.srvWeight, port: draft.value.srvPort, target: draft.value.srvTarget }
    else if (dnsAdvancedForms[draft.value.type]) input.data = { ...advanced.value }
    else input.content = draft.value.content
    if (draft.value.type === 'MX' || draft.value.type === 'URI') input.priority = draft.value.priority
    body.input = input
  }
  if (action === 'edit' && editingRecord.value) {
    method = 'PATCH'
    path += `/${editingRecord.value.id}`
    body.expectedFingerprint = editingRecord.value.fingerprint
  } else if (action === 'delete' && editingRecord.value) {
    method = 'DELETE'
    path += `/${editingRecord.value.id}`
    body.expectedFingerprint = editingRecord.value.fingerprint
    body.confirm = true
  }
  const fingerprint = JSON.stringify([method, path, body])
  if (!mutationKey || mutationFingerprint !== fingerprint) { mutationKey = makeIdempotencyKey(); mutationFingerprint = fingerprint }
  writeBusy.value = true; writeError.value = ''
  try {
    const task = await api<Task>(path, method, body, mutationKey)
    mutationKey = ''; mutationFingerprint = ''
    pendingWriteTasks.add(task.taskId)
    emit('changed', task, action === 'delete' ? 'DNS 删除任务已创建' : action === 'edit' ? 'DNS 修改任务已创建' : 'DNS 创建任务已创建')
    dialogMode.value = ''
    if (!['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)) taskState(task)
  } catch (reason) { writeError.value = presentError(reason) }
  finally { writeBusy.value = false }
}

async function verifyPending(item: DNSPendingWrite) {
  if (busy.value) return
  writeBusy.value = true; error.value = ''
  try {
    const task = await api<Task>(`cloudflare/accounts/${accountId.value}/zones/${item.zoneId}/records/pending/${item.id}/verify`, 'POST', {})
    pendingWriteTasks.add(task.taskId)
    emit('changed', task, 'DNS 写入只读核验任务已创建')
    if (!['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)) taskState(task)
  } catch (reason) { error.value = presentError(reason) }
  finally { writeBusy.value = false }
}

function openDismiss(item: DNSPendingWrite) {
  dismissingWrite.value = item
  confirmDismiss.value = false
  writeError.value = ''
  dialogMode.value = 'dismiss'
}

async function dismissPending() {
  const item = dismissingWrite.value
  if (!item || !confirmDismiss.value || busy.value) return
  writeBusy.value = true; writeError.value = ''
  try {
    const task = await api<Task>(`cloudflare/accounts/${accountId.value}/zones/${item.zoneId}/records/pending/${item.id}/dismiss`, 'POST', { confirm: true })
    pendingWriteTasks.add(task.taskId)
    emit('changed', task, 'DNS 本地核验锁解除任务已创建')
    dialogMode.value = ''
    dismissingWrite.value = undefined
    if (!['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)) taskState(task)
  } catch (reason) { writeError.value = presentError(reason) }
  finally { writeBusy.value = false }
}

function recordSummary(record: DNSRecord) {
  if (record.type === 'CAA' && record.data) {
    const value = typeof record.data.value === 'string' ? record.data.value : ''
    return `flags ${record.data.flags ?? '—'} · ${record.data.tag ?? '—'} · ${value || '空值'}`
  }
  if (record.type === 'SRV' && record.data) return `${record.data.priority ?? '—'} · ${record.data.weight ?? '—'} · ${record.data.port ?? '—'} · ${record.data.target ?? '—'}`
  if (record.data && dnsAdvancedForms[record.type]) return dnsAdvancedForms[record.type]!.map(field => `${field.label}: ${record.data![field.key] ?? '—'}`).join(' · ')
  if (record.content) return record.content
  const detail = record.data || record.settings || record.meta || record.extra
  if (detail) {
    const summary = JSON.stringify(detail)
    return summary.length > 240 ? `${summary.slice(0, 237)}...` : summary
  }
  return '—'
}

function fullDraftName() {
  const zone = selectedZone.value?.name || ''
  let name = draft.value.name.trim().toLowerCase()
  if (name === '@') return zone
  const absolute = name.endsWith('.')
  if (absolute) name = name.slice(0, -1)
  if (!absolute && name !== zone && !name.endsWith(`.${zone}`)) name += `.${zone}`
  return name
}

function validateStructuredDraft() {
  const type = draft.value.type
  if (!['CAA', 'SRV', 'NS', 'PTR'].includes(type) && !dnsAdvancedForms[type]) return ''
  const name = fullDraftName(), zone = selectedZone.value?.name || ''
  const labels = name.replace(/^\*\./, '').split('.')
  if (!draft.value.name.trim() || name.length > 253 || (name !== zone && !name.endsWith(`.${zone}`)) || labels.some(label => !/^[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?$/.test(label))) return '请输入当前区域内的有效记录名称'
  const validTarget = (value: string) => {
    const target = value.trim().toLowerCase().replace(/\.$/, '')
    return target.length > 0 && target.length <= 253 && target.split('.').every(label => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))
  }
  if (type === 'NS' && (name === zone || name.startsWith('*.'))) return 'NS 仅支持子域委派，不能修改区域根或通配名称'
  if (type === 'NS' && !validTarget(draft.value.content)) return '请输入有效的 Nameserver 域名'
  if (type === 'PTR' && !validTarget(draft.value.content)) return '请输入有效的 PTR 目标域名'
  if (type === 'URI' && (!Number.isInteger(draft.value.priority) || draft.value.priority < 0 || draft.value.priority > 65535)) return 'URI 优先级须为 0 至 65535 的整数'
  if (dnsAdvancedForms[type]) return validateDNSAdvanced(type, name, advanced.value)
  if (type === 'SRV') {
    if (name.startsWith('*.') || !labels.slice(0, 2).every(label => /^_[a-z0-9](?:[a-z0-9-]{0,60}[a-z0-9])?$/.test(label)) || !(labels.slice(2).join('.') === zone || labels.slice(2).join('.').endsWith(`.${zone}`))) return 'SRV 名称须以 _service._proto 开头并位于当前区域内'
    if (![draft.value.srvPriority, draft.value.srvWeight, draft.value.srvPort].every(value => Number.isInteger(value) && value >= 0 && value <= 65535)) return 'SRV 数值须为 0 至 65535 的整数'
    if (draft.value.srvTarget.trim() !== '.' && !validTarget(draft.value.srvTarget)) return '请输入有效的 Target 域名或 .'
  }
  if (type === 'CAA' && (!Number.isInteger(draft.value.caaFlags) || draft.value.caaFlags < 0 || draft.value.caaFlags > 255 || new TextEncoder().encode(draft.value.caaValue).length > 8192 || draft.value.caaValue.includes('\0'))) return 'CAA Flags 须为 0 至 255 的整数，Value 不得超过 8192 字节或包含空字符'
  return ''
}

function readOnlyMessage(record: DNSRecord) {
  const messages: Record<string, string> = {
    unsupported_record_type: '记录类型暂不支持编辑',
    unsupported_record_data: '记录包含尚未支持的数据字段',
    record_fields_exceed_limit: '记录字段超出安全展示上限',
    unsupported_record_settings: '记录包含尚未支持的设置',
    record_metadata_requires_review: '记录元数据需要人工核对',
    unknown_record_fields: 'Cloudflare 返回了尚未识别的字段',
    zone_apex_nameserver_managed_by_cloudflare: '区域根 NS 由 Cloudflare 管理',
    unsupported_nameserver_target: 'NS 目标无法安全识别',
  }
  return messages[record.readOnlyReason || ''] || '记录处于只读保护'
}

const dialogTitle = computed(() => {
  if (!dialogMode.value) return 'DNS 记录'
  return { create: '新增 DNS 记录', edit: '编辑 DNS 记录', delete: '删除 DNS 记录', dismiss: '解除待核验状态' }[dialogMode.value]
})
</script>

<template>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>区域</h2><div class="row dns-toolbar"><APITokenSettings :account-id="accountId" service="dns" :tasks="tasks" :maintenance="maintenance" @changed="(task, message) => emit('changed', task, message)"/><select v-model="accountId" aria-label="选择 Cloudflare 账号"><option v-for="item in accounts" :key="item.id" :value="item.id">{{ item.name }}</option></select><button class="icon-button quiet" title="刷新当前区域页" aria-label="刷新当前区域页" :disabled="busy || zoneRefreshing || !account?.dnsToken?.configured" @click="refreshZones"><RefreshCw :size="18"/></button></div></div>
    <dl class="details"><div><dt>账号身份</dt><dd>{{ account?.accountId ? '已固定' : '待验证' }}</dd></div><div><dt>DNS Token</dt><dd>{{ account?.dnsToken?.source === 'global' ? '全局 · ' : '' }}{{ account?.dnsToken?.state === 'verified' ? '已验证' : account?.dnsToken?.state === 'unverified' ? '待核验 DNS 权限' : account?.dnsToken?.state === 'invalid' ? '状态异常' : '未配置' }}</dd></div><div><dt>当前区域写入权限</dt><dd>{{ zoneWriteState === 'verified' ? '已验证' : zoneWriteState === 'forbidden' ? '缺少 DNS Edit' : '尚未核验' }}</dd></div></dl>
    <p v-if="!account?.dnsToken?.configured" class="notice">当前账号没有可用 DNS Token。<button class="quiet" @click="emit('navigateCloudflare')">设置全局 Token</button></p>
    <form v-else class="dns-search" @submit.prevent="submitZoneSearch"><label class="search-input"><Search :size="18"/><input v-model="zoneSearchDraft" aria-label="搜索托管区域" placeholder="按完整域名搜索区域"/></label><button :disabled="busy || zoneBusy"><Search :size="17"/>搜索</button></form>
    <ErrorNotice v-if="error" :error="error"/>
    <div v-if="account?.dnsToken?.configured" class="table-scroll dns-zone-scroll">
      <table class="dns-table"><thead><tr><th>托管区域</th><th>状态</th><th>区域 ID</th></tr></thead><tbody>
        <tr v-for="zone in zones?.items || []" :key="zone.id" :class="{ 'dns-selected-row': zone.id === zoneId }"><td><button class="dns-zone-button" :aria-pressed="zone.id === zoneId" @click="chooseZone(zone.id)">{{ zone.name }}</button></td><td>{{ zone.paused ? '已暂停' : zone.status }}</td><td class="mono">{{ zone.id }}</td></tr>
      </tbody></table>
      <p v-if="loadingZones" class="meta" role="status">正在加载区域…</p>
      <p v-else-if="zoneRefreshError" class="notice" role="status">{{ zoneRefreshError }}</p>
      <p v-else-if="zones?.items.length === 0" class="empty">{{ zones?.cacheMiss ? '正在等待加载区域' : '没有匹配的可访问区域' }}</p>
    </div>
    <div v-if="zones?.checkedAt" class="section-title dns-page-footer"><span class="meta">{{ zones.stale ? '缓存需刷新' : '最近读取' }}：{{ new Date(zones.checkedAt).toLocaleString() }} · {{ zones.totalCount }} 个可访问区域<span v-if="zones.truncated"> · 结果达到分页上限</span></span><div class="row"><button class="icon-button quiet" title="上一页" aria-label="上一页" :disabled="zonePage <= 1 || zoneBusy" @click="zonePage--"><ChevronLeft :size="18"/></button><span class="meta">{{ zones.page }} / {{ zoneMaxPage }}</span><button class="icon-button quiet" title="下一页" aria-label="下一页" :disabled="zonePage >= zoneMaxPage || zoneBusy" @click="zonePage++"><ChevronRight :size="18"/></button></div></div>
  </div></section>

  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>{{ selectedZone ? `DNS 记录 · ${selectedZone.name}` : 'DNS 记录' }}</h2><div class="row"><button v-if="selectedZone" :disabled="!canWrite" @click="openCreate"><Plus :size="18"/>新增记录</button><button class="icon-button quiet" title="刷新当前记录页" aria-label="刷新当前记录页" :disabled="busy || recordRefreshing || !selectedZone" @click="refreshRecords"><RefreshCw :size="18"/></button></div></div>
    <form v-if="selectedZone" class="dns-search dns-record-search" @submit.prevent="submitRecordSearch"><label class="search-input"><Search :size="18"/><input v-model="recordSearchDraft" aria-label="搜索 DNS 名称" placeholder="搜索完整域名"/></label><select v-model="recordType" aria-label="按 DNS 类型筛选"><option value="">全部类型</option><option v-for="type in writeTypes" :key="type" :value="type">{{ type }}</option></select><button :disabled="busy || recordBusy"><Search :size="17"/>筛选</button></form>
    <div v-if="pendingWrites.length" class="dns-pending-list" aria-label="待核验 DNS 写入">
      <article v-for="item in pendingWrites" :key="item.id" class="dns-pending-row">
        <div><strong>{{ item.name }}</strong><span class="meta">{{ item.type }} · {{ item.operation === 'create' ? '创建' : item.operation === 'update' ? '修改' : '删除' }} · 结果待核验</span></div>
        <div class="row"><button class="icon-button quiet" title="只读核验此操作" aria-label="只读核验此操作" :disabled="busy || writeBusy || account?.dnsToken?.state !== 'verified'" @click="verifyPending(item)"><ShieldCheck :size="18"/></button><button class="icon-button quiet danger" title="确认已手动核验并解除本地保护" aria-label="确认已手动核验并解除本地保护" :disabled="busy || writeBusy" @click="openDismiss(item)"><X :size="18"/></button></div>
      </article>
    </div>
    <p v-if="pendingBusy" class="meta">正在读取待核验操作…</p>
    <div v-if="selectedZone" class="table-scroll">
      <table class="dns-table"><thead><tr><th>名称</th><th>类型</th><th>内容</th><th>TTL</th><th>代理</th><th v-if="records?.items.some(item => item.priority !== undefined)">优先级</th><th>操作</th></tr></thead><tbody>
        <tr v-for="record in records?.items || []" :key="record.id"><td class="mono">{{ record.name }}</td><td>{{ record.type }}</td><td class="dns-content mono" :title="recordSummary(record)">{{ recordSummary(record) }}</td><td>{{ record.ttl === 1 ? '自动' : record.ttl }}</td><td>{{ ['A', 'AAAA', 'CNAME'].includes(record.type) ? record.proxied ? '已启用' : '关闭' : '不适用' }}</td><td v-if="records?.items.some(item => item.priority !== undefined)">{{ record.priority ?? '—' }}</td><td><div v-if="writeTypes.includes(record.type)" class="row dns-record-actions"><button class="icon-button quiet" :title="record.readOnly ? readOnlyMessage(record) : !record.fingerprint ? '请先刷新记录' : '编辑记录'" aria-label="编辑记录" :disabled="!canWrite || record.readOnly || !record.fingerprint" @click="openEdit(record)"><Pencil :size="17"/></button><button class="icon-button quiet danger" :title="record.readOnly ? readOnlyMessage(record) : '删除记录'" aria-label="删除记录" :disabled="!canWrite || record.readOnly || !record.fingerprint" @click="openDelete(record)"><Trash2 :size="17"/></button><span v-if="record.readOnly" class="meta" :title="readOnlyMessage(record)">只读</span></div><span v-else class="meta" :title="readOnlyMessage(record)">只读</span></td></tr>
      </tbody></table>
      <p v-if="loadingRecords" class="meta" role="status">正在加载 DNS 记录…</p>
      <p v-else-if="recordRefreshError" class="notice" role="status">{{ recordRefreshError }}</p>
      <p v-else-if="records?.items.length === 0" class="empty">{{ records?.cacheMiss ? '正在等待加载 DNS 记录' : '没有匹配的 DNS 记录' }}</p>
    </div>
    <p v-else class="empty">选择上方区域以查看 DNS 记录。</p>
    <div v-if="records?.checkedAt" class="section-title dns-page-footer"><span class="meta">{{ records.stale ? '缓存需刷新' : '最近读取' }}：{{ new Date(records.checkedAt).toLocaleString() }} · {{ records.totalCount }} 条记录<span v-if="records.truncated"> · 结果达到分页上限</span></span><div class="row"><button class="icon-button quiet" title="上一页" aria-label="上一页" :disabled="recordPage <= 1 || recordBusy" @click="recordPage--"><ChevronLeft :size="18"/></button><span class="meta">{{ records.page }} / {{ recordMaxPage }}</span><button class="icon-button quiet" title="下一页" aria-label="下一页" :disabled="recordPage >= recordMaxPage || recordBusy" @click="recordPage++"><ChevronRight :size="18"/></button></div></div>
  </div></section>

  <EditorDialog v-if="dialogMode" :title="dialogTitle" :busy="writeBusy" @close="closeDialog">
    <p class="meta">{{ account?.name }} · {{ selectedZone?.name }}</p>
    <form v-if="dialogMode === 'create' || dialogMode === 'edit'" class="form-stack" @submit.prevent="submitWrite">
      <label>记录类型<select v-model="draft.type" :disabled="dialogMode === 'edit'"><option v-for="type in writeTypes" :key="type" :value="type">{{ type }}</option></select></label>
      <label>名称<input v-model="draft.name" required maxlength="253" spellcheck="false" :placeholder="draft.type === 'SRV' ? '_sip._tcp 或完整域名' : '@、www 或完整域名'"/></label>
      <template v-if="draft.type === 'CAA'"><label>Flags<input v-model.number="draft.caaFlags" type="number" min="0" max="255" required/></label><label>Tag<select v-model="draft.caaTag"><option value="issue">issue</option><option value="issuewild">issuewild</option><option value="iodef">iodef</option></select></label><label>Value<input v-model="draft.caaValue" maxlength="8192" spellcheck="false" placeholder="CA 域名或留空以禁止签发"/></label></template>
      <template v-else-if="draft.type === 'SRV'"><label>Priority<input v-model.number="draft.srvPriority" type="number" min="0" max="65535" required/></label><label>Weight<input v-model.number="draft.srvWeight" type="number" min="0" max="65535" required/></label><label>Port<input v-model.number="draft.srvPort" type="number" min="0" max="65535" required/></label><label>Target<input v-model="draft.srvTarget" required spellcheck="false" placeholder="sip.example.net 或 ."/></label></template>
      <DNSAdvancedFields v-else-if="dnsAdvancedForms[draft.type]" v-model="advanced" :type="draft.type"/>
      <label v-else-if="draft.type === 'TXT'">文本内容<textarea v-model="draft.content" required maxlength="8192" rows="4" spellcheck="false"/></label>
      <label v-else-if="draft.type === 'A' || draft.type === 'AAAA'">IP 地址<input v-model="draft.content" required spellcheck="false" :placeholder="draft.type === 'A' ? '203.0.113.10' : '2001:db8::10'"/></label>
      <label v-else>{{ draft.type === 'NS' ? 'Nameserver' : '目标域名' }}<input v-model="draft.content" required spellcheck="false" placeholder="target.example.net"/></label>
      <label>TTL<select v-model.number="draft.ttl" :disabled="draft.proxied"><option :value="1">自动</option><option :value="60">1 分钟</option><option :value="120">2 分钟</option><option :value="300">5 分钟</option><option :value="600">10 分钟</option><option :value="900">15 分钟</option><option :value="1800">30 分钟</option><option :value="3600">1 小时</option><option :value="7200">2 小时</option><option :value="18000">5 小时</option><option :value="43200">12 小时</option><option :value="86400">1 天</option></select></label>
      <label v-if="draft.type === 'MX' || draft.type === 'URI'">优先级<input v-model.number="draft.priority" type="number" min="0" max="65535" required/></label>
      <label v-if="['A', 'AAAA', 'CNAME'].includes(draft.type)" class="check-label"><input v-model="draft.proxied" type="checkbox"/>启用 Cloudflare 代理</label>
      <template v-if="draft.type === 'NS' && dialogMode === 'edit'">
        <p class="notice">委派变更会影响子域及其下级域名的解析。{{ editingRecord?.name }} → {{ fullDraftName() }} · {{ draft.content }}</p>
        <label class="check-label"><input v-model="confirmDelegation" type="checkbox"/>确认修改此子域的 NS 委派</label>
      </template>
      <ErrorNotice :error="writeError"/>
      <div class="form-actions"><button class="primary" :disabled="writeBusy || !canWrite || (dialogMode === 'edit' && draft.type === 'NS' && !confirmDelegation)"><Plus v-if="dialogMode === 'create'" :size="18"/><Pencil v-else :size="18"/>{{ dialogMode === 'create' ? '创建并核验' : '保存并核验' }}</button></div>
    </form>
    <template v-else-if="dialogMode === 'delete'">
      <p>确认删除 {{ editingRecord?.name }}（{{ editingRecord?.type }} · {{ editingRecord ? recordSummary(editingRecord) : '' }}）？CFPanel 会先核对记录指纹，再向 Cloudflare 提交删除并读取结果。</p>
      <p v-if="editingRecord?.type === 'NS'" class="notice">删除此 NS 将移除一个委派目标，可能中断该子域及其下级域名的解析。</p>
      <ErrorNotice :error="writeError"/>
      <div class="form-actions"><button class="danger" :disabled="writeBusy || !canWrite" @click="submitWrite"><Trash2 :size="18"/>确认删除</button><button class="quiet" :disabled="writeBusy" @click="dialogMode = ''">取消</button></div>
    </template>
    <template v-else-if="dialogMode === 'dismiss' && dismissingWrite">
      <p class="notice">这只会解除本机待核验保护，不会修改 Cloudflare DNS。仅在你已确认 Cloudflare 上没有尚未完成的变更时继续。</p>
      <p class="mono">{{ dismissingWrite.name }} · {{ dismissingWrite.type }}</p>
      <label class="check-label"><input v-model="confirmDismiss" type="checkbox"/>我已手动核对远端记录状态</label>
      <ErrorNotice :error="writeError"/>
      <div class="form-actions"><button class="danger" :disabled="writeBusy || !confirmDismiss || busy" @click="dismissPending"><ShieldCheck :size="18"/>解除本地保护</button><button class="quiet" :disabled="writeBusy" @click="dialogMode = ''">返回</button></div>
    </template>
  </EditorDialog>
</template>
