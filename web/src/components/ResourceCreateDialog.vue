<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, Plus, RefreshCw, ShieldCheck } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { ResourceCreateIntent, WorkerResource } from '../appTypes'
import EditorDialog from './EditorDialog.vue'

const props = defineProps<{ accountId: string; provider: 'workers' | 'pages'; tasks: Task[]; disabled?: boolean; type?: string; jurisdiction?: string }>()
const emit = defineEmits<{ close: []; changed: [task?: Task, message?: string]; busy: [value: boolean]; created: [resource: WorkerResource] }>()
const type = ref(props.type || 'kv_namespace'), jurisdiction = ref(props.jurisdiction || ''), name = ref(''), confirmation = ref('')
const mode = ref<'create' | 'resolve'>('create'), intents = ref<ResourceCreateIntent[]>([]), selected = ref('')
const candidates = ref<WorkerResource[]>([]), candidate = ref(''), abandon = ref(false), checked = ref(false)
const loading = ref(false), submitting = ref(false), pending = ref(false), taskId = ref(''), handled = new Set<string>()
const busy = computed(() => loading.value || submitting.value || pending.value)
const intent = computed(() => intents.value.find(item => item.taskId === selected.value))
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/resources`
const controller = new AbortController()
let disposed = false, requestKey = '', requestBody = ''
watch(busy, value => emit('busy', value), { immediate: true })
watch(type, () => { jurisdiction.value = ''; confirmation.value = '' })
watch(selected, () => { confirmation.value = ''; candidates.value = []; candidate.value = ''; abandon.value = false; checked.value = false })

async function loadIntents() {
  loading.value = true
  try {
    const result = await api<{items: ResourceCreateIntent[]}>(`${base}/intents`, 'GET', undefined, undefined, controller.signal)
    if (!disposed) {
      intents.value = result.items.filter(item => item.provider === props.provider)
      if (!intents.value.some(item => item.taskId === selected.value)) selected.value = intents.value[0]?.taskId || ''
    }
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { loading.value = false }
}
async function finish(result: Task) {
  if (disposed || handled.has(result.taskId)) return
  handled.add(result.taskId); pending.value = false
  const resource = result.result?.resource as WorkerResource | undefined
  if (result.result?.resourceVerified && resource) emit('created', resource)
  await loadIntents()
  if (result.result?.verifyRequired) {
    mode.value = 'resolve'
    selected.value = String(result.result.intentId || '')
    await nextTick()
    if (result.kind === 'apps.resources.resolve' && Array.isArray(result.result.candidates)) {
      candidates.value = result.result.candidates as WorkerResource[]
      checked.value = true
    }
  }
  if (result.result?.resourceVerified && resource) emit('close')
}
async function start(action: 'create' | 'verify' | 'accept' | 'abandon') {
  if (busy.value || props.disabled || action === 'create' && (!name.value.trim() || confirmation.value !== name.value.trim()) || action !== 'create' && (!intent.value || confirmation.value !== intent.value.name) || action === 'accept' && !candidate.value || action === 'abandon' && !abandon.value) return
  submitting.value = true
  const body = action === 'create' ? { provider: props.provider, type: type.value, name: name.value.trim(), jurisdiction: jurisdiction.value, confirmName: confirmation.value }
    : { intentId: selected.value, confirmName: confirmation.value, resourceId: action === 'accept' ? candidate.value : '', abandon: action === 'abandon' }
  try {
    const serialized = JSON.stringify(body)
    if (!requestKey || requestBody !== serialized) {
      requestBody = serialized
      requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('')
    }
    const result = await api<Task>(action === 'create' ? base : `${base}/resolve`, 'POST', body, requestKey, controller.signal)
    if (disposed) return
    taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state)
    requestKey = ''; requestBody = ''
    emit('changed', result, action === 'create' ? '资源新建任务已创建' : action === 'abandon' ? '正在放弃本地核验' : '正在只读核验资源')
    const observed = props.tasks.find(item => item.taskId === result.taskId)
    if (observed && !activeTaskStates.includes(observed.state)) await finish(observed)
    else if (!pending.value) await finish(result)
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { submitting.value = false }
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
onMounted(async () => { await loadIntents(); if (!disposed && intents.value.length) mode.value = 'resolve' })
onUnmounted(() => { disposed = true; controller.abort(); requestBody = ''; emit('busy', false) })
</script>

<template>
  <Teleport to="body">
    <EditorDialog title="新建云端资源" :busy="busy" @close="emit('close')">
      <div class="form-stack">
        <div class="tunnel-modes" role="tablist" aria-label="资源操作">
          <button type="button" role="tab" :aria-selected="mode === 'create'" :class="{selected: mode === 'create'}" :disabled="busy" @click="mode = 'create'; confirmation = ''">新建资源</button>
          <button type="button" role="tab" :aria-selected="mode === 'resolve'" :class="{selected: mode === 'resolve'}" :disabled="busy" @click="mode = 'resolve'; confirmation = ''">待核验 {{ intents.length }}</button>
        </div>
        <form v-if="mode === 'create'" class="form-stack" @submit.prevent="start('create')">
          <fieldset class="settings-fields form-stack" :disabled="busy || disabled">
            <label>资源类型<select v-model="type" aria-label="资源类型"><option value="kv_namespace">KV</option><option value="d1">D1</option><option value="r2_bucket">R2</option></select></label>
            <label v-if="type === 'r2_bucket'">R2 管辖区域<select v-model="jurisdiction" aria-label="R2 管辖区域"><option value="">默认</option><option value="eu">欧盟 (eu)</option><option value="us">美国 (us)</option><option value="fedramp">FedRAMP</option><option value="fedramp-high">FedRAMP High</option></select></label>
            <label>资源名称<input v-model="name" required :maxlength="type === 'kv_namespace' ? 256 : type === 'd1' ? 64 : 63" :pattern="type === 'd1' ? '[A-Za-z0-9][A-Za-z0-9_\-]{0,63}' : type === 'r2_bucket' ? '[a-z0-9][a-z0-9\-]{1,61}[a-z0-9]' : undefined" autocomplete="off" spellcheck="false"/></label>
            <label>再次输入完整名称<input v-model="confirmation" required autocomplete="off" spellcheck="false"/></label>
            <div class="form-actions"><button type="submit" class="primary" :disabled="!name.trim() || confirmation !== name.trim()"><Plus :size="18"/>新建资源</button></div>
          </fieldset>
        </form>
        <div v-else class="form-stack">
          <div class="section-title"><h3 class="subsection-title">待核验的新建操作</h3><button class="icon-button quiet" type="button" title="刷新待核验操作" aria-label="刷新待核验操作" :disabled="busy" @click="loadIntents"><RefreshCw :size="18"/></button></div>
          <p v-if="!intents.length" class="meta">{{ loading ? '正在读取' : '没有待核验操作' }}</p>
          <form v-else class="form-stack" @submit.prevent="start('verify')">
            <fieldset class="settings-fields form-stack" :disabled="busy || disabled">
              <label>新建操作<select v-model="selected" aria-label="新建操作"><option v-for="item in intents" :key="item.taskId" :value="item.taskId">{{ item.type === 'kv_namespace' ? 'KV' : item.type === 'd1' ? 'D1' : 'R2' }} · {{ item.name }}{{ item.jurisdiction ? ` · ${item.jurisdiction}` : '' }}</option></select></label>
              <p v-if="intent?.resourceId" class="meta mono">{{ intent.resourceId }}</p>
              <label>输入完整资源名称确认<input v-model="confirmation" required autocomplete="off" spellcheck="false"/></label>
              <p v-if="checked && !candidates.length" class="notice">暂未找到同名资源，操作仍待核验，未重复创建。</p>
              <template v-if="candidates.length">
                <p class="notice">同名资源不能证明由本次操作创建。请核对后明确接受，云端资源和数据不会被修改。</p>
                <label>选择接受的资源<select v-model="candidate" aria-label="选择接受的资源"><option value="">选择资源</option><option v-for="item in candidates" :key="item.id" :value="item.id">{{ item.name }} · {{ item.id }}</option></select></label>
                <button type="button" class="quiet" :disabled="!candidate || confirmation !== intent?.name" @click="start('accept')"><Check :size="18"/>接受所选资源</button>
              </template>
              <div class="form-actions"><button type="submit" class="primary" :disabled="confirmation !== intent?.name"><ShieldCheck :size="18"/>只读核验</button></div>
              <label class="check-label"><input v-model="abandon" type="checkbox"/>放弃本地核验，不删除云端资源</label>
              <button type="button" class="quiet danger" :disabled="!abandon || confirmation !== intent?.name" @click="start('abandon')"><Check :size="18"/>确认放弃</button>
            </fieldset>
          </form>
        </div>
      </div>
    </EditorDialog>
  </Teleport>
</template>
