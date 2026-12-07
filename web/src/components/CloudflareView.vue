<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Copy, ExternalLink, FileUp, Globe, Pencil, Plus, RefreshCw, ShieldCheck, Trash2 } from '@lucide/vue'
import { ApiError, api } from '../api'
import { copyText } from '../clipboard'
import { notify } from '../feedback'
import type { AccountProfile, AuthorizationStatus, Task } from '../types'
import EditorDialog from './EditorDialog.vue'
import APITokenSettings from './APITokenSettings.vue'
import ErrorNotice from './ErrorNotice.vue'
import { presentError } from '../errors'

const props = defineProps<{ status?: AuthorizationStatus; accounts: AccountProfile[]; usable: boolean; tasks: Task[]; maintenance: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string]; navigateDns: [] }>()
const busy = ref(false), error = ref(''), confirmClear = ref(false), confirmClearDns = ref(false), selectedFile = ref<File>(), fileInput = ref<HTMLInputElement>()
const selectedId = ref('legacy'), dialogMode = ref<'create' | 'rename' | 'delete' | ''>(''), profileName = ref('')
const dnsToken = ref('')
const errorDetail = ref('')
function showError(reason: unknown) { error.value = presentError(reason); errorDetail.value = reason instanceof ApiError ? reason.detail : '' }
const selected = computed(() => props.accounts.find(account => account.id === selectedId.value))
const selectedStatus = computed(() => selected.value || (selectedId.value === 'legacy' ? props.status : undefined))
const accountTasks = computed(() => props.tasks.filter(t => t.kind.startsWith('cloudflare.') && (t.targetId === `account:${selectedId.value}` || selectedId.value === 'legacy' && t.targetId === 'cloudflare')))
const active = computed(() => accountTasks.value.find(t => ['queued', 'running', 'waiting_user', 'cancelling'].includes(t.state)))
const disabled = computed(() => busy.value || !!active.value || props.maintenance)
const labels: Record<string, string> = { missing: '未授权', invalid: '证书无效', unverified: '待验证', authorized: '已授权', unknown: '状态未知' }
let requestKey = ''
function accountPath(action: string) { return `cloudflare/accounts/${selectedId.value}/${action}` }
watch(selectedId, () => { dnsToken.value = ''; error.value = ''; errorDetail.value = '' })
watch([dialogMode, confirmClear, confirmClearDns], () => { error.value = ''; errorDetail.value = '' })

async function authorize() {
  busy.value = true; error.value = ''
  requestKey ||= Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
  try { const task = await api<Task>(accountPath('login'), 'POST', undefined, requestKey); requestKey = ''; emit('changed', task, '授权任务已创建') } catch (e) { showError(e) } finally { busy.value = false }
}
function chooseFile(event: Event) { selectedFile.value = (event.target as HTMLInputElement).files?.[0]; error.value = '' }
async function importCert() {
  const file = selectedFile.value; if (!file) return
  busy.value = true; error.value = ''
  try {
    if (file.size > 65536) throw new Error('证书文件不能超过 64 KiB')
    const form = new FormData(); form.append('file', file)
    const task = await api<Task>(accountPath('cert/import'), 'POST', form)
    selectedFile.value = undefined; if (fileInput.value) fileInput.value.value = ''; emit('changed', task, '证书验证任务已创建')
  } catch (e) { showError(e) } finally { busy.value = false }
}
async function clear() {
  busy.value = true; error.value = ''
  try { const task = await api<Task>(accountPath('logout'), 'POST', { confirm: true, revision: selected.value?.revision }); confirmClear.value = false; emit('changed', task, '清除授权任务已创建') } catch (e) { showError(e) } finally { busy.value = false }
}
async function saveDnsToken() {
  if (!selected.value?.accountId || !dnsToken.value) return
  busy.value = true; error.value = ''
  try {
    const task = await api<Task>(accountPath('dns-token'), 'PUT', { token: dnsToken.value, revision: selected.value.dnsToken?.revision || 0 })
    dnsToken.value = ''
    emit('changed', task, 'DNS Token 验证任务已创建')
  } catch (e) { showError(e) } finally { dnsToken.value = ''; busy.value = false }
}
async function clearDnsToken() {
  busy.value = true; error.value = ''
  try {
    const task = await api<Task>(accountPath('dns-token'), 'DELETE', { confirm: true, revision: selected.value?.dnsToken?.revision || 0 })
    confirmClearDns.value = false
    emit('changed', task, '清除 DNS Token 任务已创建')
  } catch (e) { showError(e) } finally { busy.value = false }
}
async function copyURL(raw: string) { errorDetail.value = ''; if (await copyText(raw)) notify('授权链接已复制'); else error.value = '复制失败' }
async function refreshAccount() {
  busy.value = true; error.value = ''
  try { const task = await api<Task>(accountPath('refresh'), 'POST'); emit('changed', task, '账号刷新任务已创建') } catch (e) { showError(e) } finally { busy.value = false }
}
async function saveProfile() {
  busy.value = true; error.value = ''
  try {
    if (dialogMode.value === 'create') {
      const profile = await api<AccountProfile>('cloudflare/accounts', 'POST', { name: profileName.value.trim() })
      selectedId.value = profile.id
      emit('changed', undefined, 'Cloudflare 账号已添加')
    } else if (dialogMode.value === 'rename' && selected.value) {
      await api(`cloudflare/accounts/${selectedId.value}`, 'PATCH', { name: profileName.value.trim(), revision: selected.value.revision })
      emit('changed', undefined, '账号名称已更新')
    } else if (dialogMode.value === 'delete') {
      await api(`cloudflare/accounts/${selectedId.value}`, 'DELETE', { confirm: true, revision: selected.value?.revision })
      selectedId.value = 'legacy'
      emit('changed', undefined, '本地账号资料已移除')
    }
    dialogMode.value = ''
  } catch (e) { showError(e) } finally { busy.value = false }
}
</script>

