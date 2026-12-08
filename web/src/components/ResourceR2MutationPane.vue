<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { ArrowLeft, Check, Eye, ShieldCheck, Upload } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { ManagedResource } from '../appTypes'
import type { Task } from '../types'
import type { R2Object, R2MutationPreview } from '../r2Content'

const props = defineProps<{ accountId: string; entry: ManagedResource; mode: 'write' | 'delete' | 'import'; initial?: R2Object; tasks: Task[]; disabled?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; changed: [task: Task, message: string]; reload: []; close: [] }>()
const key = ref(props.initial?.key || props.entry.r2Intent?.targets[0]?.key || ''), metadata = ref(JSON.stringify(props.initial?.http_metadata || {}, null, 2)), storage = ref(props.initial?.storage_class || 'Standard')
const file = ref<File>(), picker = ref<HTMLInputElement>(), preview = ref<R2MutationPreview>()
const confirmation = ref(''), impact = ref(false), overwrite = ref(false), accept = ref(false)
const operation = ref(''), taskId = ref(''), localTask = ref<Task>()
const intent = computed(() => props.entry.r2Intent)
const resumable = computed(() => !!intent.value && intent.value.targets.some(t => t.stage === 'pending') && !intent.value.targets.some(t => t.stage === 'submitting'))
const task = computed(() => {
  const items = props.tasks.filter(t => t.kind.startsWith('apps.resources.r2.') && t.targetId === `account:${props.accountId}` && (t.result?.entryId === props.entry.id || t.taskId === taskId.value || !t.result?.entryId && activeTaskStates.includes(t.state)))
  if (localTask.value && !items.some(t => t.taskId === localTask.value!.taskId)) items.push(localTask.value)
  return items.sort((a,b) => Date.parse(b.startedAt) - Date.parse(a.startedAt))[0]
})
const pending = computed(() => !!task.value && activeTaskStates.includes(task.value.state))
const locked = computed(() => !!operation.value || pending.value || props.disabled)
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/resources/managed/${encodeURIComponent(props.entry.id)}/r2`
const controller = new AbortController(), handled = new Set(props.tasks.filter(t => !activeTaskStates.includes(t.state)).map(t => t.taskId))
let disposed = false, requestKey = '', requestSignature = ''
watch(operation, value => emit('busy', !!value))
watch([key, metadata, storage, file, () => props.entry.revision], () => { preview.value = undefined; impact.value = false; overwrite.value = false })
function request() {
  return { revision: props.entry.revision, mode: props.mode, operationId: intent.value?.taskId,
    ...(props.mode === 'import' ? {} : { key: key.value }),
    ...(props.mode === 'write' ? { httpMetadata: JSON.parse(metadata.value), storageClass: storage.value } : {}),
    fingerprint: preview.value?.fingerprint || '', confirmName: confirmation.value, confirmOverwrite: overwrite.value, confirmImpact: impact.value }
}
function payload(body: ReturnType<typeof request>) {
  if (props.mode === 'delete') return body
  if (!file.value) throw new Error(props.mode === 'import' ? '请选择 R2 导出 ZIP' : '请选择对象文件')
  const form = new FormData(); form.append('request', JSON.stringify(body)); form.append('file', file.value)
  return form
}
function choose(event: Event) {
  const input = event.target as HTMLInputElement, selected = input.files?.[0]; input.value = ''
  if (!selected) return
  const limit = (props.mode === 'import' ? 80 : 64) * 1024 * 1024
  if (selected.size > limit) { reportError(new Error(`文件不能超过 ${limit / 1024 / 1024} MiB`)); return }
  file.value = selected
  if (props.mode === 'write' && !key.value) key.value = selected.name
}
async function readPreview() {
  if (locked.value || intent.value && !resumable.value) return
  operation.value = '正在核对对象内容'; preview.value = undefined
  try {
    const result = await api<R2MutationPreview>(`${base}/preview`, 'POST', payload(request()), undefined, controller.signal)
    if (!disposed) preview.value = result
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { if (!disposed) operation.value = '' }
}
function finish(result: Task) {
  if (disposed || handled.has(result.taskId)) return
  handled.add(result.taskId); emit('reload')
  if (result.result?.r2Verified === true || result.result?.acceptedUnchecked === true) { file.value = undefined; emit('close') }
}
async function submit(resolve = false) {
  if (locked.value || confirmation.value !== props.entry.resource.name) return
  if (!resolve && (!preview.value || !impact.value || preview.value.overwrite > 0 && props.mode !== 'delete' && !overwrite.value)) return
  if (resolve && !intent.value) return
  operation.value = resolve ? '正在核验对象状态' : '正在提交对象变更'
  try {
    const body = resolve ? { revision: props.entry.revision, operationId: intent.value!.taskId, confirmName: confirmation.value, acceptUnchecked: accept.value } : request()
    const signature = JSON.stringify({ body, hash: preview.value?.requestSha256, resolve })
    if (!requestKey || signature !== requestSignature) { requestSignature = signature; requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('') }
    const result = await api<Task>(`${base}/${resolve ? 'resolve' : 'apply'}`, 'POST', resolve ? body : payload(body as ReturnType<typeof request>), requestKey, controller.signal)
    if (disposed) return
    requestKey = ''; requestSignature = ''; taskId.value = result.taskId; localTask.value = result; accept.value = false
    emit('changed', result, resolve ? 'R2 核验任务已创建' : 'R2 对象变更任务已创建')
    const observed = props.tasks.find(t => t.taskId === result.taskId) || result
    if (!activeTaskStates.includes(observed.state)) finish(observed)
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { if (!disposed) operation.value = '' }
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) finish(result) })
onUnmounted(() => { disposed = true; controller.abort(); file.value = undefined; metadata.value = ''; emit('busy', false) })
</script>

<template>
  <div class="form-stack r2-mutation">
    <div class="section-title"><h3 class="subsection-title">{{ intent ? 'R2 操作进度' : mode === 'write' ? '上传对象' : mode === 'delete' ? '删除对象' : '导入 R2 数据' }}</h3><button type="button" class="quiet" :disabled="!!operation" @click="emit('close')"><ArrowLeft :size="17"/>返回对象</button></div>
    <p v-if="mode !== 'delete'" class="meta">单次最多 64 MiB。导入仅接受面板 R2 导出 ZIP，最多 1000 个对象。含自定义元数据或不支持字段的对象会拒绝写入，保留原对象。</p>
    <fieldset class="settings-fields form-stack" :disabled="locked">
      <template v-if="intent">
        <p class="meta">已核验 {{ intent.targets.filter(t => t.stage === 'verified').length }} · 待核验 {{ intent.targets.filter(t => t.stage === 'submitting').length }} · 未提交 {{ intent.targets.filter(t => t.stage === 'pending').length }}</p>
        <div class="table-scroll"><table><thead><tr><th>对象</th><th>状态</th></tr></thead><tbody><tr v-for="target in intent.targets" :key="target.key"><td class="mono">{{ target.key }}</td><td>{{ target.stage === 'verified' ? '已核验' : target.stage === 'pending' ? '未提交' : '待核验' }}</td></tr></tbody></table></div>
        <label>输入完整存储桶名称确认<input v-model="confirmation" aria-label="确认 R2 存储桶" autocomplete="off"/></label>
        <label class="check-label"><input v-model="accept" type="checkbox"/>接受未核验结果并放弃未提交部分，不代表成功，也不撤销已完成操作</label>
        <button type="button" class="quiet" :disabled="confirmation !== entry.resource.name" @click="submit(true)"><ShieldCheck :size="17"/>{{ accept ? '结束此操作' : '只读核验对象变更' }}</button>
      </template>
      <template v-if="!intent || resumable">
        <p v-if="intent" class="notice">继续操作须提供原文件及原参数。已提交对象不会重复上传，未提交对象若有变化将停止。</p>
        <label v-if="mode !== 'import'">对象名称<input v-model="key" aria-label="R2 对象名称" :readonly="!!initial || !!intent" autocomplete="off" spellcheck="false"/></label>
        <template v-if="mode !== 'delete'">
          <div class="row"><button type="button" class="quiet" @click="picker?.click()"><Upload :size="17"/>{{ mode === 'import' ? '选择 R2 导出 ZIP' : '选择对象文件' }}</button><input ref="picker" type="file" :accept="mode === 'import' ? '.zip,application/zip' : undefined" hidden :disabled="locked" @change="choose"/></div>
          <p class="meta">{{ file?.name || '尚未选择文件' }}</p>
        </template>
        <template v-if="mode === 'write'">
          <label>存储类型<select v-model="storage" aria-label="R2 存储类型"><option value="Standard">标准</option><option value="InfrequentAccess">低频访问</option></select></label>
          <label>HTTP 元数据 JSON<textarea v-model="metadata" aria-label="R2 HTTP 元数据" rows="4" spellcheck="false"/></label>
        </template>
        <button type="button" class="quiet" :disabled="mode === 'delete' ? !key : !file" @click="readPreview"><Eye :size="17"/>预览对象变更</button>
        <template v-if="preview">
          <p class="meta">待提交 {{ preview.remaining }} 个对象 · {{ preview.bytes.toLocaleString() }} 字节 · {{ mode === 'delete' ? '已存在' : '覆盖' }} {{ preview.overwrite }} 个</p>
          <div class="table-scroll"><table><thead><tr><th>对象</th><th>变更</th></tr></thead><tbody><tr v-for="(target,index) in preview.targets" :key="target.key"><td class="mono">{{ target.key }}</td><td>{{ target.stage === 'verified' ? '保留已完成' : mode === 'delete' ? '删除' : preview.current[index]?.exists ? '覆盖' : '新建' }}</td></tr></tbody></table></div>
          <label v-if="!intent">输入完整存储桶名称确认<input v-model="confirmation" aria-label="确认 R2 存储桶" autocomplete="off"/></label>
          <label v-if="mode !== 'delete' && preview.overwrite" class="check-label"><input v-model="overwrite" type="checkbox"/>允许覆盖已有对象的正文、HTTP 元数据及存储类型</label>
          <label class="check-label"><input v-model="impact" type="checkbox"/>确认数据变更，已暂停其他写入方；配置备份不能恢复对象数据</label>
          <button type="button" class="primary" :disabled="!impact || confirmation !== entry.resource.name || (mode !== 'delete' && preview.overwrite > 0 && !overwrite)" @click="submit()"><Check :size="17"/>{{ intent ? '继续未提交对象' : mode === 'delete' ? '确认删除对象' : mode === 'import' ? '确认导入对象' : '确认上传对象' }}</button>
        </template>
      </template>
    </fieldset>
    <p v-if="locked" class="meta" role="status">{{ pending ? 'R2 任务处理中' : operation }}</p>
  </div>
</template>

<style scoped>
.r2-mutation p, .r2-mutation h3 { margin: 0; overflow-wrap: anywhere; }
.r2-mutation td { overflow-wrap: anywhere; }
.r2-mutation table { table-layout: fixed; }
.r2-mutation th:last-child { width: 96px; }
.r2-mutation textarea { font-family: monospace; }
</style>
