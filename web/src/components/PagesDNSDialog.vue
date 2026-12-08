<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, ExternalLink, Plus, RefreshCw, Trash2, Unlock } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { pagesDNSRequest } from '../pagesDNS.mjs'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { PagesDNSPreview, PagesProject } from '../appTypes'
import EditorDialog from './EditorDialog.vue'

const props = defineProps<{ accountId: string; projectName: string; hostname: string; project: PagesProject; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ close: []; changed: [task?: Task, message?: string]; busy: [value: boolean] }>()
type Action = 'preview' | 'create' | 'delete' | 'verify' | 'dismiss'
const preview = ref<PagesDNSPreview>(), zoneId = ref(''), confirmation = ref(''), selectedId = ref(''), mode = ref<'' | 'create' | 'delete' | 'dismiss'>('')
const proxied = ref(true), submitting = ref(false), pending = ref(false), failed = ref(false), taskId = ref(''), reload = ref(false)
const busy = computed(() => !!props.maintenance || submitting.value || pending.value)
const fresh = computed(() => !failed.value && !reload.value && preview.value?.projectFingerprint === props.project.fingerprint && preview.value?.dns.zone?.id === zoneId.value)
const writeRequest = computed(() => fresh.value ? pagesDNSRequest(preview.value, mode.value, { confirmation: confirmation.value, recordId: mode.value === 'delete' ? selectedId.value : '', proxied: proxied.value }) : undefined)
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/pages/${encodeURIComponent(props.projectName)}/domains/dns`
const finished = new Set<string>()
let action: Action = 'preview', disposed = false

function open(kind: 'create' | 'delete' | 'dismiss', id = '') { mode.value = kind; selectedId.value = id; confirmation.value = '' }
async function start(kind: Action, intentId = '') {
  if (disposed || busy.value) return
  const body = kind === 'preview' ? { hostname: props.hostname, zoneId: zoneId.value }
    : kind === 'create' || kind === 'delete' ? writeRequest.value
      : { hostname: props.hostname, zoneId: zoneId.value, intentId: intentId || selectedId.value, confirmHostname: confirmation.value }
  if (!body) return
  submitting.value = true; action = kind; failed.value = false
  try {
    const result = await api<Task>(`${base}/${kind}`, 'POST', body)
    if (disposed) return
    taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state)
    emit('changed', result, { preview: '正在读取 Pages DNS 记录', create: '正在创建 Pages CNAME', delete: '正在删除所选 Pages CNAME', verify: '正在核验 DNS 写入', dismiss: '正在解除本地 DNS 核验锁' }[kind])
    if (!pending.value) finish(result)
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { submitting.value = false }
}
function finish(result: Task) {
  if (disposed || finished.has(result.taskId)) return
  finished.add(result.taskId)
  if (action === 'preview') {
    failed.value = result.state !== 'succeeded' || !result.result?.preview
    if (!failed.value) {
      preview.value = result.result?.preview as PagesDNSPreview
      zoneId.value = preview.value.dns.zone?.id || ''; confirmation.value = ''
    }
  } else {
    reload.value = true; mode.value = ''; confirmation.value = ''; selectedId.value = ''
  }
  pending.value = false
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) finish(result) })
watch(busy, value => {
  emit('busy', value)
  if (!value && reload.value && !disposed) { reload.value = false; void start('preview') }
}, { immediate: true })
onMounted(() => { if (busy.value) reload.value = true; else void start('preview') })
onUnmounted(() => { disposed = true; emit('busy', false) })
</script>

<template>
  <EditorDialog :title="`DNS：${hostname}`" :busy="busy" wide @close="emit('close')">
    <div class="form-stack pages-dns-pane">
      <div class="worker-detail-toolbar"><span class="meta">{{ projectName }}</span><button class="icon-button quiet" type="button" title="刷新 Pages DNS 预览" aria-label="刷新 Pages DNS 预览" :disabled="busy" @click="start('preview')"><RefreshCw :size="18"/></button></div>
      <p v-if="busy" class="meta" role="status">正在核对 DNS 记录</p>
      <p v-else-if="failed" class="meta">本次 DNS 核对未完成，可重新刷新；详情见日志。</p>
      <dl class="worker-detail-grid"><div><dt>记录名称</dt><dd class="mono">{{ hostname }}</dd></div><div><dt>CNAME 目标</dt><dd class="mono">{{ preview?.target || project.subdomain }}</dd></div></dl>
      <label v-if="preview?.dns.zones.length">Cloudflare 区域<select v-model="zoneId" aria-label="Cloudflare 区域" :disabled="busy" @change="mode = ''; confirmation = ''; start('preview')"><option v-for="zone in preview.dns.zones" :key="zone.id" :value="zone.id">{{ zone.name }}{{ zone.paused || zone.status !== 'active' ? '（未启用）' : '' }}</option></select></label>
      <p v-else-if="preview" class="notice">未找到可访问的 Cloudflare 区域。外部 DNS 需自行配置上述 CNAME，面板未修改记录。</p>
      <p v-if="preview?.dns.zone && (preview.dns.zone.paused || preview.dns.zone.status !== 'active')" class="notice">此区域未启用，DNS 写入不可用。</p>
      <template v-if="preview?.dns.zone">
        <div v-if="preview.dns.records.length" class="table-scroll"><table class="pages-dns-table"><thead><tr><th>类型</th><th>内容</th><th>代理</th><th>操作</th></tr></thead><tbody><tr v-for="record in preview.dns.records" :key="record.id"><td>{{ record.type }}</td><td class="mono">{{ record.content || '结构化记录' }}</td><td>{{ record.proxied ? '已开启' : '已关闭' }}</td><td><button v-if="preview.deletable.includes(record.id)" class="icon-button quiet danger" type="button" :title="`删除 CNAME ${record.id}`" :aria-label="`删除 CNAME ${record.id}`" :disabled="busy || !fresh" @click="open('delete', record.id)"><Trash2 :size="17"/></button><span v-else class="meta">保留</span></td></tr></tbody></table></div>
        <p v-else class="meta">此域名暂无 DNS 记录。</p>
        <p v-if="preview.dns.records.length && !preview.deletable.length && !preview.dns.pending.length" class="notice">已有同名记录，不能自动覆盖。</p>
        <button v-if="preview.createAllowed && mode !== 'create'" class="quiet" type="button" :disabled="busy || !fresh" @click="open('create')"><Plus :size="17"/>创建 CNAME</button>
        <div v-for="item in preview.dns.pending" :key="item.id" class="notice"><p>DNS {{ item.operation === 'create' ? '创建' : item.operation === 'delete' ? '删除' : '更新' }}结果待核验。</p><div class="row"><button class="quiet" type="button" :disabled="busy" @click="start('verify', item.id)"><Check :size="17"/>只读核验</button><button class="quiet" type="button" :disabled="busy" @click="open('dismiss', item.id)"><Unlock :size="17"/>解除核验锁</button></div></div>
        <form v-if="mode" class="form-stack worker-adopt-form" @submit.prevent="start(mode)">
          <h3 class="subsection-title">{{ mode === 'create' ? '创建 CNAME' : mode === 'delete' ? '删除所选 CNAME' : '接受当前 DNS 状态' }}</h3>
          <label v-if="mode === 'create'" class="check-label"><input v-model="proxied" type="checkbox" :disabled="busy"/>Cloudflare 代理</label>
          <p v-else class="meta">{{ mode === 'delete' ? '只删除所选记录，Pages 域名关联与部署保留；此域名的访问可能中断。' : '只解除本地核验锁，不重试写入、不删除 DNS，也不表示原操作成功。' }}</p>
          <label>输入完整域名确认<input v-model="confirmation" :disabled="busy" :placeholder="hostname" autocomplete="off" spellcheck="false"/></label>
          <div class="row"><button :class="mode === 'delete' ? 'danger' : 'primary'" :disabled="busy || (mode === 'dismiss' ? confirmation !== hostname : !writeRequest)"><Plus v-if="mode === 'create'" :size="17"/><Trash2 v-else-if="mode === 'delete'" :size="17"/><Unlock v-else :size="17"/>{{ mode === 'create' ? '确认创建 CNAME' : mode === 'delete' ? '确认删除 CNAME' : '确认解除核验锁' }}</button><button class="quiet" type="button" :disabled="busy" @click="mode = ''; confirmation = ''">取消</button></div>
        </form>
      </template>
      <a class="action-link" href="/dns" target="_blank" rel="noopener noreferrer"><ExternalLink :size="16"/>DNS 管理</a>
    </div>
  </EditorDialog>
</template>

<style scoped>
.pages-dns-table { min-width: 540px; table-layout: fixed; }
.pages-dns-table th:first-child { width: 72px; }
.pages-dns-table td:first-child { white-space: nowrap; }
.pages-dns-table th:nth-child(3) { width: 88px; }
.pages-dns-table th:last-child { width: 64px; }
.pages-dns-table td, .pages-dns-pane dd { overflow-wrap: anywhere; }
.pages-dns-pane > p, .pages-dns-pane .worker-detail-grid, .pages-dns-pane .subsection-title { margin: 0; }
</style>
