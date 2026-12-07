<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, ExternalLink, Pencil, Plus, RefreshCw, Save, Trash2, X } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { WorkerAccessSnapshot, WorkerRecord, WorkerRoute, WorkerSnapshot, WorkerZonesSnapshot } from '../appTypes'

const props = defineProps<{ accountId: string; workerName: string; mode: 'routes' | 'workers-dev'; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, message?: string]; busy: [value: boolean]; recordChanged: [] }>()
type Action = 'refresh' | 'zones' | 'create' | 'update' | 'delete' | 'configure' | 'acknowledge'
const snapshot = ref<WorkerAccessSnapshot>(), record = ref<WorkerRecord>(), zones = ref<WorkerZonesSnapshot>()
const scope = ref(props.mode === 'workers-dev' ? 'workers-dev' : '')
const error = ref(''), submitting = ref(false), pending = ref(false), loading = ref(false), taskId = ref('')
const action = ref<Action>('refresh'), form = ref<'' | Exclude<Action, 'refresh' | 'zones'>>('')
const selected = ref<WorkerRoute>(), pattern = ref(''), confirmation = ref(''), enabled = ref(false), previews = ref(false)
const busy = computed(() => !!props.maintenance || submitting.value || pending.value || loading.value)
const unresolved = computed(() => record.value?.accessIntent)
const canWrite = computed(() => record.value?.status === 'ready' && !record.value.domainIntent && !record.value.deleteIntent && !unresolved.value && !!snapshot.value && !snapshot.value.cacheMiss)
const zoneActive = computed(() => snapshot.value?.zone?.status === 'active' && !snapshot.value.zone.paused)
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/workers/${encodeURIComponent(props.workerName)}`
const zoneBase = `apps/accounts/${encodeURIComponent(props.accountId)}/worker-zones`
const controller = new AbortController()
let disposed = false, handled = ''

async function load() {
  if (!scope.value) return
  const result = await api<WorkerAccessSnapshot>(`${base}/access/${scope.value}`, 'GET', undefined, undefined, controller.signal)
  if (!disposed) { snapshot.value = result; record.value = result.record }
}
async function loadZones() {
  const result = await api<WorkerZonesSnapshot>(zoneBase, 'GET', undefined, undefined, controller.signal)
  if (disposed) return
  zones.value = result
  if (!scope.value) scope.value = result.items.find(zone => zone.status === 'active' && !zone.paused)?.id || result.items[0]?.id || ''
}
async function selectZone() {
  snapshot.value = undefined; error.value = ''; loading.value = true
  try { await load() } catch (cause) { if (!disposed) error.value = presentError(cause) }
  finally { loading.value = false }
  await start('refresh', true)
}
function openForm(kind: Exclude<Action, 'refresh' | 'zones'>, route?: WorkerRoute) {
  form.value = kind; selected.value = route; pattern.value = route?.pattern || ''; confirmation.value = ''; error.value = ''
  enabled.value = snapshot.value?.dev?.enabled ?? false; previews.value = snapshot.value?.dev?.previews_enabled ?? false
}
async function start(kind: Action, automatic = false) {
  if (busy.value || disposed || kind !== 'zones' && !scope.value) return
  submitting.value = true; action.value = kind; error.value = ''
  let result: Task | undefined
  try {
    let body: unknown = { automatic }
    if (!['refresh', 'zones'].includes(kind)) body = {
      confirmName: kind === 'delete' || kind === 'acknowledge' ? confirmation.value : props.workerName,
      revision: record.value?.revision,
      fingerprint: kind === 'update' || kind === 'delete' ? selected.value?.fingerprint : snapshot.value?.fingerprint,
      ...(kind === 'create' || kind === 'update' ? { pattern: pattern.value.trim() } : {}),
      ...(kind === 'update' || kind === 'delete' ? { routeId: selected.value?.id } : {}),
      ...(kind === 'configure' ? { enabled: enabled.value, previews: previews.value } : {}),
    }
    result = await api<Task>(kind === 'zones' ? `${zoneBase}/refresh` : `${base}/access/${scope.value}/${kind}`, 'POST', body)
    taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state)
    emit('changed', result, automatic ? undefined : { refresh: '正在刷新访问设置', zones: '正在刷新区域', create: '正在添加路由', update: '正在修改路由', delete: '正在删除路由', configure: '正在保存 workers.dev 设置', acknowledge: '正在核对当前状态' }[kind])
  } catch (cause) { if (!disposed) error.value = presentError(cause) }
  finally { submitting.value = false }
  if (result && !pending.value) await finish(result)
}
async function finish(result: Task) {
  if (disposed || handled === result.taskId) return
  handled = result.taskId; pending.value = false; loading.value = true
  const wasZones = action.value === 'zones'
  let loaded = false
  try {
    if (wasZones) await loadZones()
    await load(); emit('recordChanged'); loaded = true
  } catch (cause) { if (!disposed) error.value = presentError(cause) }
  finally { loading.value = false }
  if (result.state === 'succeeded') {
    if (!['refresh', 'zones'].includes(action.value)) form.value = ''
  } else if (result.result?.verifyRequired === true) form.value = ''
  else error.value = result.error ? presentError(result.error) : '操作未完成，详情见日志。'
  if (wasZones && result.state === 'succeeded' && loaded) await start('refresh', true)
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
watch(busy, value => emit('busy', value), { immediate: true })
onMounted(async () => {
  loading.value = true
  try {
    const initial = await api<WorkerSnapshot>(base, 'GET', undefined, undefined, controller.signal)
    if (disposed) return
    record.value = initial.record
    if (props.mode === 'routes') {
      const pendingScope = record.value?.accessIntent?.scope
      if (pendingScope && pendingScope !== 'workers-dev') scope.value = pendingScope
      await loadZones()
    }
    await load()
  } catch (cause) { if (!disposed) error.value = presentError(cause) }
  finally { loading.value = false }
  if (props.mode === 'routes' && (!zones.value || zones.value.cacheMiss || zones.value.stale)) await start('zones', true)
  else await start('refresh', true)
})
onUnmounted(() => { disposed = true; controller.abort(); emit('busy', false) })
</script>

<template>
  <div class="worker-domain-pane">
    <div class="section-title"><h3 class="subsection-title">{{ mode === 'routes' ? 'Worker 路由' : 'workers.dev' }}</h3><div class="row">
      <button v-if="mode === 'routes'" class="quiet" type="button" :disabled="busy || !canWrite || !zoneActive || !!form" @click="openForm('create')"><Plus :size="17"/>添加路由</button>
      <button v-else class="quiet" type="button" :disabled="busy || !canWrite || !!form" @click="openForm('configure')"><Pencil :size="17"/>访问设置</button>
      <button class="icon-button quiet" type="button" title="刷新访问设置" aria-label="刷新访问设置" :disabled="busy || !scope || !!form" @click="start('refresh')"><RefreshCw :size="18"/></button>
    </div></div>
    <div v-if="mode === 'routes'" class="worker-zone-picker">
      <label>区域<select v-model="scope" :disabled="busy || !!form" @change="selectZone"><option value="" disabled>选择区域</option><option v-if="scope && !zones?.items.some(zone => zone.id === scope)" :value="scope">待核验区域 {{ scope }}</option><option v-for="zone in zones?.items" :key="zone.id" :value="zone.id">{{ zone.name }}{{ zone.status !== 'active' || zone.paused ? '（不可用）' : '' }}</option></select></label>
      <button class="icon-button quiet" type="button" title="刷新区域" aria-label="刷新区域" :disabled="busy || !!form" @click="start('zones')"><RefreshCw :size="18"/></button>
    </div>
    <p v-if="error" class="notice error-notice" role="alert">{{ error }}</p>
    <p v-if="record?.status !== 'ready'" class="meta">接管并完成部署核验后可修改。</p>
    <p v-if="record?.domainIntent" class="notice">有待核验的自定义域名操作，请先在域名页核对。</p>
    <div v-if="unresolved" class="notice">
      <p>{{ unresolved.scope === 'workers-dev' ? 'workers.dev 设置' : '路由操作' }}结果待核验{{ unresolved.pattern ? `：${unresolved.pattern}` : '' }}。</p>
      <button v-if="unresolved.scope === scope" class="quiet" type="button" :disabled="busy || !!form" @click="openForm('acknowledge')"><Check :size="17"/>核对并接受当前状态</button>
      <button v-else-if="mode === 'routes' && unresolved.scope !== 'workers-dev'" class="quiet" type="button" :disabled="busy || !!form" @click="scope = unresolved.scope; selectZone()"><RefreshCw :size="17"/>读取待核验区域</button>
      <p v-else class="meta">请切换到{{ unresolved.scope === 'workers-dev' ? ' workers.dev ' : '路由' }}页核对。</p>
    </div>
    <template v-if="snapshot && !snapshot.cacheMiss">
      <template v-if="mode === 'routes'">
        <ul v-if="snapshot.items.length" class="worker-domain-list">
          <li v-for="route in snapshot.items" :key="route.id">
            <div><span class="mono">{{ route.pattern }}</span><div class="meta">{{ route.script === workerName ? '当前 Worker' : route.script || '排除规则（不执行 Worker）' }}{{ !route.editable ? ' · 含未支持的设置，只读' : '' }}</div></div>
            <div v-if="route.script === workerName" class="row">
              <button class="icon-button quiet" type="button" :title="`修改 ${route.pattern}`" :aria-label="`修改 ${route.pattern}`" :disabled="busy || !canWrite || !zoneActive || !route.editable || !!form" @click="openForm('update', route)"><Pencil :size="18"/></button>
              <button class="icon-button quiet danger" type="button" :title="`删除 ${route.pattern}`" :aria-label="`删除 ${route.pattern}`" :disabled="busy || !canWrite || !route.editable || !!form" @click="openForm('delete', route)"><Trash2 :size="18"/></button>
            </div>
          </li>
        </ul>
        <p v-else class="meta">此区域暂无 Worker 路由</p>
      </template>
      <template v-else-if="snapshot.dev">
        <dl class="worker-detail-grid">
          <div><dt>workers.dev 访问</dt><dd>{{ snapshot.dev.enabled ? '已启用' : '已关闭' }}</dd></div>
          <div><dt>版本预览地址</dt><dd>{{ snapshot.dev.previews_enabled ? '已启用' : '已关闭' }}</dd></div>
        </dl>
        <a v-if="snapshot.dev.hostname && snapshot.dev.enabled" class="action-link" :href="`https://${snapshot.dev.hostname}`" target="_blank" rel="noopener noreferrer">{{ snapshot.dev.hostname }}<ExternalLink :size="15"/></a>
        <p v-else-if="snapshot.dev.hostname" class="meta">{{ snapshot.dev.hostname }}</p>
        <p v-if="snapshot.dev.addressError" class="meta">地址暂不可用：{{ snapshot.dev.addressError }}</p>
      </template>
    </template>
    <p v-else class="meta" role="status">{{ busy ? '正在读取访问设置' : mode === 'routes' && !scope ? '暂无可用区域，可检查 Token 的 Zone Read 权限后刷新。' : '尚未读取访问设置' }}</p>
    <form v-if="form" class="worker-adopt-form" @submit.prevent="start(form as Exclude<Action, 'refresh' | 'zones'>)">
      <div class="section-title"><h3 class="subsection-title">{{ { create: '添加路由', update: '修改路由', delete: '删除路由', configure: '访问设置', acknowledge: '接受当前状态' }[form] }}</h3><button class="icon-button quiet" type="button" title="取消" aria-label="取消访问设置" :disabled="busy" @click="form = ''"><X :size="18"/></button></div>
      <template v-if="form === 'create' || form === 'update'">
        <label>匹配规则<input v-model="pattern" required maxlength="2048" placeholder="https://*.example.com/api/*" :disabled="busy" autocomplete="off" spellcheck="false"/></label>
        <p>匹配请求将交给 {{ workerName }}。主机名需有已代理的 DNS 记录；路由不会自动添加 DNS。重叠路由按 Cloudflare 匹配规则生效。</p>
        <button class="primary" :disabled="busy || !canWrite || !pattern.trim()"><Save :size="17"/>保存路由</button>
      </template>
      <template v-else-if="form === 'configure'">
        <label class="check-label"><input v-model="enabled" type="checkbox" :disabled="busy"/>启用 workers.dev 访问</label>
        <label class="check-label"><input v-model="previews" type="checkbox" :disabled="busy"/>启用版本预览地址</label>
        <p>仅修改此 Worker 的 workers.dev 和预览访问；自定义域名、路由、Cron 和其他调用入口不受影响。</p>
        <button class="primary" :disabled="busy || !canWrite || enabled === snapshot?.dev?.enabled && previews === snapshot?.dev?.previews_enabled"><Save :size="17"/>保存访问设置</button>
      </template>
      <template v-else>
        <p v-if="form === 'delete'">删除 {{ selected?.pattern }} 路由，保留 Worker、DNS 记录及数据资源。请求可能继续匹配其他路由或回源。</p>
        <p v-else>重新读取远端后结束此次待核验记录，不重试原操作，也不表示原操作已成功。</p>
        <label>输入 Worker 名称确认<input v-model="confirmation" :disabled="busy" :placeholder="workerName" autocomplete="off" spellcheck="false"/></label>
        <button :class="form === 'delete' ? 'quiet danger' : 'primary'" :disabled="busy || confirmation !== workerName"><Check :size="17"/>{{ form === 'delete' ? '确认删除路由' : '确认当前状态' }}</button>
      </template>
    </form>
  </div>
</template>
