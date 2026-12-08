<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { ArrowLeft, Check, Eye, FileCode, RefreshCw, Upload } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import { d1Purposes, d1Outcomes, type D1Execution, type D1MutationPreview } from '../d1Mutation'
import type { ManagedResource } from '../appTypes'
import type { Task } from '../types'

const props = defineProps<{ accountId: string; entry: ManagedResource; tasks: Task[]; disabled?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; changed: [task: Task, message: string]; reload: []; close: [] }>()
const source = ref<'text' | 'file'>('text'), purpose = ref<D1Execution['purpose']>('write'), label = ref(''), sql = ref('')
const file = ref<File>(), picker = ref<HTMLInputElement>(), preview = ref<D1MutationPreview>()
const confirmation = ref(''), impact = ref(false), repeat = ref(false), accept = ref(false)
const operation = ref(''), taskId = ref(''), localTask = ref<Task>()
const task = computed(() => {
  const items = props.tasks.filter(item => ['apps.resources.d1.execute', 'apps.resources.d1.resolve'].includes(item.kind) && item.targetId === `account:${props.accountId}` && (item.result?.entryId === props.entry.id || item.taskId === taskId.value))
  if (localTask.value && !items.some(item => item.taskId === localTask.value!.taskId)) items.push(localTask.value)
  return items.sort((a,b) => Date.parse(b.startedAt) - Date.parse(a.startedAt))[0]
})
const pending = computed(() => !!task.value && activeTaskStates.includes(task.value.state))
const locked = computed(() => !!operation.value || pending.value || props.disabled)
const intent = computed(() => props.entry.d1Intent)
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/resources/managed/${encodeURIComponent(props.entry.id)}/d1`
const controller = new AbortController(), handled = new Set(props.tasks.filter(item => !activeTaskStates.includes(item.state)).map(item => item.taskId))
let disposed = false, requestKey = '', requestSignature = ''
watch(operation, value => emit('busy', !!value))
watch([source, purpose, label, sql, file, () => props.entry.revision], () => { preview.value = undefined; impact.value = false; repeat.value = false })
function request() {
  if (source.value === 'text' && new TextEncoder().encode(sql.value).length > 1024 * 1024) throw new Error('文本 SQL 不能超过 1 MiB，可改用 SQL 文件')
  if (new TextEncoder().encode(label.value).length > 128) throw new Error('版本标签不能超过 128 字节')
  return { revision: props.entry.revision, purpose: purpose.value, label: label.value, sql: source.value === 'text' ? sql.value : undefined,
    fingerprint: preview.value?.fingerprint || '', confirmName: confirmation.value, confirmImpact: impact.value, confirmRepeat: repeat.value }
}
function payload(body: ReturnType<typeof request>) {
  if (source.value === 'text') return body
  if (!file.value) throw new Error('请选择 SQL 文件')
  const form = new FormData(); form.append('request', JSON.stringify(body)); form.append('file', file.value)
  return form
}
function choose(event: Event) {
  const input = event.target as HTMLInputElement, selected = input.files?.[0]; input.value = ''
  if (!selected) return
  if (!selected.size || selected.size > 64 * 1024 * 1024) { reportError(new Error('SQL 文件须非空且不超过 64 MiB')); return }
  file.value = selected
}
async function readPreview() {
  if (locked.value || intent.value) return
  operation.value = '正在核对 SQL 脚本和目标数据库'; preview.value = undefined
  try {
    const value = await api<D1MutationPreview>(`${base}/preview`, 'POST', payload(request()), undefined, controller.signal)
    if (!disposed) preview.value = value
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { if (!disposed) operation.value = '' }
}
function finish(result: Task) {
  if (disposed || handled.has(result.taskId)) return
  handled.add(result.taskId); emit('reload')
  if (result.result?.d1Outcome === 'complete') { sql.value = ''; file.value = undefined; preview.value = undefined }
}
async function submit(resolve = false) {
  if (locked.value || confirmation.value !== props.entry.resource.name) return
  if (!resolve && (!preview.value || !impact.value || preview.value.repeated && !repeat.value)) return
  if (resolve && (!intent.value || !accept.value && !intent.value.bookmark && intent.value.stage !== 'uploading')) return
  operation.value = resolve ? '正在查询已有 SQL 操作' : '正在提交 SQL 脚本'
  try {
    const body = resolve ? { revision: props.entry.revision, operationId: intent.value!.taskId, confirmName: confirmation.value, acceptUnchecked: accept.value } : request()
    const signature = JSON.stringify({ body, sha256: preview.value?.sha256, resolve })
    if (!requestKey || signature !== requestSignature) { requestSignature = signature; requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2,'0')).join('') }
    const result = await api<Task>(`${base}/${resolve ? 'resolve' : 'apply'}`, 'POST', resolve ? body : payload(body as ReturnType<typeof request>), requestKey, controller.signal)
    if (disposed) return
    requestKey = ''; requestSignature = ''; taskId.value = result.taskId; localTask.value = result; accept.value = false
    emit('changed', result, resolve ? 'D1 结果查询任务已创建' : 'D1 SQL 执行任务已创建')
    const observed = props.tasks.find(item => item.taskId === result.taskId) || result
    if (!activeTaskStates.includes(observed.state)) finish(observed)
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { if (!disposed) operation.value = '' }
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) finish(result) })
onUnmounted(() => { disposed = true; controller.abort(); sql.value = ''; file.value = undefined; emit('busy', false) })
</script>

<template>
  <div class="form-stack d1-mutation">
    <div class="section-title"><h3 class="subsection-title">SQL 脚本</h3><button type="button" class="quiet" :disabled="!!operation" @click="emit('close')"><ArrowLeft :size="17"/>返回内容</button></div>
    <p class="meta">{{ entry.resource.name }} · {{ entry.resource.id }}</p>
    <fieldset class="settings-fields form-stack" :disabled="locked">
      <template v-if="intent">
        <h3 class="subsection-title">{{ intent.stage === 'uploading' ? '上传阶段中断，尚未提交执行' : '执行结果待核验' }}</h3>
        <p class="meta">{{ d1Purposes[intent.purpose] }} · {{ intent.label || '无标签' }} · {{ new Date(intent.createdAt).toLocaleString() }}</p>
        <p class="meta mono">SHA256 {{ intent.sha256 }}</p>
        <label>输入数据库名称确认<input v-model="confirmation" aria-label="确认 SQL 数据库" autocomplete="off"/></label>
        <label v-if="intent.stage !== 'uploading'" class="check-label"><input v-model="accept" type="checkbox"/>明确接受未核验结果，仅解除本地操作锁，不代表执行成功</label>
        <button type="button" class="primary" :disabled="confirmation !== entry.resource.name || (!accept && !intent.bookmark && intent.stage !== 'uploading')" @click="submit(true)"><RefreshCw :size="17"/>{{ intent.stage === 'uploading' ? '结束未提交操作' : accept ? '接受未核验结果' : '继续查询执行结果' }}</button>
        <p v-if="!intent.bookmark && intent.stage !== 'uploading'" class="notice">没有收到云端执行标记，请先在 Cloudflare 核对数据。不会自动重新执行脚本。</p>
      </template>
      <template v-else>
        <div class="tunnel-modes" role="group" aria-label="SQL 来源"><button type="button" :class="{ selected: source === 'text' }" :aria-pressed="source === 'text'" @click="source = 'text'"><FileCode :size="17"/>文本 SQL</button><button type="button" :class="{ selected: source === 'file' }" :aria-pressed="source === 'file'" @click="source = 'file'"><Upload :size="17"/>SQL 文件</button></div>
        <label>用途<select v-model="purpose" aria-label="SQL 用途"><option v-for="(name,value) in d1Purposes" :key="value" :value="value">{{ name }}</option></select></label>
        <label>{{ purpose === 'migrate' ? '迁移版本 / 标签' : '版本 / 标签（可选）' }}<input v-model="label" aria-label="SQL 版本标签" maxlength="128" autocomplete="off"/></label>
        <label v-if="source === 'text'">SQL（最多 1 MiB）<textarea v-model="sql" aria-label="SQL 脚本" rows="9" spellcheck="false"/></label>
        <template v-else><div class="row"><button type="button" class="quiet" @click="picker?.click()"><Upload :size="17"/>选择 SQL 文件</button><input ref="picker" type="file" accept=".sql,application/sql,text/plain" hidden @change="choose"/></div><p class="meta">{{ file ? `${file.name} · ${file.size.toLocaleString()} 字节` : '尚未选择文件' }}</p></template>
        <button type="button" class="quiet" :disabled="(source === 'text' ? !sql.trim() : !file) || (purpose === 'migrate' && !label.trim())" @click="readPreview"><Eye :size="17"/>预览 SQL 操作</button>
        <template v-if="preview">
          <p class="meta">{{ d1Purposes[purpose] }} · {{ preview.bytes.toLocaleString() }} 字节</p><p class="meta mono">SHA256 {{ preview.sha256 }}</p>
          <p class="notice">脚本可能修改或删除数据，执行期间可能暂停数据库查询。配置备份和应用回滚不能恢复数据库内容。</p>
          <label>输入数据库名称确认<input v-model="confirmation" aria-label="确认 SQL 数据库" autocomplete="off"/></label>
          <label v-if="preview.repeated" class="check-label"><input v-model="repeat" type="checkbox"/>最近记录中存在相同摘要或迁移标签，确认再次执行</label>
          <label class="check-label"><input v-model="impact" type="checkbox"/>确认执行此脚本并接受数据变更及短暂查询影响</label>
          <button type="button" class="primary" :disabled="confirmation !== entry.resource.name || !impact || (preview.repeated && !repeat)" @click="submit()"><Check :size="17"/>执行 SQL 脚本</button>
        </template>
      </template>
    </fieldset>
    <p v-if="operation || pending" class="meta" role="status">{{ pending ? 'SQL 操作处理中，可关闭窗口后查看结果' : operation }}</p>
    <details v-if="entry.d1History?.length" open><summary>最近执行记录（{{ entry.d1History.length }}）</summary><div class="table-scroll"><table><thead><tr><th>时间 / 用途</th><th>版本 / 结果</th><th>脚本</th></tr></thead><tbody><tr v-for="record in entry.d1History" :key="record.taskId"><td>{{ new Date(record.createdAt).toLocaleString() }}<br/>{{ d1Purposes[record.purpose] }}</td><td>{{ record.label || '无标签' }}<br/>{{ record.outcome ? d1Outcomes[record.outcome] : '' }}<span v-if="record.outcome === 'complete'" class="meta"><br/>{{ record.queries }} 条语句 · 写入 {{ record.rowsWritten }} 行</span></td><td class="mono">{{ record.sha256 }}<br/>{{ record.bytes.toLocaleString() }} 字节</td></tr></tbody></table></div></details>
  </div>
</template>

<style scoped>
.d1-mutation p, .d1-mutation h3 { margin: 0; }
.d1-mutation p, .d1-mutation td { overflow-wrap: anywhere; }
.d1-mutation table { table-layout: fixed; }
.d1-mutation textarea { font-family: monospace; }
.d1-mutation .tunnel-modes { flex-wrap: wrap; }
.d1-mutation .tunnel-modes button { flex: 1; }
</style>
