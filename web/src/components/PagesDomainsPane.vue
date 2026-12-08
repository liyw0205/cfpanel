<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, ExternalLink, Globe, Plus, RefreshCw, RotateCw, Unlink, X } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import type { PagesDomain, PagesDomainsSnapshot, PagesProject } from '../appTypes'
import PagesDNSDialog from './PagesDNSDialog.vue'

const props = defineProps<{ accountId: string; projectName: string; project: PagesProject; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, message?: string]; busy: [value: boolean]; recordChanged: [] }>()
type Action = 'refresh' | 'attach' | 'detach' | 'retry' | 'acknowledge'
const snapshot = ref<PagesDomainsSnapshot>(), reading = ref(false), submitting = ref(false), pending = ref(false), failed = ref(false)
const dnsHostname = ref(''), dnsBusy = ref(false)
const form = ref<'' | Exclude<Action, 'refresh'>>(''), hostname = ref(''), confirmation = ref(''), selected = ref<PagesDomain>(), taskId = ref('')
const busy = computed(() => !!props.maintenance || reading.value || submitting.value || pending.value || dnsBusy.value)
const editable = computed(() => snapshot.value?.record && ['ready', 'failed'].includes(snapshot.value.record.status || '') && !snapshot.value.record.pagesDomainIntent && !snapshot.value.record.pagesConfigIntent && !snapshot.value.record.pagesDeleteIntent)
const unresolved = computed(() => snapshot.value?.record?.pagesDomainIntent)
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/pages/${encodeURIComponent(props.projectName)}/domains`
const labels: Record<string, string> = { initializing: '初始化中', pending: '待验证', active: '已生效', deactivated: '已停用', blocked: '受阻', error: '验证异常' }
let disposed = false, action: Action = 'refresh', automaticAt = 0, timer: ReturnType<typeof setInterval> | undefined
const finished = new Set<string>(), controller = new AbortController()

async function load() {
  reading.value = true
  try {
    const result = await api<PagesDomainsSnapshot>(base, 'GET', undefined, undefined, controller.signal)
    if (!disposed) snapshot.value = { ...result, items: result.cacheMiss && snapshot.value ? snapshot.value.items : result.items }
  } finally { reading.value = false }
}
function open(kind: Exclude<Action, 'refresh'>, domain?: PagesDomain) {
  form.value = kind; selected.value = domain; confirmation.value = ''
}
async function start(kind: Action, automatic = false) {
  if (disposed || busy.value) return
  submitting.value = true; action = kind; failed.value = false
  try {
    const body = kind === 'refresh' ? { automatic } : kind === 'acknowledge' ? { confirmName: confirmation.value, revision: snapshot.value?.record?.revision }
      : { confirmName: props.projectName, confirmHostname: confirmation.value, revision: snapshot.value?.record?.revision, projectFingerprint: props.project.fingerprint,
        hostname: kind === 'attach' ? hostname.value.trim() : selected.value?.name, fingerprint: kind === 'attach' ? '' : selected.value?.fingerprint }
    const result = await api<Task>(`${base}/${kind}`, 'POST', body)
    taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state); automaticAt = Date.now() + 60000
    emit('changed', result, automatic ? undefined : { refresh: '正在刷新 Pages 域名', attach: '正在添加 Pages 域名', detach: '正在解除 Pages 域名', retry: '正在重新验证 Pages 域名', acknowledge: '正在核对 Pages 域名状态' }[kind])
    if (!pending.value) await finish(result)
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { submitting.value = false }
}
async function finish(result: Task) {
  if (disposed || finished.has(result.taskId)) return
  finished.add(result.taskId); pending.value = false; failed.value = result.state !== 'succeeded'
  try { await load(); emit('recordChanged') }
  catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  if (result.state === 'succeeded' && action !== 'refresh') { form.value = ''; hostname.value = ''; confirmation.value = '' }
  else if (result.result?.verifyRequired) form.value = ''
}
function automatic() {
  if (document.visibilityState !== 'visible' || disposed || busy.value || dnsHostname.value || failed.value || Date.now() < automaticAt) return
  if (snapshot.value?.cacheMiss || snapshot.value?.stale || unresolved.value || snapshot.value?.items.some(item => ['initializing', 'pending'].includes(item.status))) void start('refresh', true)
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
watch(busy, value => emit('busy', value), { immediate: true })
onMounted(async () => { timer = setInterval(automatic, 15000); try { await load(); automatic() } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } } })
onUnmounted(() => { disposed = true; controller.abort(); clearInterval(timer); emit('busy', false) })
</script>

<template>
  <div class="worker-domain-pane pages-domain-pane">
    <div class="section-title"><h3 class="subsection-title">自定义域名</h3><div class="row"><button class="quiet" type="button" :disabled="busy || !editable" @click="open('attach')"><Plus :size="17"/>添加域名</button><button class="icon-button quiet" type="button" title="刷新 Pages 域名" aria-label="刷新 Pages 域名" :disabled="busy" @click="start('refresh')"><RefreshCw :size="18"/></button></div></div>
    <p v-if="failed" class="meta">域名状态暂未更新，可重新刷新；详情见日志。</p>
    <p v-if="snapshot && !snapshot.record" class="meta">尚未接管此项目</p>
    <p v-if="snapshot?.record?.pagesConfigIntent" class="notice">环境配置仍待核验，请在配置页核对当前状态。</p>
    <div v-if="unresolved" class="notice"><p>{{ unresolved.hostname }} 的{{ unresolved.action === 'attach' ? '添加' : unresolved.action === 'detach' ? '解绑' : '重新验证' }}结果待核验。</p><button class="quiet" type="button" :disabled="busy" @click="open('acknowledge')"><Check :size="17"/>核对并接受当前状态</button></div>
    <p v-if="!snapshot || snapshot.cacheMiss && !snapshot.items.length" class="meta" role="status">{{ busy ? '正在读取域名' : '域名尚未同步' }}</p>
    <ul v-else-if="snapshot.items.length" class="worker-domain-list">
      <li v-for="domain in snapshot.items" :key="domain.id"><div><a class="action-link" :href="`https://${domain.name}`" target="_blank" rel="noopener noreferrer">{{ domain.name }}<ExternalLink :size="15"/></a><div class="meta">{{ labels[domain.status] || domain.status }}<span v-if="domain.verificationStatus"> · DNS：{{ labels[domain.verificationStatus] || domain.verificationStatus }}</span><span v-if="domain.validationStatus"> · 证书：{{ labels[domain.validationStatus] || domain.validationStatus }}</span></div><div v-if="domain.txtName && domain.txtValue" class="meta mono">TXT {{ domain.txtName }} = {{ domain.txtValue }}</div></div>
        <div class="row"><button class="icon-button quiet" type="button" :title="`管理 ${domain.name} DNS`" :aria-label="`管理 ${domain.name} DNS`" :disabled="busy || !editable" @click="dnsHostname = domain.name"><Globe :size="18"/></button><button class="icon-button quiet" type="button" :title="`重新验证 ${domain.name}`" :aria-label="`重新验证 ${domain.name}`" :disabled="busy || !editable" @click="open('retry', domain)"><RotateCw :size="18"/></button><button class="icon-button quiet danger" type="button" :title="`解除 ${domain.name} 绑定`" :aria-label="`解除 ${domain.name} 绑定`" :disabled="busy || !editable" @click="open('detach', domain)"><Unlink :size="18"/></button></div>
      </li>
    </ul>
    <p v-else class="meta">暂无自定义域名</p>
    <dl v-if="project.subdomain" class="worker-detail-grid"><div><dt>CNAME 目标</dt><dd class="mono">{{ project.subdomain }}</dd></div><div><dt>DNS 配置</dt><dd><a class="action-link" href="/dns"><ExternalLink :size="16"/>DNS 管理</a></dd></div></dl>
    <form v-if="form" class="form-stack worker-adopt-form" @submit.prevent="start(form as Exclude<Action, 'refresh'>)">
      <div class="section-title"><h3 class="subsection-title">{{ form === 'attach' ? '添加域名' : form === 'detach' ? '解除域名绑定' : form === 'retry' ? '重新验证域名' : '接受当前状态' }}</h3><button class="icon-button quiet" type="button" title="取消域名操作" aria-label="取消域名操作" :disabled="busy" @click="form = ''"><X :size="18"/></button></div>
      <template v-if="form === 'attach'"><label>完整域名<input v-model="hostname" required maxlength="253" :disabled="busy" placeholder="site.example.com" autocomplete="off" spellcheck="false"/></label><p class="meta">只添加 Pages 关联，不改写已有 DNS。外部 DNS 的子域名需配置 CNAME；根域名需位于此 Cloudflare 账号。</p><button class="primary" :disabled="busy || !editable || !hostname.trim()"><Plus :size="17"/>确认添加</button></template>
      <template v-else-if="form === 'acknowledge'"><p class="meta">只读取并接受当前远端状态，不重试原操作，也不表示原操作成功。</p><label>输入 Pages 名称确认<input v-model="confirmation" :disabled="busy" :placeholder="projectName" autocomplete="off" spellcheck="false"/></label><button class="primary" :disabled="busy || confirmation !== projectName"><Check :size="17"/>确认当前状态</button></template>
      <template v-else><p class="meta">{{ form === 'detach' ? '解除 Pages 域名关联，保留项目、部署及 DNS 记录。' : '向 Cloudflare 重新发起 DNS 和证书验证，不改写 DNS。' }}</p><label>输入域名确认<input v-model="confirmation" :disabled="busy" :placeholder="selected?.name" autocomplete="off" spellcheck="false"/></label><button :class="form === 'detach' ? 'danger' : 'primary'" :disabled="busy || !editable || confirmation !== selected?.name"><Unlink v-if="form === 'detach'" :size="17"/><RotateCw v-else :size="17"/>{{ form === 'detach' ? '确认解除绑定' : '确认重新验证' }}</button></template>
    </form>
    <PagesDNSDialog v-if="dnsHostname" :account-id="accountId" :project-name="projectName" :hostname="dnsHostname" :project="project" :tasks="tasks" :maintenance="maintenance || reading || submitting || pending" @close="dnsHostname = ''" @busy="dnsBusy = $event" @changed="(task, message) => emit('changed', task, message)"/>
  </div>
</template>
