<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { ArrowLeft, Check, Eye, ShieldCheck, Upload } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { ManagedResource } from '../appTypes'
import type { Task } from '../types'
import type { KVInputValue, KVMutationPreview } from '../kvContent'

const props = defineProps<{ accountId: string; entry: ManagedResource; mode: 'write' | 'delete' | 'import'; initial?: KVInputValue; tasks: Task[]; disabled?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; changed: [task: Task, message: string]; reload: []; close: [] }>()
const draft = ref<KVInputValue>({ key: '', encoding: 'utf8', data: '', metadataJSON: 'null', ...props.initial })
const expiration = ref(props.initial?.expiration ? String(props.initial.expiration) : '')
const file = ref<File>(), skipExpired = ref(false), preview = ref<KVMutationPreview>()
const valuePicker = ref<HTMLInputElement>(), archivePicker = ref<HTMLInputElement>()
const confirmation = ref(''), overwrite = ref(false), dataLoss = ref(false), acceptUnchecked = ref(false)
const operation = ref(''), pending = ref(false), taskId = ref('')
const busy = computed(() => !!operation.value || pending.value)
const intent = computed(() => props.entry.kvIntent)
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/resources/managed/${encodeURIComponent(props.entry.id)}/kv`
const controller = new AbortController(), handled = new Set<string>()
let disposed = false, requestKey = '', requestSignature = ''
watch(busy, value => emit('busy', value), { immediate: true })
watch([draft, expiration, file, skipExpired, () => props.entry.revision], () => { preview.value = undefined; overwrite.value = false; dataLoss.value = false }, { deep: true })
function request() {
  if (expiration.value && (!/^\d+$/.test(expiration.value) || !Number.isSafeInteger(Number(expiration.value)))) throw new Error('过期时间须为有效的 Unix 秒数')
  return { revision: props.entry.revision, mode: props.mode, skipExpired: props.mode === 'import' && skipExpired.value,
    ...(props.mode === 'write' ? { values: [{ ...draft.value, expiration: expiration.value ? Number(expiration.value) : undefined }] } : props.mode === 'delete' ? { keys: [draft.value.key] } : {}),
    fingerprint: preview.value?.fingerprint || '', confirmName: confirmation.value, confirmOverwrite: overwrite.value, confirmDataLoss: dataLoss.value }
}
function payload(body: ReturnType<typeof request>) {
  if (props.mode !== 'import') return body
  if (!file.value) throw new Error('请选择 KV 导出 ZIP')
  const form = new FormData(); form.append('request', JSON.stringify(body)); form.append('file', file.value)
  return form
}
async function chooseValue(event: Event) {
  const input = event.target as HTMLInputElement, selected = input.files?.[0]
  input.value = ''
  if (!selected || busy.value) return
  if (selected.size > 25 * 1024 * 1024) { reportError(new Error('键值文件不能超过 25 MiB')); return }
  operation.value = '正在读取键值文件'
  try {
    const bytes = new Uint8Array(await selected.arrayBuffer())
    let binary = ''
    for (let offset = 0; offset < bytes.length; offset += 8192) binary += String.fromCharCode(...bytes.subarray(offset, offset + 8192))
    if (!disposed) { draft.value.data = btoa(binary); draft.value.encoding = 'base64' }
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { if (!disposed) operation.value = '' }
}
function chooseArchive(event: Event) {
  const input = event.target as HTMLInputElement, selected = input.files?.[0]; input.value = ''
  if (selected && selected.size > 72 * 1024 * 1024) { reportError(new Error('KV ZIP 不能超过 72 MiB')); return }
  file.value = selected
}
async function readPreview() {
  if (busy.value || props.disabled || intent.value) return
  operation.value = '正在核对目标键内容'; preview.value = undefined
  try {
    const result = await api<KVMutationPreview>(`${base}/preview`, 'POST', payload(request()), undefined, controller.signal)
    if (!disposed) preview.value = result
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { if (!disposed) operation.value = '' }
}
function finish(result: Task) {
  if (disposed || handled.has(result.taskId)) return
  handled.add(result.taskId); pending.value = false; emit('reload')
  if (result.result?.kvVerified === true || result.result?.acceptedUnchecked === true) emit('close')
}
async function submit(resolve = false) {
  if (busy.value || props.disabled || confirmation.value !== props.entry.resource.name) return
  if (!resolve && (!preview.value || !dataLoss.value || preview.value.overwrite > 0 && props.mode !== 'delete' && !overwrite.value)) return
  if (resolve && !intent.value) return
  operation.value = resolve ? '正在核验键状态' : '正在提交数据变更'
  try {
    const body = resolve ? { revision: props.entry.revision, operationId: intent.value!.taskId, confirmName: confirmation.value, acceptUnchecked: acceptUnchecked.value } : request()
    const signature = JSON.stringify({ body, file: preview.value?.requestSha256, action: resolve ? 'resolve' : 'apply' })
    if (!requestKey || signature !== requestSignature) { requestSignature = signature; requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('') }
    const result = await api<Task>(`${base}/${resolve ? 'resolve' : 'apply'}`, 'POST', resolve ? body : payload(body as ReturnType<typeof request>), requestKey, controller.signal)
    if (disposed) return
    requestKey = ''; requestSignature = ''; taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state)
    emit('changed', result, resolve ? 'KV 核验任务已创建' : 'KV 数据变更任务已创建')
    const observed = props.tasks.find(item => item.taskId === result.taskId)
    if (observed && !activeTaskStates.includes(observed.state)) finish(observed)
    else if (!pending.value) finish(result)
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { if (!disposed) operation.value = '' }
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) finish(result) })
onUnmounted(() => { disposed = true; controller.abort(); emit('busy', false); draft.value.data = ''; draft.value.metadataJSON = ''; file.value = undefined })
</script>

<template>
  <div class="form-stack kv-mutation">
    <div class="section-title"><h3 class="subsection-title">{{ intent ? 'KV 数据变更待核验' : mode === 'write' ? '写入键值' : mode === 'delete' ? '删除键' : '导入 KV 数据' }}</h3><button type="button" class="quiet" :disabled="busy" @click="emit('close')"><ArrowLeft :size="17"/>返回内容</button></div>
    <fieldset class="settings-fields form-stack" :disabled="busy || disabled">
      <template v-if="intent">
        <p class="notice">{{ intent.targets.length }} 个键的变更结果待核验。只读检查当前内容，不会重放写入；配置备份不含原始值。</p>
        <p class="meta">{{ new Date(intent.createdAt).toLocaleString() }} · {{ intent.mode }}</p>
        <label>输入完整命名空间名称确认<input v-model="confirmation" aria-label="确认 KV 命名空间" autocomplete="off"/></label>
        <label class="check-label"><input v-model="acceptUnchecked" type="checkbox"/>明确接受未核验结果，仅解除本地操作锁，不表示写入成功</label>
        <button type="button" class="primary" :disabled="confirmation !== entry.resource.name" @click="submit(true)"><ShieldCheck :size="17"/>{{ acceptUnchecked ? '接受未核验结果' : '只读核验数据变更' }}</button>
      </template>
      <template v-else>
        <template v-if="mode !== 'import'">
          <label>键名<input v-model="draft.key" aria-label="KV 键名" :readonly="mode === 'delete' || !!initial?.key" autocomplete="off" spellcheck="false"/></label>
          <template v-if="mode === 'write'">
            <label>值编码<select v-model="draft.encoding" aria-label="值编码"><option value="utf8">UTF-8 文本</option><option value="base64">Base64 二进制</option></select></label>
            <label>完整键值<textarea v-model="draft.data" aria-label="完整 KV 键值" rows="8" spellcheck="false"/></label>
            <div class="row"><button type="button" class="quiet" @click="valuePicker?.click()"><Upload :size="17"/>选择键值文件</button><input ref="valuePicker" type="file" hidden :disabled="busy" @change="chooseValue"/></div>
            <label>元数据 JSON<textarea v-model="draft.metadataJSON" aria-label="KV 元数据 JSON" rows="3" spellcheck="false"/></label>
            <label>绝对过期时间（Unix 秒，空为不过期）<input v-model="expiration" aria-label="KV 过期时间" inputmode="numeric"/></label>
          </template>
        </template>
        <template v-else>
          <div class="row"><button type="button" class="quiet" @click="archivePicker?.click()"><Upload :size="17"/>选择 KV 导出 ZIP</button><input ref="archivePicker" type="file" accept=".zip,application/zip" hidden :disabled="busy" @change="chooseArchive"/></div>
          <p class="meta">{{ file?.name || '尚未选择文件' }}</p>
          <label class="check-label"><input v-model="skipExpired" type="checkbox"/>跳过已过期或将在 60 秒内过期的键；保留其余键的绝对过期时间</label>
        </template>
        <button type="button" class="quiet" :disabled="mode === 'import' ? !file : !draft.key" @click="readPreview"><Eye :size="17"/>预览数据变更</button>
        <template v-if="preview">
          <p class="meta">{{ preview.targets.length }} 个目标键 · {{ preview.bytes.toLocaleString() }} 字节 · {{ mode === 'delete' ? '已存在' : '覆盖' }} {{ preview.overwrite }} 个 · 跳过 {{ preview.skipped.length }} 个</p>
          <div class="table-scroll"><table><thead><tr><th>键名</th><th>变更</th><th>目标字节</th></tr></thead><tbody><tr v-for="(target,index) in preview.targets" :key="target.key"><td class="mono">{{ target.key }}</td><td>{{ mode === 'delete' ? '删除' : preview.current[index]?.exists ? '覆盖' : '新建' }}</td><td>{{ target.size.toLocaleString() }}</td></tr></tbody></table></div>
          <p v-if="preview.skipped.length" class="meta">跳过：{{ preview.skipped.join('、') }}</p>
          <label>输入完整命名空间名称确认<input v-model="confirmation" aria-label="确认 KV 命名空间" autocomplete="off"/></label>
          <label v-if="mode !== 'delete' && preview.overwrite" class="check-label"><input v-model="overwrite" type="checkbox"/>允许覆盖已存在键的值、元数据和过期时间</label>
          <label class="check-label"><input v-model="dataLoss" type="checkbox"/>确认数据变更，旧值无法通过配置备份或应用版本回滚恢复</label>
          <button type="button" class="primary" :disabled="!dataLoss || confirmation !== entry.resource.name || (mode !== 'delete' && preview.overwrite > 0 && !overwrite)" @click="submit()"><Check :size="17"/>{{ mode === 'delete' ? '确认删除键' : mode === 'import' ? '确认导入数据' : '确认写入键值' }}</button>
        </template>
      </template>
    </fieldset>
    <p v-if="busy" class="meta" role="status">{{ pending ? 'KV 任务处理中' : operation }}</p>
  </div>
</template>

<style scoped>
.kv-mutation p, .kv-mutation h3 { margin: 0; }
.kv-mutation td { overflow-wrap: anywhere; }
.kv-mutation table { table-layout: fixed; }
.kv-mutation th:nth-child(2) { width: 64px; }
.kv-mutation th:nth-child(3) { width: 80px; }
.kv-mutation p { overflow-wrap: anywhere; }
.kv-mutation textarea { font-family: monospace; }
</style>
