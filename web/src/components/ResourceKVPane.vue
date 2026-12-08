<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { ArrowLeft, ArrowRight, Download, Eye, FileArchive, Plus, Pencil, Trash2, Upload, RefreshCw, Search, X } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import { downloadKVContent, type KVInputValue, type KVKey, type KVKeysPage, type KVValuePreview } from '../kvContent'
import type { ManagedResource } from '../appTypes'
import type { Task } from '../types'
import ResourceKVMutationPane from './ResourceKVMutationPane.vue'

const props = defineProps<{ accountId: string; entry: ManagedResource; tasks: Task[]; disabled?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; changed: [task: Task, message: string]; reload: [] }>()
const mutation = ref<'write' | 'delete' | 'import'>(), initial = ref<KVInputValue>(), mutationBusy = ref(false)
const prefix = ref(''), appliedPrefix = ref(''), cursors = ref<string[]>([]), currentCursor = ref(''), nextCursor = ref('')
const items = ref<KVKey[]>([]), selected = ref<KVKey>(), value = ref<KVValuePreview>(), loaded = ref(false), operation = ref('')
const busy = computed(() => !!operation.value || mutationBusy.value)
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/resources/managed/${encodeURIComponent(props.entry.id)}/kv`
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
  await run('正在读取键列表', async signal => {
    const page = await api<KVKeysPage>(`${base}/keys?${query({ prefix: targetPrefix, cursor: targetCursor })}`, 'GET', undefined, undefined, signal)
    if (disposed || signal.aborted) return
    if (page.cursor && [...history, targetCursor].includes(page.cursor)) throw new Error('KV 分页游标重复，请重新刷新列表')
    items.value = page.items; nextCursor.value = page.cursor; currentCursor.value = targetCursor; cursors.value = history
    appliedPrefix.value = targetPrefix; selected.value = undefined; value.value = undefined; loaded.value = true
    if (direction === 'refresh' && wasLoaded) notify('KV 列表已刷新')
  })
}
async function read(key: KVKey) {
  if (busy.value) return
  selected.value = key; value.value = undefined
  await run('正在读取键值', async signal => {
    const result = await api<KVValuePreview>(`${base}/value?${query({ key: key.name })}`, 'GET', undefined, undefined, signal)
    if (!disposed && !signal.aborted) value.value = result
  })
}
async function download(key?: KVKey) {
  await run(key ? '正在下载键值' : '正在读取并打包 KV 数据', async signal => {
    const path = key ? `${base}/download?${query({ key: key.name })}` : `${base}/export?${query({ prefix: appliedPrefix.value })}`
    await downloadKVContent(path, key ? 'kv-value.bin' : `kv-${props.entry.resource.id}.zip`, signal)
    if (!disposed && !signal.aborted) notify(key ? '键值文件已下载' : 'KV 导出文件已下载')
  })
}
function expires(value?: number) { return value === undefined ? '无过期时间' : new Date(value * 1000).toLocaleString() }
function openMutation(mode: 'write' | 'delete' | 'import', key?: KVKey) {
  if (busy.value || props.entry.kvIntent) return
  initial.value = key ? { key: key.name, data: '', encoding: 'utf8', metadataJSON: 'null' } : undefined
  mutation.value = mode
}
async function edit(key: KVKey) {
  await run('正在读取完整键值和元数据', async signal => {
    const result = await api<KVInputValue>(`${base}/edit?${query({ key: key.name })}`, 'GET', undefined, undefined, signal)
    if (!disposed && !signal.aborted) { initial.value = result; mutation.value = 'write' }
  })
}
function closeMutation() { mutation.value = undefined; initial.value = undefined }
watch(() => props.entry.revision, async () => { await nextTick(); if (!disposed && !mutation.value && !props.entry.kvIntent) void list('refresh') })
onMounted(() => { if (!props.entry.kvIntent) void list('refresh') })
onUnmounted(() => { disposed = true; controller?.abort(); emit('busy', false) })
</script>

<template>
  <div class="form-stack kv-content">
    <ResourceKVMutationPane v-if="mutation || entry.kvIntent" :account-id="accountId" :entry="entry" :mode="mutation || entry.kvIntent!.mode" :initial="initial" :tasks="tasks" :disabled="disabled" @busy="mutationBusy = $event" @changed="(task,message) => emit('changed',task,message)" @reload="emit('reload')" @close="closeMutation"/>
    <template v-else>
    <template v-if="!selected">
    <form class="row kv-filter" @submit.prevent="list('search')">
      <label>键名前缀<input v-model="prefix" aria-label="键名前缀" autocomplete="off" spellcheck="false" :disabled="busy"/></label>
      <button type="submit" class="icon-button quiet" aria-label="筛选键" title="筛选键" :disabled="busy"><Search :size="18"/></button>
      <button type="button" class="icon-button quiet" aria-label="刷新键列表" title="刷新键列表" :disabled="busy" @click="list('refresh')"><RefreshCw :size="18"/></button>
    </form>
    <div class="section-title"><p class="meta kv-key">当前范围：{{ loaded ? (appliedPrefix || '整个命名空间') : '尚未读取' }}</p><div class="row"><button type="button" class="quiet" :disabled="busy" @click="openMutation('write')"><Plus :size="17"/>新建键</button><button type="button" class="quiet" :disabled="busy" @click="openMutation('import')"><Upload :size="17"/>导入 ZIP</button><button type="button" class="quiet" :disabled="busy || !loaded" @click="download()"><FileArchive :size="17"/>导出 ZIP</button></div></div>
    <div class="table-scroll"><table class="kv-table"><thead><tr><th>键名</th><th>过期时间</th><th>操作</th></tr></thead><tbody>
      <tr v-for="item in items" :key="item.name"><td class="mono"><span class="kv-name" :title="item.name">{{ item.name }}</span></td><td>{{ expires(item.expiration) }}</td><td><div class="row"><button type="button" class="icon-button quiet" :aria-label="`查看键 ${item.name}`" title="查看键值" :disabled="busy" @click="read(item)"><Eye :size="18"/></button><button type="button" class="icon-button quiet" :aria-label="`下载键 ${item.name}`" title="下载原始值" :disabled="busy" @click="download(item)"><Download :size="18"/></button></div></td></tr>
      <tr v-if="!items.length"><td colspan="3" class="meta">{{ busy ? '正在读取' : loaded ? '当前页没有键' : '尚未读取键列表' }}</td></tr>
    </tbody></table></div>
    <div class="section-title"><span class="meta">第 {{ cursors.length + 1 }} 页 · {{ items.length }} 个键</span><div class="row"><button type="button" class="icon-button quiet" aria-label="上一页键" title="上一页" :disabled="busy || !cursors.length" @click="list('previous')"><ArrowLeft :size="18"/></button><button type="button" class="icon-button quiet" aria-label="下一页键" title="下一页" :disabled="busy || !nextCursor" @click="list('next')"><ArrowRight :size="18"/></button></div></div>
    </template>
    <div v-else class="form-stack">
      <div class="section-title"><button type="button" class="quiet" :disabled="busy" @click="selected = undefined; value = undefined"><ArrowLeft :size="17"/>返回键列表</button><div class="row"><button type="button" class="icon-button quiet" aria-label="下载当前键值" title="下载原始值" :disabled="busy" @click="download(selected)"><Download :size="18"/></button><button type="button" class="icon-button quiet" aria-label="重新读取键值" title="重新读取键值" :disabled="busy" @click="read(selected)"><RefreshCw :size="18"/></button></div></div>
      <h3 class="subsection-title kv-key">{{ selected.name }}</h3>
      <div class="row"><button type="button" class="quiet" :disabled="busy" @click="edit(selected)"><Pencil :size="17"/>编辑完整键值</button><button type="button" class="quiet danger" :disabled="busy" @click="openMutation('delete',selected)"><Trash2 :size="17"/>删除键</button></div>
      <template v-if="value"><p class="meta">{{ value.size.toLocaleString() }} 字节 · {{ value.encoding === 'utf8' ? 'UTF-8 文本' : 'Base64 二进制' }} · {{ expires(value.expiration) }}</p><p v-if="value.truncated" class="notice">仅预览前 64 KiB，下载文件包含完整原始值。</p><pre class="kv-value" tabindex="0">{{ value.data || '（空值）' }}</pre><p class="meta mono kv-key">SHA256 {{ value.sha256 }}</p></template>
      <p v-else class="meta">{{ busy ? '正在读取键值' : '尚未读取键值，可重新读取' }}</p>
      <template v-if="selected.metadata !== undefined"><h3 class="subsection-title">列表元数据</h3><pre class="kv-value" tabindex="0">{{ JSON.stringify(selected.metadata, null, 2) }}</pre></template>
    </div>
    <p v-if="!selected" class="meta">ZIP 包含当前前缀下所有分页的数据，最多 1000 个键、64 MiB 原始值。KV 采用最终一致性，列表元数据与值分别读取；导出不是同一时刻的快照，也不属于面板配置备份。</p>
    <div v-if="busy" class="section-title"><p class="meta" role="status">{{ operation }}</p><button type="button" class="quiet" @click="controller?.abort()"><X :size="17"/>取消读取</button></div>
    </template>
  </div>
</template>

<style scoped>
.kv-content p, .kv-content h3 { margin: 0; }
.kv-filter { align-items: flex-end; flex-wrap: nowrap; }
.kv-filter label { flex: 1; min-width: 0; }
.kv-key { overflow-wrap: anywhere; min-width: 0; }
.kv-name { display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; }
.kv-table { table-layout: fixed; }
.kv-table td { overflow-wrap: anywhere; }
.kv-table th:nth-child(2) { width: 112px; }
.kv-table th:nth-child(3) { width: 96px; }
.kv-table td .row { flex-wrap: nowrap; gap: 4px; }
.kv-value { white-space: pre-wrap; overflow-wrap: anywhere; overflow: auto; max-height: 320px; margin: 0; padding: 12px; border: 1px solid var(--border); border-radius: 4px; font-size: 14px; line-height: 20px; }
</style>
