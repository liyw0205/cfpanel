<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, FileClock, Pencil, Plus, RefreshCw, Save, Trash2, X } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import { normalizeWorkerCrons, workerCronHistoryDraft, workerCronSourceDraft } from '../workerCrons.mjs'
import type { WorkerCronsSnapshot, WorkerHistoryDetail } from '../appTypes'
import type { Task } from '../types'

const props = defineProps<{ accountId: string; workerName: string; tasks: Task[]; maintenance?: boolean; historyId?: string }>()
const emit = defineEmits<{ changed: [task?: Task, message?: string]; busy: [value: boolean]; recordChanged: [] }>()
type Action = 'refresh' | 'configure' | 'acknowledge'
type Form = '' | 'configure' | 'delete' | 'clear' | 'acknowledge'
const snapshot = ref<WorkerCronsSnapshot>(), root = ref<HTMLElement>()
const form = ref<Form>(''), draft = ref<string[]>([]), confirmation = ref(''), origin = ref('')
const loading = ref(false), submitting = ref(false), pending = ref(false), failed = ref(false)
const taskId = ref(''), action = ref<Action>('refresh')
const busy = computed(() => !!props.maintenance || loading.value || submitting.value || pending.value)
const record = computed(() => snapshot.value?.record)
const unresolved = computed(() => record.value?.cronIntent)
const canWrite = computed(() => !!snapshot.value && !snapshot.value.cacheMiss && !snapshot.value.stale && snapshot.value.editable && record.value?.status === 'ready' && !record.value.domainIntent && !record.value.accessIntent && !record.value.deleteIntent && record.value.rollback?.status !== 'unknown' && !unresolved.value)
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const validation = computed(() => {
  if (form.value !== 'configure') return ''
  try { normalizeWorkerCrons(draft.value); return '' } catch (cause) { return cause instanceof Error ? cause.message : 'Cron 输入无效' }
})
const unchanged = computed(() => {
  try { return JSON.stringify(normalizeWorkerCrons(draft.value)) === JSON.stringify(snapshot.value?.items.map(item => item.cron)) } catch { return false }
})
const source = computed(() => record.value?.buildSource?.receipt.params.cronTriggers)
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/workers/${encodeURIComponent(props.workerName)}`
const lifetime = new AbortController()
let disposed = false, handled = '', automatic = false, historyConsumed = false

async function request<T>(path: string, method = 'GET', body?: unknown): Promise<T> {
  const controller = new AbortController()
  const stop = () => controller.abort()
  lifetime.signal.addEventListener('abort', stop, { once: true })
  const timer = setTimeout(stop, method === 'GET' ? 10000 : 50000)
  try { return await api<T>(path, method, body, undefined, controller.signal) }
  finally { clearTimeout(timer); lifetime.signal.removeEventListener('abort', stop) }
}
async function load() {
  const value = await request<WorkerCronsSnapshot>(`${base}/crons`)
  if (!disposed) { snapshot.value = value; failed.value = false }
}
function openForm(kind: Form, values: string[], label = '') {
  if (disposed || busy.value || kind !== 'acknowledge' && !canWrite.value) return
  draft.value = [...values]; confirmation.value = ''; origin.value = label; form.value = kind
}
async function edit(index?: number) {
  openForm('configure', snapshot.value?.items.map(item => item.cron) || [])
  if (!form.value) return
  if (index === undefined) { draft.value.push(''); index = draft.value.length - 1 }
  await nextTick()
  root.value?.querySelectorAll<HTMLInputElement>('.cron-input')[index]?.focus()
}
function loadSource() {
  if (busy.value || !canWrite.value || !source.value) return
  try { openForm('configure', workerCronSourceDraft(source.value), '最近源码部署') }
  catch (cause) { reportError(cause) }
}
async function loadHistory() {
  if (!props.historyId || historyConsumed || disposed || busy.value || !canWrite.value) return
  historyConsumed = true; loading.value = true
  let values: string[] | undefined
  try {
    const detail = await request<WorkerHistoryDetail>(`${base}/history/${encodeURIComponent(props.historyId)}`)
    values = workerCronHistoryDraft(detail, record.value?.accountId, props.workerName)
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { loading.value = false }
  if (values !== undefined) openForm('configure', values, '历史快照')
}
async function finish(value: Task) {
  if (disposed || handled === value.taskId) return
  handled = value.taskId; pending.value = false; loading.value = true
  try { await load(); if (!disposed) emit('recordChanged') }
  catch (cause) { if (!disposed) { failed.value = true; if (!automatic && action.value !== 'refresh') reportError(cause) } }
  finally { loading.value = false }
  if (disposed) return
  if (value.state === 'succeeded' && action.value !== 'refresh' || value.result?.verifyRequired === true) form.value = ''
  await loadHistory()
}
async function start(kind: Action, isAutomatic = false) {
  if (busy.value || disposed || kind === 'configure' && (!canWrite.value || confirmation.value !== props.workerName || validation.value || unchanged.value) || kind === 'acknowledge' && (!unresolved.value || confirmation.value !== props.workerName)) return
  submitting.value = true; action.value = kind; automatic = isAutomatic; failed.value = false
  let value: Task | undefined
  try {
    const body = kind === 'refresh' ? { automatic: isAutomatic } : {
      confirmName: confirmation.value, revision: record.value?.revision, fingerprint: snapshot.value?.fingerprint,
      ...(kind === 'configure' ? { crons: normalizeWorkerCrons(draft.value) } : {}),
    }
    value = await request<Task>(`${base}/crons/${kind}`, 'POST', body)
    if (disposed) return
    taskId.value = value.taskId; pending.value = activeTaskStates.includes(value.state)
    emit('changed', value, kind === 'refresh' || isAutomatic ? undefined : kind === 'configure' ? '正在保存 Cron 触发器' : '正在核对当前 Cron 状态')
  } catch (cause) {
    if (!disposed) { failed.value = true; if (!isAutomatic && kind !== 'refresh') reportError(cause) }
  } finally { submitting.value = false }
  if (value && !pending.value) await finish(value)
  else if (!value && kind !== 'refresh' && !disposed) {
    try { await load() } catch { /* The next read-only refresh can recover a lost command response. */ }
    await start('refresh', true)
  }
}
watch(task, value => { if (value && !activeTaskStates.includes(value.state)) void finish(value) })
watch(() => busy.value || !!form.value, value => emit('busy', value), { immediate: true })
onMounted(async () => {
  loading.value = true
  try { await load() } catch { if (!disposed) failed.value = true }
  finally { loading.value = false }
  if (!snapshot.value || snapshot.value.cacheMiss || snapshot.value.stale || unresolved.value) await start('refresh', true)
  await loadHistory()
})
onUnmounted(() => { disposed = true; lifetime.abort(); draft.value = []; emit('busy', false) })
</script>

<template>
  <div ref="root" class="form-stack worker-crons">
    <div class="section-title"><h3 class="subsection-title">Cron 触发器</h3><div class="row">
      <button class="quiet" type="button" :disabled="busy || !canWrite || !!form" @click="edit()"><Plus :size="17"/>添加</button>
      <button class="icon-button quiet" type="button" title="刷新 Cron" aria-label="刷新 Cron" :disabled="busy || !!form" @click="start('refresh')"><RefreshCw :size="18"/></button>
    </div></div>
    <div v-if="unresolved" class="notice" role="status">
      <p>Cron 修改结果待核验，未重复提交。</p>
      <button class="quiet" type="button" :disabled="busy || !!form || !snapshot || snapshot.cacheMiss" @click="openForm('acknowledge', [])"><Check :size="17"/>核对并接受当前状态</button>
    </div>
    <p v-else-if="record?.status !== 'ready'" class="meta">接管并完成部署核验后可修改。</p>
    <p v-else-if="record?.domainIntent || record?.accessIntent || record?.deleteIntent || record?.rollback?.status === 'unknown'" class="meta">其他操作仍待核验，请先处理对应记录。</p>
    <template v-if="snapshot && !snapshot.cacheMiss">
      <p class="meta">{{ snapshot.items.length }} 条 · UTC · {{ new Date(snapshot.checkedAt).toLocaleString() }}</p>
      <p v-if="!snapshot.editable" class="meta">含未支持的远端配置，仅可查看；面板不会覆盖这些配置。</p>
      <ul v-if="snapshot.items.length" class="worker-domain-list">
        <li v-for="(item, index) in snapshot.items" :key="item.cron"><div><span class="mono">{{ item.cron }}</span><div v-if="!item.editable" class="meta">扩展配置，只读</div></div><div class="row">
          <button class="icon-button quiet" type="button" :title="`修改 ${item.cron}`" :aria-label="`修改 ${item.cron}`" :disabled="busy || !canWrite || !!form" @click="edit(index)"><Pencil :size="18"/></button>
          <button class="icon-button quiet danger" type="button" :title="`删除 ${item.cron}`" :aria-label="`删除 ${item.cron}`" :disabled="busy || !canWrite || !!form" @click="openForm('delete', snapshot.items.filter((_, i) => i !== index).map(row => row.cron), item.cron)"><Trash2 :size="18"/></button>
        </div></li>
      </ul>
      <p v-else class="meta">暂无 Cron 触发器</p>
      <div class="row">
        <button v-if="source" class="quiet" type="button" :disabled="busy || !canWrite || !!form" @click="loadSource"><FileClock :size="17"/>载入源码 Cron 草稿</button>
        <button v-if="snapshot.items.length" class="quiet danger" type="button" :disabled="busy || !canWrite || !!form" @click="openForm('clear', [])"><Trash2 :size="17"/>清空</button>
      </div>
    </template>
    <p v-else class="meta" role="status">{{ busy ? '正在读取 Cron' : failed ? '本次读取未完成，可重新刷新。' : '尚未读取 Cron' }}</p>
    <form v-if="form" class="worker-adopt-form" @submit.prevent="start(form === 'acknowledge' ? 'acknowledge' : 'configure')">
      <div class="section-title"><h3 class="subsection-title">{{ { configure: 'Cron 草稿', delete: '删除 Cron', clear: '清空 Cron', acknowledge: '接受当前 Cron 状态' }[form] }}</h3><button class="icon-button quiet" type="button" title="取消" aria-label="取消 Cron 草稿" :disabled="busy" @click="form = ''"><X :size="18"/></button></div>
      <template v-if="form === 'configure'">
        <p v-if="origin" class="meta">{{ origin }} · {{ draft.length }} 条，尚未保存</p>
        <div v-for="(_, index) in draft" :key="index" class="cron-row"><label>Cron {{ index + 1 }}<input v-model="draft[index]" class="cron-input mono" required maxlength="128" placeholder="*/5 * * * *" :disabled="busy" autocomplete="off" spellcheck="false"/></label><button class="icon-button quiet danger" type="button" :title="`移除草稿 ${index + 1}`" :aria-label="`移除草稿 ${index + 1}`" :disabled="busy" @click="draft.splice(index, 1)"><Trash2 :size="18"/></button></div>
        <button class="quiet" type="button" :disabled="busy || draft.length >= 1000" @click="draft.push('')"><Plus :size="17"/>添加表达式</button>
        <p v-if="validation" class="meta" role="status">{{ validation }}</p>
        <p v-if="!draft.length" class="meta">保存空草稿将清空全部 Cron 触发器。</p>
      </template>
      <p v-else-if="form === 'delete'">删除 {{ origin }}，其余 Cron 保留。</p>
      <p v-else-if="form === 'clear'">清空此 Worker 的全部 Cron 触发器。</p>
      <p v-else>重新读取并接受当前 Cron 状态，仅结束待核验记录，不重试原修改，也不表示原修改成功。</p>
      <p v-if="form !== 'acknowledge'" class="meta">采用 UTC，调用 scheduled()。Cloudflare 配置传播最多可能需要 15 分钟；代码部署及版本回滚不会修改 Cron。</p>
      <label>输入 Worker 名称确认<input v-model="confirmation" :disabled="busy" :placeholder="workerName" autocomplete="off" spellcheck="false"/></label>
      <button :class="form === 'delete' || form === 'clear' ? 'quiet danger' : 'primary'" :disabled="busy || confirmation !== workerName || form !== 'acknowledge' && (!canWrite || !!validation || unchanged)"><Check v-if="form === 'acknowledge'" :size="17"/><Save v-else :size="17"/>{{ form === 'acknowledge' ? '确认当前状态' : form === 'delete' ? '确认删除' : form === 'clear' ? '确认清空' : '保存 Cron' }}</button>
    </form>
  </div>
</template>

<style scoped>
.worker-crons { min-width: 0; }
.worker-crons .row { flex-wrap: wrap; }
.cron-row { display: flex; align-items: end; gap: 8px; }
.cron-row label { flex: 1; min-width: 0; }
.cron-row button { flex-shrink: 0; }
.worker-crons .mono { overflow-wrap: anywhere; }
</style>
