<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ArrowLeft, Check, Database, Eye, List, Plus, RefreshCw, ShieldCheck, Trash2, Unlink } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { ManagedResource, ResourceDeletePreview, WorkerResource } from '../appTypes'
import EditorDialog from './EditorDialog.vue'
import ResourceCreateDialog from './ResourceCreateDialog.vue'
import ResourceKVPane from './ResourceKVPane.vue'
import ResourceD1Pane from './ResourceD1Pane.vue'
import ResourceR2Pane from './ResourceR2Pane.vue'

const props = defineProps<{ accountId: string; provider: 'workers' | 'pages'; tasks: Task[]; disabled?: boolean }>()
const emit = defineEmits<{ close: []; changed: [task?: Task, message?: string]; busy: [value: boolean] }>()
const items = ref<ManagedResource[]>([]), selected = ref(''), mode = ref<'list' | 'register'>('list'), creating = ref(false)
const contentOpen = ref(false), contentBusy = ref(false)
const preview = ref<ResourceDeletePreview>(), confirmation = ref(''), dataLoss = ref(false), scope = ref(false), forget = ref(false), outcome = ref('')
const type = ref('kv_namespace'), jurisdiction = ref(''), candidates = ref<WorkerResource[]>([]), candidate = ref('')
const loading = ref(false), candidateLoading = ref(false), submitting = ref(false), pending = ref(false), taskId = ref('')
const entry = computed(() => items.value.find(item => item.id === selected.value))
const resource = computed(() => candidates.value.find(item => item.id === candidate.value))
const busy = computed(() => loading.value || candidateLoading.value || submitting.value || pending.value || contentBusy.value)
const deletable = computed(() => !!entry.value && !entry.value.deleteIntent && !entry.value.kvIntent && !entry.value.d1Intent && !entry.value.r2Intent && preview.value?.record.id === entry.value.id && preview.value.record.revision === entry.value.revision && preview.value.scanComplete && !preview.value.blockers.length)
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/resources`
const controller = new AbortController(), handled = new Set<string>()
let disposed = false, candidateController: AbortController | undefined, candidateEpoch = 0, requestKey = '', requestBody = ''
watch(busy, value => emit('busy', value), { immediate: true })
watch(selected, () => { preview.value = undefined; confirmation.value = ''; dataLoss.value = false; scope.value = false; forget.value = false; outcome.value = '' })
watch(() => entry.value?.revision, () => { preview.value = undefined; dataLoss.value = false; scope.value = false; forget.value = false })
watch(type, () => { jurisdiction.value = ''; confirmation.value = '' })
watch(candidate, () => { confirmation.value = '' })
watch([type, jurisdiction, mode], () => { if (mode.value === 'register') void loadCandidates() })

async function load() {
  loading.value = true
  try {
    const result = await api<{items: ManagedResource[]}>(`${base}/managed`, 'GET', undefined, undefined, controller.signal)
    if (disposed) return
    items.value = result.items
    if (!items.value.some(item => item.id === selected.value)) selected.value = ''
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { if (!disposed) loading.value = false }
}
async function loadCandidates() {
  const epoch = ++candidateEpoch
  candidateController?.abort(); candidateController = new AbortController()
  const abort = candidateController
  candidates.value = []; candidate.value = ''; candidateLoading.value = true
  try {
    const query = new URLSearchParams({ type: type.value, jurisdiction: jurisdiction.value, provider: props.provider })
    const result = await api<{items: WorkerResource[]}>(`${base}?${query}`, 'GET', undefined, undefined, abort.signal)
    if (!disposed && epoch === candidateEpoch) candidates.value = result.items
  } catch (cause) { if (!disposed && epoch === candidateEpoch && !abort.signal.aborted) reportError(cause) }
  finally { if (!disposed && epoch === candidateEpoch) candidateLoading.value = false }
}
async function finish(result: Task) {
  if (disposed || handled.has(result.taskId)) return
  handled.add(result.taskId); pending.value = false
  await load()
  if (disposed) return
  const value = result.result
  if (result.state === 'succeeded' && result.kind === 'apps.resources.preview' && value?.preview) {
    const next = value.preview as ResourceDeletePreview
    if (entry.value?.id === next.record.id && entry.value.revision === next.record.revision) preview.value = next
  }
  if (value?.registered && value.record) { mode.value = 'list'; selected.value = (value.record as ManagedResource).id }
  if (value?.outcome && value.entryId === selected.value) outcome.value = String(value.outcome)
}
async function start(action: 'preview' | 'delete' | 'verify' | 'accept' | 'forget' | 'register') {
  if (busy.value || props.disabled) return
  if (action === 'register' ? !resource.value || confirmation.value !== resource.value.name : !entry.value) return
  if (!['preview', 'register'].includes(action) && confirmation.value !== entry.value?.resource.name) return
  if (action === 'delete' && (!deletable.value || !dataLoss.value || !scope.value) || action === 'forget' && (!forget.value || entry.value?.deleteIntent)) return
  submitting.value = true
  const path = action === 'register' ? `${base}/register` : `${base}/managed/${selected.value}/${action === 'accept' ? 'verify' : action}`
  const body = action === 'register' ? { provider: props.provider, type: type.value, resourceId: candidate.value, jurisdiction: jurisdiction.value, confirmName: confirmation.value }
    : { revision: entry.value!.revision, confirmName: confirmation.value, fingerprint: action === 'delete' ? preview.value?.fingerprint : undefined, confirmDataLoss: action === 'delete' && dataLoss.value, confirmScope: action === 'delete' && scope.value, acceptPresent: action === 'accept' }
  try {
    const serialized = JSON.stringify({ path, body })
    if (!requestKey || serialized !== requestBody) { requestBody = serialized; requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('') }
    const result = await api<Task>(path, 'POST', body, requestKey, controller.signal)
    if (disposed) return
    requestBody = ''; requestKey = ''; taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state)
    emit('changed', result, action === 'preview' ? '正在扫描资源引用' : action === 'delete' ? '资源删除任务已创建' : action === 'forget' ? '正在解除本机记录' : '资源核验任务已创建')
    const observed = props.tasks.find(item => item.taskId === result.taskId)
    if (observed && !activeTaskStates.includes(observed.state)) await finish(observed)
    else if (!pending.value) await finish(result)
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { if (!disposed) submitting.value = false }
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
onMounted(load)
onUnmounted(() => { disposed = true; controller.abort(); candidateController?.abort(); requestBody = ''; emit('busy', false) })
</script>

<template>
  <Teleport to="body">
    <EditorDialog :title="contentOpen && entry ? `${entry.resource.type === 'd1' ? 'D1' : entry.resource.type === 'r2_bucket' ? 'R2' : 'KV'} 内容 · ${entry.resource.name}` : '云端资源管理'" :busy="busy" wide @close="emit('close')">
      <div v-if="contentOpen && entry" class="form-stack">
        <div class="row"><button type="button" class="quiet" :disabled="busy" @click="contentOpen = false"><ArrowLeft :size="17"/>返回资源管理</button></div>
        <ResourceD1Pane v-if="entry.resource.type === 'd1'" :key="entry.id" :account-id="accountId" :entry="entry" :tasks="tasks" :disabled="disabled" @busy="contentBusy = $event" @changed="(task,message) => emit('changed',task,message)" @reload="load"/>
        <ResourceR2Pane v-else-if="entry.resource.type === 'r2_bucket'" :key="entry.id" :account-id="accountId" :entry="entry" :tasks="tasks" :disabled="disabled" @busy="contentBusy = $event" @changed="(task,message) => emit('changed',task,message)" @reload="load"/>
        <ResourceKVPane v-else :key="entry.id" :account-id="accountId" :entry="entry" :tasks="tasks" :disabled="disabled" @busy="contentBusy = $event" @changed="(task,message) => emit('changed',task,message)" @reload="load"/>
      </div>
      <div v-else class="form-stack resource-manager">
        <div class="section-title"><div class="tunnel-modes" role="tablist" aria-label="资源管理视图"><button role="tab" type="button" :aria-selected="mode === 'list'" :class="{selected:mode === 'list'}" :disabled="busy" @click="mode = 'list'; confirmation = ''">资源记录</button><button role="tab" type="button" :aria-selected="mode === 'register'" :class="{selected:mode === 'register'}" :disabled="busy" @click="mode = 'register'; selected = ''; confirmation = ''">关联已有资源</button></div><div class="row"><button type="button" class="quiet" :disabled="busy || disabled" @click="creating = true"><Plus :size="17"/>新建资源</button><button type="button" class="icon-button quiet" title="刷新资源记录" aria-label="刷新资源记录" :disabled="busy" @click="load"><RefreshCw :size="18"/></button></div></div>
        <template v-if="mode === 'list'">
          <div class="table-scroll"><table class="resource-inventory-table"><thead><tr><th>资源</th><th>归属</th><th>操作</th></tr></thead><tbody><tr v-for="item in items" :key="item.id"><td><span>{{ item.resource.name }}</span><div class="meta">{{ item.resource.type === 'kv_namespace' ? 'KV' : item.resource.type === 'd1' ? 'D1' : 'R2' }}{{ item.resource.jurisdiction ? ` · ${item.resource.jurisdiction}` : '' }} · {{ item.provider }}</div></td><td>{{ item.ownership === 'created' ? '面板创建' : '已有引用' }}<div v-if="item.deleteIntent" class="meta">删除待核验</div></td><td><button type="button" class="icon-button quiet" :aria-label="`管理资源 ${item.resource.name}`" title="查看引用与管理" :disabled="busy" @click="selected = item.id"><Database :size="18"/></button></td></tr><tr v-if="!items.length"><td colspan="3" class="meta">{{ loading ? '正在读取资源记录' : '暂无本机资源记录' }}</td></tr></tbody></table></div>
          <div v-if="entry" class="form-stack">
            <div class="section-title"><h3 class="subsection-title">{{ entry.resource.name }}</h3><button type="button" class="quiet" :disabled="busy || disabled || !!entry.deleteIntent" @click="start('preview')"><Eye :size="17"/>预览引用与删除</button></div>
            <p class="meta mono">{{ entry.resource.id }}</p>
            <div v-if="entry.resource.type === 'kv_namespace'" class="row"><button type="button" class="quiet" :disabled="busy || disabled || !!entry.deleteIntent" @click="contentOpen = true"><List :size="17"/>浏览 KV 内容</button></div>
            <div v-if="entry.resource.type === 'd1'" class="row"><button type="button" class="quiet" :disabled="busy || !!entry.deleteIntent" @click="contentOpen = true"><List :size="17"/>浏览 D1 内容</button></div>
            <div v-if="entry.resource.type === 'r2_bucket'" class="row"><button type="button" class="quiet" :disabled="busy || !!entry.deleteIntent" @click="contentOpen = true"><List :size="17"/>浏览 R2 对象</button></div>
            <p v-if="entry.resource.createdAt" class="meta">云端创建时间 {{ new Date(entry.resource.createdAt).toLocaleString() }}</p>
            <template v-if="preview">
              <p class="meta">{{ preview.scanComplete ? 'Token 可见范围扫描完成' : '引用范围尚未完整核验' }} · {{ new Date(preview.checkedAt).toLocaleString() }}</p>
              <ul v-if="preview.blockers.length" class="notice"><li v-for="(blocker,index) in preview.blockers" :key="index">{{ blocker }}</li></ul>
              <div v-if="preview.references.length" class="table-scroll"><table><thead><tr><th>应用</th><th>环境或版本</th><th>绑定</th></tr></thead><tbody><tr v-for="(reference,index) in preview.references" :key="index"><td>{{ reference.provider }} · {{ reference.application }}</td><td>{{ reference.versionId || reference.environment }}</td><td>{{ reference.binding }}</td></tr></tbody></table></div>
              <p v-else class="meta">暂无已发现的引用</p>
            </template>
            <p v-if="entry.kvIntent" class="notice">KV 数据变更待核验，请打开 KV 内容处理。</p>
            <p v-if="entry.d1Intent" class="notice">D1 SQL 操作待核验，请打开 D1 内容处理。</p>
            <p v-if="entry.r2Intent" class="notice">R2 对象变更尚未完成，请打开 R2 内容处理。</p>
            <fieldset class="settings-fields form-stack" :disabled="busy || disabled || !!entry.kvIntent || !!entry.d1Intent || !!entry.r2Intent">
              <label>输入完整资源名称确认<input v-model="confirmation" autocomplete="off" spellcheck="false"/></label>
              <template v-if="entry.deleteIntent">
                <p class="notice">删除结果待核验，不会自动重试 DELETE。</p>
                <p v-if="outcome === 'present' || outcome === 'replaced'" class="meta">{{ outcome === 'present' ? '资源当前仍存在' : '同名或同 ID 资源身份已变化，不能按旧记录删除' }}</p>
                <div class="row"><button type="button" class="primary" :disabled="confirmation !== entry.resource.name" @click="start('verify')"><ShieldCheck :size="17"/>只读核验删除</button><button v-if="outcome === 'present' || outcome === 'replaced'" type="button" class="quiet" :disabled="confirmation !== entry.resource.name" @click="start('accept')"><Check :size="17"/>接受当前仍存在</button></div>
              </template>
              <template v-else>
                <label class="check-label"><input v-model="dataLoss" type="checkbox" :disabled="!deletable"/>确认永久删除此资源及其中数据；配置备份不包含资源内容</label>
                <label class="check-label"><input v-model="scope" type="checkbox" :disabled="!deletable"/>确认 Token 可访问本账号全部 Workers/Pages，且没有其他使用方或并行发布</label>
                <button type="button" class="quiet danger" :disabled="!deletable || !dataLoss || !scope || confirmation !== entry.resource.name" @click="start('delete')"><Trash2 :size="17"/>删除云端资源</button>
                <label class="check-label"><input v-model="forget" type="checkbox"/>只解除本机记录，保留云端资源及数据</label>
                <button type="button" class="quiet" :disabled="!forget || confirmation !== entry.resource.name" @click="start('forget')"><Unlink :size="17"/>解除本机记录</button>
              </template>
            </fieldset>
          </div>
        </template>
        <form v-else class="form-stack" @submit.prevent="start('register')"><fieldset class="settings-fields form-stack" :disabled="busy || disabled">
          <label>资源类型<select v-model="type" aria-label="资源类型"><option value="kv_namespace">KV</option><option value="d1">D1</option><option value="r2_bucket">R2</option></select></label>
          <label v-if="type === 'r2_bucket'">R2 管辖区域<select v-model="jurisdiction" aria-label="R2 管辖区域"><option value="">默认</option><option value="eu">欧盟 (eu)</option><option value="us">美国 (us)</option><option value="fedramp">FedRAMP</option><option value="fedramp-high">FedRAMP High</option></select></label>
          <label>选择已有资源<select v-model="candidate" aria-label="选择已有资源"><option value="">选择资源</option><option v-for="item in candidates" :key="item.id" :value="item.id">{{ item.name }} · {{ item.id }}</option></select></label>
          <button type="button" class="quiet" @click="loadCandidates"><RefreshCw :size="17"/>刷新可选资源</button>
          <label>输入完整资源名称确认<input v-model="confirmation" required autocomplete="off" spellcheck="false"/></label>
          <p class="meta">关联后保留已有引用归属，不授予删除权，不自动绑定或部署应用。</p>
          <button type="submit" class="primary" :disabled="!resource || confirmation !== resource.name"><Check :size="17"/>关联已有资源</button>
        </fieldset></form>
        <p v-if="pending || submitting" class="meta" role="status">{{ task?.phase === 'checking_resource_references' ? '正在扫描资源引用' : '资源任务处理中' }}</p>
      </div>
    </EditorDialog>
    <ResourceCreateDialog v-if="creating" :account-id="accountId" :provider="provider" :tasks="tasks" :disabled="disabled" @changed="(task,message) => emit('changed',task,message)" @close="creating = false; load()"/>
  </Teleport>
</template>

<style scoped>
.resource-manager p, .resource-manager h3, .resource-manager .section-title { margin: 0; }
.resource-inventory-table { table-layout: fixed; }
.resource-inventory-table th:nth-child(2) { width: 96px; }
.resource-inventory-table th:nth-child(3) { width: 64px; }
.resource-inventory-table td { overflow-wrap: anywhere; }
</style>
