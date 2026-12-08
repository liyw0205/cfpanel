<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { ArrowLeft, ArrowRight, Download, Eye, FileArchive, RefreshCw, Search, ShieldCheck, Trash2, Upload, X } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import { downloadResourceContent } from '../resourceContent'
import { r2Readable, r2ReadLabel, type R2Object, type R2ObjectsPage, type R2ObjectPreview } from '../r2Content'
import type { ManagedResource } from '../appTypes'
import type { Task } from '../types'
import { activeTaskStates } from '../taskFeedback'
import ResourceR2MutationPane from './ResourceR2MutationPane.vue'

const props = defineProps<{ accountId: string; entry: ManagedResource; tasks: Task[]; disabled?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; changed: [task: Task, message: string]; reload: [] }>()
const mutation = ref<'write' | 'delete' | 'import' | undefined>(props.entry.r2Intent?.mode), initial = ref<R2Object>(), mutationBusy = ref(false)
const prefix = ref(''), appliedPrefix = ref(''), cursors = ref<string[]>([]), currentCursor = ref(''), nextCursor = ref('')
const items = ref<R2Object[]>([]), selected = ref<R2Object>(), preview = ref<R2ObjectPreview>(), loaded = ref(false), operation = ref('')
const busy = computed(() => !!operation.value || mutationBusy.value)
const mutationLocked = computed(() => busy.value || props.disabled || !!props.entry.r2Intent || props.tasks.some(t => t.kind.startsWith('apps.resources.r2.') && t.targetId === `account:${props.accountId}` && (!t.result?.entryId || t.result.entryId === props.entry.id) && activeTaskStates.includes(t.state)))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/resources/managed/${encodeURIComponent(props.entry.id)}/r2`
let controller: AbortController | undefined, disposed = false
watch(busy, next => emit('busy', next), { immediate: true })
function query(values: Record<string, string> = {}) { return new URLSearchParams({ revision: String(props.entry.revision), ...values }) }
async function run(label: string, work: (signal: AbortSignal) => Promise<void>) {
  if (busy.value) return
  controller = new AbortController()
  const signal = controller.signal
  operation.value = label
  try { await work(signal) }
  catch (cause) { if (!disposed && !signal.aborted) reportError(cause) }
  finally { if (!disposed) operation.value = '' }
}
async function list(direction: 'search' | 'refresh' | 'next' | 'previous') {
  const wasLoaded = loaded.value
  const targetPrefix = direction === 'search' ? prefix.value : appliedPrefix.value
  const targetCursor = direction === 'next' ? nextCursor.value : direction === 'previous' ? cursors.value.at(-1) || '' : ''
  const history = direction === 'next' ? [...cursors.value, currentCursor.value] : direction === 'previous' ? cursors.value.slice(0, -1) : []
  await run('正在读取对象列表', async signal => {
    const page = await api<R2ObjectsPage>(`${base}/objects?${query({ prefix: targetPrefix, cursor: targetCursor })}`, 'GET', undefined, undefined, signal)
    if (disposed || signal.aborted) return
    if (page.cursor && [...history, targetCursor].includes(page.cursor)) throw new Error('R2 分页游标重复，请重新刷新列表')
    items.value = page.items; nextCursor.value = page.cursor; currentCursor.value = targetCursor; cursors.value = history
    appliedPrefix.value = targetPrefix; selected.value = undefined; preview.value = undefined; loaded.value = true
    if (direction === 'refresh' && wasLoaded) notify('R2 列表已刷新')
  })
}
async function read(object: R2Object) {
  if (busy.value) return
  selected.value = object; preview.value = undefined
  if (!r2Readable(object)) return
  await run('正在读取对象内容', async signal => {
    const result = await api<R2ObjectPreview>(`${base}/value?${query({ key: object.key })}`, 'GET', undefined, undefined, signal)
    if (!disposed && !signal.aborted) { preview.value = result; selected.value = result.object }
  })
}
async function download(object?: R2Object) {
  await run(object ? '正在下载对象' : '正在读取并打包 R2 数据', async signal => {
    const path = object ? `${base}/download?${query({ key: object.key })}` : `${base}/export?${query({ prefix: appliedPrefix.value })}`
    await downloadResourceContent(path, object ? 'r2-object.bin' : `r2-${props.entry.resource.id}.zip`, signal)
    if (!disposed && !signal.aborted) notify(object ? '对象文件已下载' : 'R2 导出文件已下载')
  })
}
function storage(object: R2Object) { return object.storage_class === 'Standard' ? '标准' : object.storage_class === 'InfrequentAccess' ? '低频访问' : object.storage_class || '未提供' }
function openMutation(mode: 'write' | 'delete' | 'import', object?: R2Object) {
  if (mutationLocked.value) return
  initial.value = object; mutation.value = mode
}
function closeMutation() { mutation.value = undefined; initial.value = undefined }
watch(() => props.entry.revision, async () => { await nextTick(); if (!disposed && !mutation.value) void list('refresh') })
watch(mutation, value => { if (!value && !loaded.value) void list('refresh') })
function size(bytes: number) {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  let unit = 0
  while (bytes >= 1024 && unit < units.length - 1) { bytes /= 1024; unit++ }
  return `${bytes.toLocaleString(undefined, { maximumFractionDigits: unit ? 1 : 0 })} ${units[unit]}`
}
onMounted(() => { if (!mutation.value) void list('refresh') })
onUnmounted(() => { disposed = true; controller?.abort(); emit('busy', false) })
</script>

<template>
  <div class="form-stack r2-content">
    <ResourceR2MutationPane v-if="mutation" :account-id="accountId" :entry="entry" :mode="mutation" :initial="initial" :tasks="tasks" :disabled="disabled" @busy="mutationBusy = $event" @changed="(task,message) => emit('changed',task,message)" @reload="emit('reload')" @close="closeMutation"/>
    <template v-else>
    <div v-if="entry.r2Intent" class="section-title"><p class="meta">R2 对象变更尚未完成</p><button type="button" class="quiet" :disabled="busy" @click="mutation = entry.r2Intent.mode"><ShieldCheck :size="17"/>查看操作进度</button></div>
    <template v-if="!selected">
      <form class="row r2-filter" @submit.prevent="list('search')">
        <label>对象前缀<input v-model="prefix" aria-label="对象前缀" autocomplete="off" spellcheck="false" :disabled="busy"/></label>
        <button type="submit" class="icon-button quiet" aria-label="筛选对象" title="筛选对象" :disabled="busy"><Search :size="18"/></button>
        <button type="button" class="icon-button quiet" aria-label="刷新对象列表" title="刷新对象列表" :disabled="busy" @click="list('refresh')"><RefreshCw :size="18"/></button>
      </form>
      <div class="section-title"><p class="meta r2-key">当前范围：{{ loaded ? (appliedPrefix || '整个存储桶') : '尚未读取' }}</p><div class="row"><button type="button" class="quiet" :disabled="mutationLocked" @click="openMutation('write')"><Upload :size="17"/>上传对象</button><button type="button" class="quiet" :disabled="mutationLocked" @click="openMutation('import')"><FileArchive :size="17"/>导入 ZIP</button><button type="button" class="quiet" :disabled="busy || !loaded || !!entry.r2Intent" @click="download()"><Download :size="17"/>导出 ZIP</button></div></div>
      <div class="table-scroll"><table class="r2-table"><thead><tr><th>对象</th><th>大小</th><th>操作</th></tr></thead><tbody>
        <tr v-for="item in items" :key="item.key"><td><span class="r2-name mono" :title="item.key">{{ item.key }}</span><div class="meta">{{ storage(item) }}{{ item.ssec ? ' · 客户密钥加密' : '' }}</div></td><td :title="`${item.size.toLocaleString()} 字节`">{{ size(item.size) }}</td><td><div class="row"><button type="button" class="icon-button quiet" :aria-label="`查看对象 ${item.key}`" title="查看对象详情" :disabled="busy" @click="read(item)"><Eye :size="18"/></button><button type="button" class="icon-button quiet" :aria-label="`下载对象 ${item.key}`" :title="r2Readable(item) ? '下载原始对象' : r2ReadLabel(item)" :disabled="busy || !r2Readable(item)" @click="download(item)"><Download :size="18"/></button></div></td></tr>
        <tr v-if="!items.length"><td colspan="3" class="meta">{{ busy ? '正在读取' : loaded ? '当前页没有对象' : '尚未读取对象列表' }}</td></tr>
      </tbody></table></div>
      <div class="section-title"><span class="meta">第 {{ cursors.length + 1 }} 页 · {{ items.length }} 个对象</span><div class="row"><button type="button" class="icon-button quiet" aria-label="上一页对象" title="上一页" :disabled="busy || !cursors.length" @click="list('previous')"><ArrowLeft :size="18"/></button><button type="button" class="icon-button quiet" aria-label="下一页对象" title="下一页" :disabled="busy || !nextCursor" @click="list('next')"><ArrowRight :size="18"/></button></div></div>
      <p class="meta">导出限 1000 个对象、64 MiB 原始内容、4 MiB 元数据，不是同一时刻的快照。低频访问对象可能产生读取费用。</p>
    </template>
    <div v-else class="form-stack">
      <div class="section-title"><button type="button" class="quiet" :disabled="busy" @click="selected = undefined; preview = undefined"><ArrowLeft :size="17"/>返回对象列表</button><div class="row"><button type="button" class="icon-button quiet" aria-label="下载当前对象" :title="r2Readable(selected) ? '下载原始对象' : r2ReadLabel(selected)" :disabled="busy || !r2Readable(selected)" @click="download(selected)"><Download :size="18"/></button><button type="button" class="icon-button quiet" aria-label="重新读取对象" :title="r2ReadLabel(selected)" :disabled="busy || !r2Readable(selected)" @click="read(selected)"><RefreshCw :size="18"/></button></div></div>
      <h3 class="subsection-title r2-key">{{ selected.key }}</h3>
      <div class="row"><button type="button" class="quiet" :disabled="mutationLocked || !r2Readable(selected)" @click="openMutation('write', selected)"><Upload :size="17"/>覆盖对象</button><button type="button" class="quiet danger" :disabled="mutationLocked" @click="openMutation('delete', selected)"><Trash2 :size="17"/>删除对象</button></div>
      <p class="meta">{{ selected.size.toLocaleString() }} 字节 · {{ storage(selected) }} · {{ new Date(selected.last_modified).toLocaleString() }}</p>
      <p class="meta mono r2-key">ETag {{ selected.etag }}</p>
      <p v-if="!r2Readable(selected)" class="notice">{{ r2ReadLabel(selected) }}</p>
      <template v-else-if="preview"><p class="meta">{{ preview.value.encoding === 'utf8' ? 'UTF-8 文本' : 'Base64 二进制' }}</p><p v-if="preview.value.truncated" class="notice">仅预览前 64 KiB，下载文件包含完整原始对象。</p><pre class="r2-value" tabindex="0">{{ preview.value.data || '（空对象）' }}</pre><p class="meta mono r2-key">SHA256 {{ preview.value.sha256 }}</p></template>
      <p v-else class="meta">{{ busy ? '正在读取对象内容' : '尚未读取对象内容，可重新读取' }}</p>
      <template v-if="selected.http_metadata"><h3 class="subsection-title">HTTP 元数据</h3><pre class="r2-value" tabindex="0">{{ JSON.stringify(selected.http_metadata, null, 2) }}</pre></template>
      <template v-if="selected.custom_metadata"><h3 class="subsection-title">自定义元数据</h3><pre class="r2-value" tabindex="0">{{ JSON.stringify(selected.custom_metadata, null, 2) }}</pre></template>
    </div>
    <div v-if="busy" class="section-title"><p class="meta" role="status">{{ operation }}</p><button type="button" class="quiet" @click="controller?.abort()"><X :size="17"/>取消读取</button></div>
    </template>
  </div>
</template>

<style scoped>
.r2-content p, .r2-content h3 { margin: 0; }
.r2-filter { align-items: flex-end; flex-wrap: nowrap; }
.r2-filter label { flex: 1; min-width: 0; }
.r2-key { overflow-wrap: anywhere; min-width: 0; }
.r2-name { display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; }
.r2-table { table-layout: fixed; }
.r2-table td { overflow-wrap: anywhere; }
.r2-table th:nth-child(2) { width: 96px; }
.r2-table th:nth-child(3) { width: 96px; }
.r2-table td .row { flex-wrap: nowrap; gap: 4px; }
.r2-value { white-space: pre-wrap; overflow-wrap: anywhere; overflow: auto; max-height: 320px; margin: 0; padding: 12px; border: 1px solid var(--border); border-radius: 4px; font-size: 14px; line-height: 20px; }
</style>
