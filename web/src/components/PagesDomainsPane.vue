<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, ExternalLink, Globe, Plus, RefreshCw, RotateCw, Unlink, X } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import { pagesDomainDNSRequest } from '../pagesDomainDNS.mjs'
import type { Task } from '../types'
import type { PagesDomain, PagesDomainsSnapshot, PagesProject, PagesDomainDNSPreview } from '../appTypes'
import PagesDNSDialog from './PagesDNSDialog.vue'

const props = defineProps<{ accountId: string; projectName: string; project: PagesProject; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, message?: string]; busy: [value: boolean]; recordChanged: [] }>()
type Action = 'refresh' | 'attach' | 'detach' | 'retry' | 'acknowledge' | 'preview' | 'continue' | 'verify'
const snapshot = ref<PagesDomainsSnapshot>(), reading = ref(false), submitting = ref(false), pending = ref(false), failed = ref(false)
const dnsHostname = ref(''), dnsBusy = ref(false)
const form = ref<'' | Exclude<Action, 'refresh' | 'preview' | 'verify'>>(''), hostname = ref(''), confirmation = ref(''), selected = ref<PagesDomain>(), taskId = ref('')
const linkedDNS = ref(false), dnsPreview = ref<PagesDomainDNSPreview>(), zoneId = ref(''), recordId = ref(''), proxied = ref(true)
const busy = computed(() => !!props.maintenance || reading.value || submitting.value || pending.value || dnsBusy.value)
const editable = computed(() => snapshot.value?.record && ['ready', 'failed'].includes(snapshot.value.record.status || '') && !snapshot.value.record.pagesDomainIntent && !snapshot.value.record.pagesConfigIntent && !snapshot.value.record.pagesDeleteIntent)
const unresolved = computed(() => snapshot.value?.record?.pagesDomainIntent)
const lifecycleHostname = computed(() => form.value === 'attach' ? hostname.value.trim().toLowerCase() : form.value === 'continue' ? unresolved.value?.hostname || '' : selected.value?.name || '')
const dnsRequest = computed(() => !failed.value ? pagesDomainDNSRequest(dnsPreview.value, form.value, { hostname: lifecycleHostname.value, confirmation: confirmation.value, revision: snapshot.value?.record?.revision, projectFingerprint: props.project.fingerprint, recordId: form.value === 'continue' ? unresolved.value?.dns?.recordId : recordId.value, operation: unresolved.value?.dns?.operation, proxied: proxied.value }) : undefined)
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
function open(kind: Exclude<Action, 'refresh' | 'preview' | 'verify'>, domain?: PagesDomain) {
  form.value = kind; selected.value = domain; confirmation.value = ''; linkedDNS.value = kind === 'continue'; dnsPreview.value = undefined; zoneId.value = ''; recordId.value = ''
  if (kind === 'continue') void start('preview')
}
async function start(kind: Action, automatic = false) {
  if (disposed || busy.value) return
  if ((kind === 'attach' || kind === 'detach') && linkedDNS.value && !dnsRequest.value || kind === 'continue' && !dnsRequest.value) return
  submitting.value = true; action = kind; failed.value = false
  try {
    const body = kind === 'preview' ? { action: form.value, hostname: lifecycleHostname.value, zoneId: zoneId.value }
      : kind === 'continue' || kind === 'verify' ? { hostname: unresolved.value?.hostname, confirmHostname: confirmation.value || unresolved.value?.hostname, revision: snapshot.value?.record?.revision, fingerprint: dnsPreview.value?.fingerprint }
      : kind === 'refresh' ? { automatic } : kind === 'acknowledge' ? { confirmName: confirmation.value, revision: snapshot.value?.record?.revision }
      : { confirmName: props.projectName, confirmHostname: confirmation.value, revision: snapshot.value?.record?.revision, projectFingerprint: props.project.fingerprint,
        hostname: kind === 'attach' ? lifecycleHostname.value : selected.value?.name, fingerprint: kind === 'attach' ? '' : selected.value?.fingerprint, dns: linkedDNS.value ? dnsRequest.value : undefined }
    const result = await api<Task>(`${base}/${['preview', 'continue', 'verify'].includes(kind) ? 'lifecycle/' : ''}${kind}`, 'POST', body)
    taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state); automaticAt = Date.now() + 60000
    emit('changed', result, automatic ? undefined : { refresh: '正在刷新 Pages 域名', attach: '正在添加 Pages 域名', detach: '正在解除 Pages 域名', retry: '正在重新验证 Pages 域名', acknowledge: '正在核对 Pages 域名状态', preview: '正在核对域名联动 DNS', continue: '正在继续 DNS 联动', verify: '正在只读核验 DNS 联动' }[kind])
    if (!pending.value) await finish(result)
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { submitting.value = false }
}
async function finish(result: Task) {
  if (disposed || finished.has(result.taskId)) return
  finished.add(result.taskId); pending.value = false; failed.value = result.state !== 'succeeded'
  if (action === 'preview' && result.state === 'succeeded' && result.result?.preview) {
    dnsPreview.value = result.result.preview as PagesDomainDNSPreview; zoneId.value = dnsPreview.value.dns.zone?.id || ''; confirmation.value = ''
  }
  try { await load(); emit('recordChanged') }
  catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  if (result.state === 'succeeded' && action !== 'refresh' && action !== 'preview') { form.value = ''; hostname.value = ''; confirmation.value = '' }
  else if (result.result?.verifyRequired) form.value = ''
}
function automatic() {
  if (document.visibilityState !== 'visible' || disposed || busy.value || dnsHostname.value || failed.value || Date.now() < automaticAt) return
  if (snapshot.value?.cacheMiss || snapshot.value?.stale || unresolved.value || snapshot.value?.items.some(item => ['initializing', 'pending'].includes(item.status))) void start('refresh', true)
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
watch(hostname, () => { dnsPreview.value = undefined; zoneId.value = ''; confirmation.value = '' })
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
    <div v-if="unresolved" class="notice"><p>{{ unresolved.hostname }} 的{{ unresolved.action === 'attach' ? '添加' : unresolved.action === 'detach' ? '解绑' : '重新验证' }}结果待核验。</p><p v-if="unresolved.dns">{{ unresolved.dns.stage === 'domain' ? 'Pages 结果尚未核验，DNS 尚未执行。' : unresolved.dns.stage === 'dns_ready' ? 'Pages 已完成，DNS 尚未完成。' : 'DNS 已进入提交阶段，只能只读核验或接受当前状态。' }}</p><div class="row"><button v-if="unresolved.dns?.stage === 'dns_ready'" class="quiet" type="button" :disabled="busy" @click="open('continue')"><Globe :size="17"/>继续 DNS 联动</button><button v-if="unresolved.dns?.stage === 'dns_submitted'" class="quiet" type="button" :disabled="busy" @click="start('verify')"><Check :size="17"/>只读核验 DNS 联动</button><button class="quiet" type="button" :disabled="busy" @click="open('acknowledge')"><Check :size="17"/>核对并接受当前状态</button></div></div>
    <p v-if="!snapshot || snapshot.cacheMiss && !snapshot.items.length" class="meta" role="status">{{ busy ? '正在读取域名' : '域名尚未同步' }}</p>
    <ul v-else-if="snapshot.items.length" class="worker-domain-list">
      <li v-for="domain in snapshot.items" :key="domain.id"><div><a class="action-link" :href="`https://${domain.name}`" target="_blank" rel="noopener noreferrer">{{ domain.name }}<ExternalLink :size="15"/></a><div class="meta">{{ labels[domain.status] || domain.status }}<span v-if="domain.verificationStatus"> · DNS：{{ labels[domain.verificationStatus] || domain.verificationStatus }}</span><span v-if="domain.validationStatus"> · 证书：{{ labels[domain.validationStatus] || domain.validationStatus }}</span></div><div v-if="domain.txtName && domain.txtValue" class="meta mono">TXT {{ domain.txtName }} = {{ domain.txtValue }}</div></div>
        <div class="row"><button class="icon-button quiet" type="button" :title="`管理 ${domain.name} DNS`" :aria-label="`管理 ${domain.name} DNS`" :disabled="busy || !editable" @click="dnsHostname = domain.name"><Globe :size="18"/></button><button class="icon-button quiet" type="button" :title="`重新验证 ${domain.name}`" :aria-label="`重新验证 ${domain.name}`" :disabled="busy || !editable" @click="open('retry', domain)"><RotateCw :size="18"/></button><button class="icon-button quiet danger" type="button" :title="`解除 ${domain.name} 绑定`" :aria-label="`解除 ${domain.name} 绑定`" :disabled="busy || !editable" @click="open('detach', domain)"><Unlink :size="18"/></button></div>
      </li>
    </ul>
    <p v-else class="meta">暂无自定义域名</p>
    <dl v-if="project.subdomain" class="worker-detail-grid"><div><dt>CNAME 目标</dt><dd class="mono">{{ project.subdomain }}</dd></div><div><dt>DNS 配置</dt><dd><a class="action-link" href="/dns"><ExternalLink :size="16"/>DNS 管理</a></dd></div></dl>
    <form v-if="form" class="form-stack worker-adopt-form" @submit.prevent="start(form as Exclude<Action, 'refresh'>)">
      <div class="section-title"><h3 class="subsection-title">{{ form === 'attach' ? '添加域名' : form === 'detach' ? '解除域名绑定' : form === 'retry' ? '重新验证域名' : form === 'continue' ? '继续 DNS 联动' : '接受当前状态' }}</h3><button class="icon-button quiet" type="button" title="取消域名操作" aria-label="取消域名操作" :disabled="busy" @click="form = ''"><X :size="18"/></button></div>
      <template v-if="form === 'attach'"><label>完整域名<input v-model="hostname" required maxlength="253" :disabled="busy" placeholder="site.example.com" autocomplete="off" spellcheck="false"/></label><p v-if="!linkedDNS" class="meta">只添加 Pages 关联，不改写已有 DNS。外部 DNS 的子域名需配置 CNAME；根域名需位于此 Cloudflare 账号。</p></template>
      <template v-else-if="form === 'acknowledge'"><p class="meta">只读取并接受当前远端状态，不重试原操作，也不表示原操作成功。{{ unresolved?.dns ? '未完成的 DNS 联动将停止，现有记录保留。' : '' }}</p><label>输入 Pages 名称确认<input v-model="confirmation" :disabled="busy" :placeholder="projectName" autocomplete="off" spellcheck="false"/></label><button class="primary" :disabled="busy || confirmation !== projectName"><Check :size="17"/>确认当前状态</button></template>
      <template v-else-if="form === 'detach' || form === 'retry'"><p class="meta">{{ form === 'detach' ? linkedDNS ? '先解除 Pages 关联，再删除所选 CNAME；项目与部署保留。' : '解除 Pages 域名关联，保留项目、部署及 DNS 记录。' : '向 Cloudflare 重新发起 DNS 和证书验证，不改写 DNS。' }}</p></template>
      <label v-if="form === 'attach' || form === 'detach'" class="check-label"><input v-model="linkedDNS" type="checkbox" :disabled="busy || !lifecycleHostname" @change="dnsPreview = undefined; confirmation = ''; linkedDNS && start('preview')"/>{{ form === 'attach' ? '同时配置 CNAME' : '同时删除所选 CNAME' }}</label>
      <div v-if="linkedDNS" class="form-stack pages-domain-dns-fields">
        <div class="section-title"><h3 class="subsection-title">{{ form === 'continue' ? '继续未完成 DNS' : 'DNS 联动' }}</h3><button class="icon-button quiet" type="button" title="刷新域名联动 DNS 预览" aria-label="刷新域名联动 DNS 预览" :disabled="busy || !lifecycleHostname" @click="start('preview')"><RefreshCw :size="17"/></button></div>
        <p class="meta mono">{{ lifecycleHostname }} → {{ dnsPreview?.target || project.subdomain }}</p>
        <label v-if="dnsPreview?.dns.zones.length">DNS 联动区域<select v-model="zoneId" aria-label="DNS 联动区域" :disabled="busy || form === 'continue'" @change="confirmation = ''; start('preview')"><option v-for="zone in dnsPreview.dns.zones" :key="zone.id" :value="zone.id">{{ zone.name }}</option></select></label>
        <p v-if="!dnsPreview" class="meta" role="status">{{ busy ? '正在核对 DNS 联动' : '请刷新 DNS 联动预览' }}</p>
        <p v-else-if="!dnsPreview.dns.zone" class="notice">未找到可访问区域，可取消 DNS 联动后仅操作 Pages。</p>
        <p v-else-if="dnsPreview.dns.pending.length" class="notice">DNS 有待核验写入，不能继续提交。</p>
        <template v-else-if="form === 'attach' || form === 'continue' && unresolved?.dns?.operation !== 'delete'"><p v-if="dnsPreview.keepAllowed" class="meta">保留已有同目标 CNAME，不改写记录。</p><label v-else-if="dnsPreview.createAllowed" class="check-label"><input v-model="proxied" type="checkbox" :disabled="busy || form === 'continue'"/>Cloudflare 代理</label><p v-else class="notice">已有同名记录或区域未启用，不能自动覆盖。</p></template>
        <template v-else><label v-if="form === 'detach'">删除的 CNAME<select v-model="recordId" aria-label="删除的 CNAME" :disabled="busy"><option value="">请选择记录</option><option v-for="item in dnsPreview.dns.records.filter(item => dnsPreview?.deletable.includes(item.id))" :key="item.id" :value="item.id">{{ item.content }} · {{ item.id }}</option></select></label><p v-else class="meta mono">所选记录：{{ unresolved?.dns?.recordId }}</p><p v-if="!dnsPreview.deletable.length" class="notice">没有可删除的同目标 CNAME，不能继续联动。</p></template>
      </div>
      <label v-if="form === 'detach' || form === 'retry' || form === 'continue' || form === 'attach' && linkedDNS">{{ form === 'attach' || form === 'continue' ? '输入完整域名确认' : '输入域名确认' }}<input v-model="confirmation" :disabled="busy" :placeholder="lifecycleHostname" autocomplete="off" spellcheck="false"/></label>
      <button v-if="form === 'attach'" class="primary" :disabled="busy || !editable || !hostname.trim() || linkedDNS && !dnsRequest"><Plus :size="17"/>确认添加</button>
      <button v-if="form === 'detach' || form === 'retry'" :class="form === 'detach' ? 'danger' : 'primary'" :disabled="busy || !editable || confirmation !== selected?.name || linkedDNS && !dnsRequest"><Unlink v-if="form === 'detach'" :size="17"/><RotateCw v-else :size="17"/>{{ form === 'detach' ? '确认解除绑定' : '确认重新验证' }}</button>
      <button v-if="form === 'continue'" class="primary" :disabled="busy || !dnsRequest"><Globe :size="17"/>确认继续 DNS</button>
    </form>
    <PagesDNSDialog v-if="dnsHostname" :account-id="accountId" :project-name="projectName" :hostname="dnsHostname" :project="project" :tasks="tasks" :maintenance="maintenance || reading || submitting || pending" @close="dnsHostname = ''" @busy="dnsBusy = $event" @changed="(task, message) => emit('changed', task, message)"/>
  </div>
</template>

<style scoped>
.pages-domain-pane .notice > .row { flex-wrap: wrap; }
.pages-domain-pane .notice > .row button { white-space: nowrap; }
.worker-adopt-form > .section-title, .pages-domain-dns-fields .section-title { margin-bottom: 0; }
.worker-adopt-form .section-title .subsection-title { margin: 0; }
.pages-domain-dns-fields > p { margin: 0; overflow-wrap: anywhere; }
@media (max-width: 600px) {
  .worker-domain-list li { display: grid; grid-template-columns: minmax(0, 1fr); }
  .worker-domain-list li > .row { justify-content: flex-end; }
}
</style>
