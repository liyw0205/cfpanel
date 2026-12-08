<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, RefreshCw, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { PagesDeleteSnapshot } from '../appTypes'

const props = defineProps<{ accountId: string; projectName: string; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, message?: string]; busy: [value: boolean]; recordChanged: []; deleted: [] }>()
const snapshot = ref<PagesDeleteSnapshot>(), confirmation = ref(''), taskId = ref('')
const submitting = ref(false), reading = ref(false), pending = ref(false), failed = ref(false)
const busy = computed(() => !!props.maintenance || submitting.value || reading.value || pending.value)
const record = computed(() => snapshot.value?.record), preview = computed(() => snapshot.value?.preview)
const unresolved = computed(() => record.value?.pagesDeleteIntent)
const canDelete = computed(() => !!record.value && ['ready', 'failed'].includes(record.value.status || '') && !record.value.pagesDomainIntent && !record.value.pagesConfigIntent && !unresolved.value && preview.value?.project.id === record.value.pages?.projectId && snapshot.value?.outcome === 'present' && !snapshot.value.cacheMiss && !snapshot.value.stale && !failed.value)
const resources = computed(() => ['production', 'preview'].flatMap(environment => (preview.value?.project.environments[environment]?.resources || []).map(item => ({ ...item, environment }))))
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/pages/${encodeURIComponent(props.projectName)}/deletion`
const controller = new AbortController(), finished = new Set<string>()
let disposed = false, automaticAt = 0, timer: ReturnType<typeof setInterval> | undefined

async function load() {
  const result = await api<PagesDeleteSnapshot>(base, 'GET', undefined, undefined, controller.signal)
  if (!disposed) snapshot.value = { ...result, preview: result.preview || (result.cacheMiss ? snapshot.value?.preview : undefined) }
}
async function start(action: 'refresh' | 'delete' | 'acknowledge', automatic = false) {
  if (disposed || busy.value) return
  submitting.value = true; failed.value = false
  try {
    const result = await api<Task>(`${base}/${action}`, 'POST', action === 'refresh' ? { automatic } : { confirmName: confirmation.value, revision: record.value?.revision, fingerprint: preview.value?.fingerprint })
    if (disposed) return
    taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state); automaticAt = Date.now() + 60000
    emit('changed', result, automatic ? undefined : { refresh: '正在核对 Pages 删除范围', delete: '正在删除 Pages 项目', acknowledge: '正在接受当前状态，不重复删除' }[action])
    if (!pending.value) await finish(result)
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { submitting.value = false }
}
async function finish(result: Task) {
  if (disposed || finished.has(result.taskId)) return
  finished.add(result.taskId); pending.value = false; failed.value = result.state !== 'succeeded'
  reading.value = true
  try { await load(); emit('recordChanged') }
  catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { reading.value = false }
  if (result.state === 'succeeded') {
    confirmation.value = ''
    if (result.result?.deleted === true) emit('deleted')
  }
}
function automatic() {
  if (document.visibilityState !== 'visible' || disposed || busy.value || failed.value || Date.now() < automaticAt) return
  if (snapshot.value?.cacheMiss || snapshot.value?.stale || unresolved.value) void start('refresh', true)
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
watch(busy, value => emit('busy', value), { immediate: true })
onMounted(async () => {
  timer = setInterval(automatic, 15000); reading.value = true
  try { await load() } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { reading.value = false }
  if (disposed) return
  const active = props.tasks.find(item => item.taskId === unresolved.value?.taskId && activeTaskStates.includes(item.state))
  if (active) { taskId.value = active.taskId; pending.value = true }
  else automatic()
})
onUnmounted(() => { disposed = true; controller.abort(); clearInterval(timer); emit('busy', false) })
</script>

<template>
  <div class="form-stack pages-delete-pane">
    <div class="worker-detail-toolbar"><h3 class="subsection-title">远端删除</h3><button class="icon-button quiet" title="刷新 Pages 删除预览与远端状态" aria-label="刷新 Pages 删除预览与远端状态" :disabled="busy" @click="start('refresh')"><RefreshCw :size="18"/></button></div>
    <p v-if="busy" class="meta" role="status">正在核对 Pages 项目</p>
    <p v-else-if="failed" class="meta">本次核对未完成，可重新刷新；详情见日志。</p>
    <p v-if="unresolved" class="notice" role="status">删除结果待核验。{{ snapshot?.outcome === 'replaced' ? '远端出现了不同 ID 的同名项目，不会继续删除。' : '刷新只查询状态，不会再次发送删除请求。' }}</p>
    <p v-else-if="record?.pagesDomainIntent || record?.pagesConfigIntent" class="notice">请先完成域名或环境配置的待核验操作。</p>
    <p v-else-if="snapshot?.outcome === 'replaced'" class="notice">远端项目身份已变化，需在项目页明确接管当前项目。</p>
    <p v-if="snapshot?.outcome === 'absent'" class="notice">远端完整列表中已没有此 Pages 项目。</p>
    <template v-if="preview">
      <dl class="worker-detail-grid"><div><dt>项目</dt><dd class="mono">{{ preview.project.name }}</dd></div><div><dt>项目 ID</dt><dd class="mono">{{ preview.project.id }}</dd></div><div><dt>来源</dt><dd>{{ preview.project.source === 'direct_upload' ? 'Direct Upload' : preview.project.source }}</dd></div><div><dt>最近核对</dt><dd>{{ snapshot?.checkedAt ? new Date(snapshot.checkedAt).toLocaleString() : '尚未核对' }}</dd></div></dl>
      <h3 class="subsection-title">随项目删除的访问入口</h3>
      <p v-if="preview.project.subdomain" class="meta mono">{{ preview.project.subdomain }}</p>
      <ul v-if="preview.domains.length" class="meta pages-delete-domains"><li v-for="domain in preview.domains" :key="domain.id" class="mono">{{ domain.name }}</li></ul>
      <p v-else class="meta">无自定义域名关联。</p>
      <h3 class="subsection-title">保留的外部资源</h3>
      <div v-if="resources.length" class="table-scroll"><table class="pages-delete-table"><thead><tr><th>环境</th><th>绑定</th><th>类型</th><th>资源</th></tr></thead><tbody><tr v-for="resource in resources" :key="`${resource.environment}:${resource.type}:${resource.name}`"><td>{{ resource.environment === 'production' ? '生产' : '预览' }}</td><td class="mono">{{ resource.name }}</td><td>{{ resource.type }}</td><td class="mono">{{ resource.resource || '外部引用' }}{{ resource.jurisdiction ? ` · ${resource.jurisdiction}` : '' }}</td></tr></tbody></table></div>
      <p v-else class="meta">未发现 KV、D1、R2 等外部资源绑定。</p>
      <form v-if="canDelete" class="worker-adopt-form form-stack" @submit.prevent="start('delete')">
        <p>删除远端项目、生产与预览部署、Functions、环境配置及域名关联，操作不可撤销。保留 KV/D1/R2、其他外部资源、Git 仓库和 DNS 记录；配置备份不包含完整云端产物或 Secret 原值。</p>
        <label>输入完整名称确认删除<input v-model="confirmation" :disabled="busy" :placeholder="projectName" autocomplete="off" spellcheck="false"/></label>
        <button class="quiet danger" :disabled="busy || confirmation !== projectName"><Trash2 :size="18"/>确认删除远端 Pages</button>
      </form>
      <form v-else-if="unresolved && !failed && !snapshot?.cacheMiss && !snapshot?.stale" class="worker-adopt-form form-stack" @submit.prevent="start('acknowledge')">
        <p>远端仍有此名称的项目。接受当前状态只解除本机删除核验锁，不修改云端，也不自动接管同名新项目。</p>
        <label>输入完整名称确认接受<input v-model="confirmation" :disabled="busy" :placeholder="projectName" autocomplete="off" spellcheck="false"/></label>
        <button class="quiet" :disabled="busy || confirmation !== projectName"><Check :size="18"/>接受当前状态，不重试删除</button>
      </form>
    </template>
  </div>
</template>

<style scoped>
.pages-delete-table { min-width: 640px; table-layout: fixed; }
.pages-delete-table th:nth-child(1) { width: 64px; }
.pages-delete-table th:nth-child(2) { width: 144px; }
.pages-delete-table th:nth-child(3) { width: 144px; }
.pages-delete-table td, .pages-delete-domains { overflow-wrap: anywhere; }
.pages-delete-pane .subsection-title, .pages-delete-pane .worker-detail-grid, .pages-delete-domains { margin: 0; }
.pages-delete-pane > p { margin: 0; }
</style>
