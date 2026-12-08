<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { ArrowLeft, ArrowRight, Download, Eye, FileCode, FileDown, RefreshCw, X } from '@lucide/vue'
import ResourceD1MutationPane from './ResourceD1MutationPane.vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import { downloadResourceContent } from '../resourceContent'
import { d1Cell, type D1Table, type D1TablesPage, type D1RowsPage, type D1ExportOptions, type D1ExportRecord } from '../d1Content'
import type { ManagedResource } from '../appTypes'
import type { Task } from '../types'

const props = defineProps<{ accountId: string; entry: ManagedResource; tasks: Task[]; disabled?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; changed: [task: Task, message: string]; reload: [] }>()
const view = ref<'tables' | 'rows' | 'export' | 'sql'>('tables'), tables = ref<D1TablesPage>(), rows = ref<D1RowsPage>()
const mutationBusy = ref(false)
const operation = ref(''), submitting = ref(false), localTask = ref<Task>()
const options = ref<D1ExportOptions>({ table: '', mode: 'full' }), confirmation = ref(''), impact = ref(false)
const now = ref(Date.now()), clock = setInterval(() => { now.value = Date.now() }, 15000)
const busy = computed(() => !!operation.value || submitting.value || mutationBusy.value)
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/resources/managed/${encodeURIComponent(props.entry.id)}/d1`
const latest = computed(() => {
  const items = props.tasks.filter(task => task.kind === 'apps.resources.d1.export' && task.targetId === `account:${props.accountId}` && (task.result?.entryId === props.entry.id || task.taskId === localTask.value?.taskId))
  if (localTask.value && !items.some(task => task.taskId === localTask.value!.taskId)) items.push(localTask.value)
  return items.sort((a,b) => Date.parse(b.startedAt) - Date.parse(a.startedAt))[0]
})
const exporting = computed(() => !!latest.value && activeTaskStates.includes(latest.value.state))
const record = computed(() => latest.value?.result?.d1Export as D1ExportRecord | undefined)
const expired = computed(() => !!record.value && now.value - Date.parse(record.value.startedAt) > 3600000)
const locked = computed(() => busy.value || exporting.value || props.disabled || !!props.entry.d1Intent)
let disposed = false, controller: AbortController | undefined, requestKey = '', requestBody = ''
watch(busy, value => emit('busy', value), { immediate: true })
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
async function list(offset = 0, refresh = false) {
  if (exporting.value) return
  await run('正在读取 D1 表列表', async signal => {
    const page = await api<D1TablesPage>(`${base}/tables?${query({ offset: String(offset) })}`, 'GET', undefined, undefined, signal)
    if (disposed || signal.aborted) return
    tables.value = page; view.value = 'tables'
    if (refresh) notify('D1 表列表已刷新')
  })
}
async function read(table: D1Table, offset = 0) {
  if (exporting.value) return
  await run('正在读取 D1 表数据', async signal => {
    const page = await api<D1RowsPage>(`${base}/rows?${query({ table: table.name, offset: String(offset) })}`, 'GET', undefined, undefined, signal)
    if (disposed || signal.aborted) return
    rows.value = page; view.value = 'rows'
  })
}
function openExport(table = '') {
  if (busy.value) return
  options.value = { table, mode: 'full' }; confirmation.value = ''; impact.value = false; view.value = 'export'
}
async function start(resume = false) {
  if (locked.value || !resume && (confirmation.value !== props.entry.resource.name || !impact.value) || resume && (!record.value?.bookmark || record.value.status !== 'active' || expired.value)) return
  const body = { revision: props.entry.revision, confirmName: resume ? props.entry.resource.name : confirmation.value, confirmImpact: resume || impact.value, options: resume ? record.value!.options : options.value, resumeTaskId: resume ? latest.value!.taskId : undefined }
  const serialized = JSON.stringify(body)
  if (!requestKey || serialized !== requestBody) { requestBody = serialized; requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2,'0')).join('') }
  submitting.value = true; controller = new AbortController()
  try {
    const task = await api<Task>(`${base}/export`, 'POST', body, requestKey, controller.signal)
    if (disposed) return
    localTask.value = task; requestKey = ''; requestBody = ''; impact.value = false
    emit('changed', task, resume ? '正在查询已有 D1 导出' : 'D1 导出任务已创建')
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { if (!disposed) submitting.value = false }
}
async function download() {
  if (!latest.value || record.value?.status !== 'complete') return
  const taskId = latest.value.taskId
  await run('正在下载 D1 SQL 文件', async signal => {
    await downloadResourceContent(`${base}/download?${query({ taskId })}`, `d1-${props.entry.resource.id}.sql`, signal)
    if (!disposed && !signal.aborted) notify('D1 SQL 文件已下载')
  })
}
function modeName(mode: string) { return mode === 'schema' ? '仅结构' : mode === 'data' ? '仅数据' : '结构与数据' }
watch(() => props.entry.revision, async () => { await nextTick(); if (!disposed && view.value === 'tables' && !busy.value) void list() })
onMounted(() => { if (props.entry.d1Intent) view.value = 'sql'; else if (exporting.value) view.value = 'export'; else void list() })
onUnmounted(() => { disposed = true; clearInterval(clock); controller?.abort(); emit('busy', false) })
</script>

<template>
  <div class="form-stack d1-content">
    <ResourceD1MutationPane v-if="view === 'sql'" :account-id="accountId" :entry="entry" :tasks="tasks" :disabled="disabled || exporting" @busy="mutationBusy = $event" @changed="(task,message) => emit('changed',task,message)" @reload="emit('reload')" @close="view = 'tables'; list()"/>
    <div v-if="view !== 'sql'" class="row"><button type="button" class="quiet" :disabled="busy || exporting" @click="view = 'sql'"><FileCode :size="17"/>{{ entry.d1Intent ? 'SQL 操作待核验' : 'SQL 脚本与记录' }}</button></div>
    <template v-if="view === 'tables'">
      <div class="section-title"><h3 class="subsection-title">表与视图</h3><div class="row"><button type="button" class="quiet" :disabled="busy" @click="openExport()"><FileDown :size="17"/>导出 SQL</button><button type="button" class="icon-button quiet" aria-label="刷新 D1 表列表" title="刷新 D1 表列表" :disabled="busy || exporting" @click="list(0,true)"><RefreshCw :size="18"/></button></div></div>
      <div class="table-scroll"><table class="d1-tables"><thead><tr><th>名称</th><th>类型</th><th>操作</th></tr></thead><tbody><tr v-for="table in tables?.items" :key="table.name"><td class="mono">{{ table.name }}</td><td>{{ table.type === 'view' ? '视图' : '表' }}</td><td><button type="button" class="icon-button quiet" :aria-label="`查看 D1 表 ${table.name}`" title="查看结构与数据" :disabled="busy || exporting" @click="read(table)"><Eye :size="18"/></button></td></tr><tr v-if="!tables?.items.length"><td colspan="3" class="meta">{{ operation || (tables ? '当前页没有表或视图' : '尚未读取表列表') }}</td></tr></tbody></table></div>
      <div class="section-title"><span class="meta">第 {{ Math.floor((tables?.offset || 0) / 50) + 1 }} 页</span><div class="row"><button type="button" class="icon-button quiet" aria-label="上一页 D1 表" title="上一页" :disabled="busy || exporting || !tables?.offset" @click="list(tables!.offset - 50)"><ArrowLeft :size="18"/></button><button type="button" class="icon-button quiet" aria-label="下一页 D1 表" title="下一页" :disabled="busy || exporting || !tables?.hasMore || tables.offset >= 1000000" @click="list(tables!.offset + 50)"><ArrowRight :size="18"/></button></div></div>
    </template>
    <template v-else-if="view === 'rows' && rows">
      <div class="section-title"><button type="button" class="quiet" :disabled="busy" @click="view = 'tables'"><ArrowLeft :size="17"/>返回表列表</button><div class="row"><button v-if="rows.table.type === 'table'" type="button" class="quiet" :disabled="busy" @click="openExport(rows.table.name)"><FileDown :size="17"/>导出此表</button><button type="button" class="icon-button quiet" aria-label="刷新 D1 表数据" title="刷新表数据" :disabled="busy || exporting" @click="read(rows.table,0)"><RefreshCw :size="18"/></button></div></div>
      <h3 class="subsection-title d1-name">{{ rows.table.name }}</h3>
      <details><summary>建表定义</summary><pre class="d1-schema" tabindex="0">{{ rows.table.sql || '没有可用的定义' }}</pre></details>
      <div class="table-scroll d1-data" tabindex="0" aria-label="D1 表数据"><table :style="{ minWidth: `${Math.max(320, rows.columns.length * 160)}px` }"><thead><tr><th v-for="(column,index) in rows.columns" :key="index">{{ column }}</th></tr></thead><tbody><tr v-for="(row,index) in rows.rows" :key="index"><td v-for="(cell,column) in row" :key="column"><pre :class="{ meta: cell === 'null' }" tabindex="0">{{ d1Cell(cell) }}</pre></td></tr><tr v-if="!rows.rows.length"><td :colspan="Math.max(rows.columns.length,1)" class="meta">当前页没有记录</td></tr></tbody></table></div>
      <div class="section-title"><span class="meta">第 {{ Math.floor(rows.offset / 50) + 1 }} 页 · {{ rows.rows.length }} 条</span><div class="row"><button type="button" class="icon-button quiet" aria-label="上一页 D1 记录" title="上一页" :disabled="busy || exporting || !rows.offset" @click="read(rows.table,rows.offset - 50)"><ArrowLeft :size="18"/></button><button type="button" class="icon-button quiet" aria-label="下一页 D1 记录" title="下一页" :disabled="busy || exporting || !rows.hasMore || rows.offset >= 1000000" @click="read(rows.table,rows.offset + 50)"><ArrowRight :size="18"/></button></div></div>
      <p class="meta">分页读取当前数据，期间发生的增删可能影响跨页结果。</p>
    </template>
    <template v-else-if="view === 'export'">
      <button type="button" class="quiet d1-back" :disabled="busy" @click="tables ? view = 'tables' : list()"><ArrowLeft :size="17"/>返回表列表</button>
      <template v-if="latest">
        <div class="section-title"><h3 class="subsection-title">最近导出</h3><span class="meta">{{ exporting ? '云端导出处理中' : expired ? '下载期已过' : record?.status === 'complete' ? '可下载' : record?.status === 'active' && record.bookmark ? '可继续查询' : '请查看应用日志' }}</span></div>
        <p v-if="record" class="meta d1-name">{{ record.options.table || '整个数据库' }} · {{ modeName(record.options.mode) }} · {{ new Date(record.startedAt).toLocaleString() }}</p>
        <div class="row"><button v-if="!exporting && !expired && record?.status === 'complete'" type="button" class="primary" :disabled="locked" @click="download"><Download :size="17"/>下载 SQL</button><button v-else-if="!exporting && !expired && record?.status === 'active' && record.bookmark" type="button" class="quiet" :disabled="locked" @click="start(true)"><RefreshCw :size="17"/>继续查询导出</button></div>
        <progress v-if="exporting" aria-label="D1 导出进度"/>
        <p v-if="exporting" class="meta" role="status">正在等待 Cloudflare 生成导出文件，可关闭窗口后再查看。</p>
      </template>
      <form class="form-stack" @submit.prevent="start()"><fieldset class="settings-fields form-stack" :disabled="locked">
        <h3 class="subsection-title">新建导出</h3>
        <p class="meta d1-name">范围：{{ options.table || '整个数据库' }}</p>
        <label>导出内容<select v-model="options.mode" aria-label="D1 导出内容"><option value="full">结构与数据</option><option value="schema">仅结构</option><option value="data">仅数据</option></select></label>
        <p class="notice">导出期间数据库可能暂时无法响应查询。下载链接有效期约一小时，单次下载最多 64 MiB。</p>
        <label>输入数据库名称确认<input v-model="confirmation" aria-label="输入数据库名称确认" autocomplete="off" spellcheck="false"/></label>
        <label class="check-label"><input v-model="impact" type="checkbox"/>确认现在导出，并接受可能短暂影响数据库查询</label>
        <button type="submit" class="primary" :disabled="confirmation !== entry.resource.name || !impact"><FileDown :size="17"/>创建 SQL 导出</button>
      </fieldset></form>
    </template>
    <div v-if="operation" class="section-title"><p class="meta" role="status">{{ operation }}</p><button type="button" class="quiet" @click="controller?.abort()"><X :size="17"/>取消读取</button></div>
  </div>
</template>

<style scoped>
.d1-content { min-width: 0; }
.d1-content > progress { flex: none; width: 100%; }
.d1-content p, .d1-content h3 { margin: 0; }
.d1-name, .d1-tables td { overflow-wrap: anywhere; }
.d1-tables { table-layout: fixed; }
.d1-tables th:nth-child(2) { width: 64px; }
.d1-tables th:nth-child(3) { width: 64px; }
.d1-data { max-height: 400px; }
.d1-data table { table-layout: fixed; }
.d1-data th { overflow-wrap: anywhere; }
.d1-data pre { white-space: pre-wrap; overflow-wrap: anywhere; max-height: 160px; overflow: auto; margin: 0; font-size: 14px; line-height: 20px; }
.d1-schema { white-space: pre-wrap; overflow-wrap: anywhere; overflow: auto; max-height: 240px; margin: 8px 0 0; padding: 12px; border: 1px solid var(--border); border-radius: 4px; font-size: 14px; line-height: 20px; }
.d1-back { align-self: flex-start; }
</style>
