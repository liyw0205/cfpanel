<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, RefreshCw, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { WorkerDeleteSnapshot } from '../appTypes'

const props = defineProps<{ accountId: string; workerName: string; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, message?: string]; busy: [value: boolean]; recordChanged: []; deleted: [] }>()
const snapshot = ref<WorkerDeleteSnapshot>(), confirmation = ref(''), taskId = ref('')
const submitting = ref(false), loading = ref(false), pending = ref(false), failed = ref(false)
const busy = computed(() => !!props.maintenance || submitting.value || loading.value || pending.value)
const unresolved = computed(() => snapshot.value?.record?.deleteIntent)
const preview = computed(() => snapshot.value?.preview)
const canDelete = computed(() => snapshot.value?.record?.status === 'ready' && !snapshot.value.record.domainIntent && !snapshot.value.record.accessIntent && !unresolved.value && !!preview.value && !preview.value.blockers.length && !snapshot.value?.cacheMiss && !snapshot.value?.stale && !failed.value)
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/workers/${encodeURIComponent(props.workerName)}/deletion`
const controller = new AbortController()
let disposed = false, handled = ''

async function load() {
  const result = await api<WorkerDeleteSnapshot>(base, 'GET', undefined, undefined, controller.signal)
  if (!disposed) snapshot.value = result
}
async function start(action: 'refresh' | 'delete' | 'acknowledge', automatic = false) {
  if (disposed || busy.value) return
  submitting.value = true
  let result: Task | undefined
  try {
    result = await api<Task>(`${base}/${action}`, 'POST', action === 'refresh' ? { automatic } : { confirmName: confirmation.value, revision: snapshot.value?.record?.revision, fingerprint: preview.value?.fingerprint })
    if (disposed) return
    taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state)
    emit('changed', result, automatic ? undefined : { refresh: '正在核对删除范围与远端状态', delete: '正在删除 Worker', acknowledge: '正在确认当前状态，不重复删除' }[action])
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { submitting.value = false }
  if (result && !pending.value) await finish(result)
}
async function finish(result: Task) {
  if (disposed || handled === result.taskId) return
  handled = result.taskId; pending.value = false; loading.value = true
  failed.value = result.state !== 'succeeded'
  try { await load(); emit('recordChanged') }
  catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { loading.value = false }
  if (result.state === 'succeeded') {
    confirmation.value = ''
    if (result.result?.deleted === true) emit('deleted')
  }
}
watch(busy, value => emit('busy', value), { immediate: true })
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
onMounted(async () => {
  loading.value = true
  try { await load() } catch (cause) { if (!disposed) reportError(cause) }
  finally { loading.value = false }
  if (disposed) return
  const active = props.tasks.find(item => item.taskId === unresolved.value?.taskId && activeTaskStates.includes(item.state))
  if (active) { taskId.value = active.taskId; pending.value = true }
  else await start('refresh', true)
})
onUnmounted(() => { disposed = true; controller.abort(); emit('busy', false) })
</script>

<template>
  <div class="form-stack">
    <div class="worker-detail-toolbar"><h3 class="subsection-title">远端删除</h3><button class="icon-button quiet" title="刷新删除预览与远端状态" aria-label="刷新删除预览与远端状态" :disabled="busy" @click="start('refresh')"><RefreshCw :size="18"/></button></div>
    <p v-if="busy" class="meta" role="status">正在核对 Worker</p>
    <p v-else-if="failed" class="meta">本次核对未完成，请重试刷新；详情见日志。</p>
    <p v-if="unresolved" class="notice" role="status">删除结果待核验。{{ snapshot?.outcome === 'replaced' ? '远端出现了不同身份的同名 Worker，不会继续删除。' : '刷新只查询状态，不会再次发送删除请求。' }}</p>
    <p v-else-if="snapshot?.record?.domainIntent || snapshot?.record?.accessIntent" class="notice">请先处理域名、路由或 workers.dev 的待核验操作。</p>
    <p v-else-if="snapshot && snapshot.record?.status !== 'ready' && snapshot.outcome !== 'absent'" class="meta">接管并完成部署核验后才能删除。</p>
    <p v-if="snapshot?.outcome === 'absent'" class="notice">远端完整列表中已没有此 Worker。</p>
    <template v-if="preview">
      <dl class="worker-detail-grid"><div><dt>Worker</dt><dd class="mono">{{ preview.name }}</dd></div><div><dt>身份</dt><dd class="mono">{{ preview.tag || '无法核对' }}</dd></div><div><dt>workers.dev</dt><dd v-if="preview.dev">{{ preview.dev.enabled ? preview.dev.hostname || '已启用' : '未启用' }} · 版本预览{{ preview.dev.previews_enabled ? '已启用' : '未启用' }}</dd><dd v-else>未能读取</dd></div><div><dt>最近核对</dt><dd>{{ snapshot?.checkedAt ? new Date(snapshot.checkedAt).toLocaleString() : '尚未核对' }}</dd></div></dl>
      <h3 v-if="preview.blockers.length" class="subsection-title">需先处理</h3>
      <ul v-if="preview.blockers.length" class="meta"><li v-for="blocker in preview.blockers" :key="blocker">{{ blocker }}</li></ul>
      <div v-if="preview.domains.length || preview.routes.length || preview.namespaces.length" class="table-scroll"><table class="worker-binding-table"><thead><tr><th>关联类型</th><th>名称</th></tr></thead><tbody><tr v-for="domain in preview.domains" :key="domain.id"><td>自定义域名</td><td class="mono">{{ domain.hostname }}</td></tr><tr v-for="route in preview.routes" :key="route.id"><td>路由</td><td class="mono">{{ route.pattern }}</td></tr><tr v-for="namespace in preview.namespaces" :key="namespace.id"><td>Durable Object</td><td class="mono">{{ namespace.name || namespace.class }}</td></tr></tbody></table></div>
      <h3 class="subsection-title">保留的数据资源</h3>
      <div v-if="preview.preserved.length" class="table-scroll"><table class="worker-binding-table"><thead><tr><th>绑定</th><th>类型</th><th>资源</th></tr></thead><tbody><tr v-for="resource in preview.preserved" :key="resource.name"><td class="mono">{{ resource.name }}</td><td>{{ resource.type }}</td><td class="mono">{{ resource.id }}{{ resource.jurisdiction ? ` · ${resource.jurisdiction}` : '' }}</td></tr></tbody></table></div>
      <p v-else class="meta">未发现 KV、D1、R2 绑定。</p>
      <form v-if="canDelete" class="worker-adopt-form" @submit.prevent="start('delete')">
        <p>删除远端代码、配置、版本和访问入口{{ preview.hasAssets ? '，以及此 Worker 的静态资源' : '' }}，操作不可撤销。KV/D1/R2 数据和其他 Worker 保留。本机配置备份不包含完整云端源码或 Secret 原值。</p>
        <label>输入完整名称确认删除<input v-model="confirmation" :disabled="busy" :placeholder="workerName" autocomplete="off" spellcheck="false"/></label>
        <button class="quiet danger" type="submit" :disabled="busy || confirmation !== workerName"><Trash2 :size="18"/>确认删除远端 Worker</button>
      </form>
      <form v-else-if="unresolved && !failed && !snapshot?.stale" class="worker-adopt-form" @submit.prevent="start('acknowledge')">
        <p>远端仍有此名称的 Worker。接受当前状态只解除本机删除核验锁，不修改云端；再次删除需重新预览并确认。</p>
        <label>输入完整名称确认接受<input v-model="confirmation" :disabled="busy" :placeholder="workerName" autocomplete="off" spellcheck="false"/></label>
        <button class="quiet" type="submit" :disabled="busy || confirmation !== workerName"><Check :size="18"/>接受当前状态，不重试删除</button>
      </form>
    </template>
  </div>
</template>

<style scoped>
.worker-binding-table th { white-space: nowrap; }
</style>