<template>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>Cloudflare 账号</h2><div class="row"><select v-model="selectedId" aria-label="选择 Cloudflare 账号"><option v-for="account in accounts" :key="account.id" :value="account.id">{{ account.name }}</option></select><button class="icon-button quiet" title="添加账号" aria-label="添加账号" @click="profileName = ''; dialogMode = 'create'"><Plus :size="18"/></button><button v-if="selected && selected.id !== 'legacy'" class="icon-button quiet" title="重命名账号" aria-label="重命名账号" @click="profileName = selected.name; dialogMode = 'rename'"><Pencil :size="18"/></button><button v-if="selected && selected.id !== 'legacy'" class="icon-button quiet" title="移除本地账号资料" aria-label="移除本地账号资料" @click="error = ''; dialogMode = 'delete'"><Trash2 :size="18"/></button></div></div>
    <div class="section-title"><span class="badge" :class="selectedStatus?.state === 'authorized' ? 'succeeded' : 'interrupted'">{{ labels[selectedStatus?.state || 'missing'] || selectedStatus?.state }}</span><button class="icon-button quiet" title="刷新此账号" aria-label="刷新此账号" :disabled="disabled || !selectedStatus?.certificatePresent || !usable" @click="refreshAccount"><RefreshCw :size="18"/></button></div>
    <dl class="details"><div v-if="selectedStatus?.accountId"><dt>账户 ID</dt><dd class="mono">{{ selectedStatus.accountId }}</dd></div><div><dt>本机证书</dt><dd>{{ selectedStatus?.certificatePresent ? '已保存' : '未配置' }}</dd></div><div v-if="selectedStatus?.checkedAt && !selectedStatus.checkedAt.startsWith('0001')"><dt>最近验证</dt><dd>{{ new Date(selectedStatus.checkedAt).toLocaleString() }}</dd></div></dl>
    <ErrorNotice v-if="selectedStatus?.state === 'invalid'" :error="selectedStatus.error"/>
    <div class="form-actions"><button class="primary" :disabled="disabled || !usable || !selected" @click="authorize"><ShieldCheck :size="18"/>{{ selectedStatus?.certificatePresent ? '重新授权' : '开始授权' }}</button><button :disabled="disabled || !selectedStatus?.certificatePresent" @click="error = ''; confirmClear = true"><Trash2 :size="18"/>清除本机授权</button></div>
    <div v-if="active?.url" class="authorization-link"><a class="action-link primary" :href="active.url" target="_blank" rel="noopener noreferrer"><ExternalLink :size="18"/>打开 Cloudflare</a><button class="icon-button quiet" title="复制授权链接" @click="copyURL(active.url)"><Copy :size="18"/></button><p class="meta mono">{{ active.url }}</p></div>
  </div></section>
  <APITokenSettings :account-id="selectedId" :tasks="tasks" :maintenance="maintenance" @changed="(task, message) => emit('changed', task, message)"/>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>DNS API Token</h2><span class="badge" :class="selected?.dnsToken?.state === 'verified' ? 'succeeded' : 'interrupted'">{{ selected?.dnsToken?.state === 'verified' ? '已验证' : selected?.dnsToken?.state === 'unverified' ? '待核验 DNS 权限' : selected?.dnsToken?.state === 'invalid' ? '状态异常' : '未配置' }}</span></div>
    <p class="meta">{{ selected?.dnsToken?.source === 'global' ? '当前使用全局默认 Token。' : selected?.dnsToken?.configured ? '当前使用此账号的 DNS 单独配置。' : '未单独配置时使用全局默认 Token。' }}读取需要 Zone Read 与 DNS Read，写入另需 DNS Edit。</p>
    <dl class="details"><div><dt>Token 状态</dt><dd>{{ selected?.dnsToken?.configured ? '已保存' : '未保存' }}</dd></div><div><dt>最近区域写入权限</dt><dd>{{ selected?.dnsToken?.writeState === 'verified' ? '已验证' : selected?.dnsToken?.writeState === 'forbidden' ? '缺少 DNS Edit' : '尚未核验' }}</dd></div><div v-if="selected?.dnsToken?.writeZoneId"><dt>最近写入区域</dt><dd class="mono">{{ selected.dnsToken.writeZoneId }}</dd></div><div v-if="selected?.dnsToken?.checkedAt && !selected.dnsToken.checkedAt.startsWith('0001')"><dt>最近验证</dt><dd>{{ new Date(selected.dnsToken.checkedAt).toLocaleString() }}</dd></div></dl>
    <ErrorNotice :error="selected?.dnsToken?.error"/>
    <form class="dns-token-form" @submit.prevent="saveDnsToken">
      <label>Cloudflare API Token<input v-model="dnsToken" type="password" autocomplete="off" spellcheck="false" :disabled="disabled || !selected?.accountId" placeholder="读取需要 Zone Read 与 DNS Read；写入另需 DNS Edit"/></label>
      <div class="form-actions">
        <button class="primary" :disabled="disabled || !selected?.accountId || !dnsToken"><ShieldCheck :size="18"/>验证并保存</button>
        <a class="action-link" href="https://dash.cloudflare.com/profile/api-tokens" target="_blank" rel="noopener noreferrer" title="打开 Cloudflare API Token 页面"><ExternalLink :size="18"/>获取 Token</a>
        <button v-if="selected?.dnsToken?.configured && selected.dnsToken.source !== 'global'" type="button" :disabled="disabled" @click="error = ''; confirmClearDns = true"><Trash2 :size="18"/>清除单独配置</button>
        <button type="button" class="quiet" @click="emit('navigateDns')"><Globe :size="18"/>打开 DNS 管理</button>
      </div>
    </form>
    <p v-if="!selected?.accountId" class="notice">请先使用 API Token 绑定 Account ID，或导入此账号的隧道证书。</p>
  </div></section>
  <section class="section"><div class="tool-frame"><h2>导入证书</h2><div class="form-stack narrow"><label>cert.pem<input ref="fileInput" type="file" accept=".pem" :disabled="disabled" @change="chooseFile"/></label><button :disabled="disabled || !usable || !selectedFile" @click="importCert"><FileUp :size="18"/>验证并导入</button></div></div></section>
  <ErrorNotice v-if="error && !confirmClear && !confirmClearDns && !dialogMode" :error="errorDetail || error" :message="error"/>
  <EditorDialog v-if="confirmClear" title="清除本机 Cloudflare 授权" :busy="busy" @close="confirmClear = false"><p>仅清除本机账户证书。现有隧道凭据与远端隧道保留，不撤销云端授权。</p><ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/><div class="form-actions"><button class="danger" :disabled="busy" @click="clear"><Trash2 :size="18"/>确认清除</button><button class="quiet" :disabled="busy" @click="confirmClear = false">取消</button></div></EditorDialog>
  <EditorDialog v-if="confirmClearDns" title="清除 DNS 单独配置" :busy="busy" @close="confirmClearDns = false"><p>清除后恢复使用全局默认 Token；未配置全局 Token 时，DNS 管理将暂不可用。不会撤销云端 Token 或影响隧道运行。</p><ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/><div class="form-actions"><button class="danger" :disabled="busy" @click="clearDnsToken"><Trash2 :size="18"/>确认清除</button><button class="quiet" :disabled="busy" @click="confirmClearDns = false">取消</button></div></EditorDialog>
  <EditorDialog v-if="dialogMode === 'create' || dialogMode === 'rename'" :title="dialogMode === 'create' ? '添加 Cloudflare 账号' : '重命名账号'" :busy="busy" @close="dialogMode = ''"><form class="form-stack" @submit.prevent="saveProfile"><label>显示名称<input v-model="profileName" maxlength="64" required/></label><ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/><button class="primary" :disabled="busy || !profileName.trim()"><Plus v-if="dialogMode === 'create'" :size="18"/><Pencil v-else :size="18"/>保存</button></form></EditorDialog>
  <EditorDialog v-if="dialogMode === 'delete'" title="移除本地账号资料" :busy="busy" @close="dialogMode = ''"><p>这会删除该账号在面板中的本地证书和缓存。远端 Cloudflare 账号与隧道不会被删除；仍有关联隧道或运行任务时不能移除。</p><ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/><div class="form-actions"><button class="danger" :disabled="busy" @click="saveProfile"><Trash2 :size="18"/>确认移除</button><button class="quiet" :disabled="busy" @click="dialogMode = ''">取消</button></div></EditorDialog>
</template>
