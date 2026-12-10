<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { Copy, ExternalLink, FileUp, Pencil, Plus, RefreshCw, ShieldCheck, Trash2 } from '@lucide/vue'
import { ApiError, api } from '../api'
import { copyText } from '../clipboard'
import { notify } from '../feedback'
import type { AccountProfile, AuthorizationStatus, Task } from '../types'
import EditorDialog from './EditorDialog.vue'
import ErrorNotice from './ErrorNotice.vue'
import { presentError } from '../errors'

const props = defineProps<{ status?: AuthorizationStatus; accounts: AccountProfile[]; usable: boolean; tasks: Task[]; maintenance: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, acceptedMessage?: string] }>()
const busy = ref(false), error = ref(''), confirmClear = ref(false), confirmReauthorize = ref(false), selectedFile = ref<File>(), fileInput = ref<HTMLInputElement>()
const selectedId = ref('legacy'), dialogMode = ref<'create' | 'rename' | 'delete' | ''>(''), profileName = ref('')
const tokenDialog = ref(false), tokenForm = reactive({ accountId: '', zoneId: '', token: '', force: false })
const errorDetail = ref('')
function showError(reason: unknown) { error.value = presentError(reason); errorDetail.value = reason instanceof ApiError ? reason.detail : '' }
const selected = computed(() => props.accounts.find(account => account.id === selectedId.value))
const selectedStatus = computed(() => selected.value || (selectedId.value === 'legacy' ? props.status : undefined))
const accountTasks = computed(() => props.tasks.filter(t => t.kind.startsWith('cloudflare.') && (t.targetId === `account:${selectedId.value}` || selectedId.value === 'legacy' && t.targetId === 'cloudflare')))
const active = computed(() => accountTasks.value.find(t => ['queued', 'running', 'waiting_user', 'cancelling'].includes(t.state)))
const disabled = computed(() => busy.value || !!active.value || props.maintenance)
const labels: Record<string, string> = { missing: '未授权', invalid: '证书无效', unverified: '待验证', authorized: '已授权', unknown: '状态未知' }
let requestKey = '', requestForce: boolean | undefined
function accountPath(action: string) { return `cloudflare/accounts/${selectedId.value}/${action}` }
watch(selectedId, () => { error.value = ''; errorDetail.value = '' })
watch([dialogMode, confirmClear, confirmReauthorize, tokenDialog], () => { error.value = ''; errorDetail.value = '' })

async function authorize(force = false) {
  busy.value = true; error.value = ''
  if (!requestKey || requestForce !== force) {
    requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
    requestForce = force
  }
  try {
    const task = await api<Task>(accountPath('login'), 'POST', { force }, requestKey)
    requestKey = ''; requestForce = undefined; confirmReauthorize.value = false
    emit('changed', task, force ? '重新授权任务已创建' : '授权任务已创建')
  } catch (e) { showError(e) } finally { busy.value = false }
}
function beginAuthorization() { if (selectedStatus.value?.certificatePresent) confirmReauthorize.value = true; else void authorize() }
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
async function copyURL(raw: string) { errorDetail.value = ''; if (await copyText(raw)) notify('授权链接已复制'); else error.value = '复制失败' }
async function refreshAccount() {
  busy.value = true; error.value = ''
  try { const task = await api<Task>(accountPath('refresh'), 'POST'); emit('changed', task, '账号刷新任务已创建') } catch (e) { showError(e) } finally { busy.value = false }
}
function openTokenDialog() {
  Object.assign(tokenForm, { accountId: selectedStatus.value?.accountId || selected.value?.accountId || '', zoneId: selectedStatus.value?.zoneId || selected.value?.zoneId || '', token: '', force: false })
  tokenDialog.value = true
}
async function authorizeToken() {
  busy.value = true; error.value = ''
  try {
    const task = await api<Task>(accountPath('token'), 'POST', { ...tokenForm })
    tokenForm.token = ''; tokenDialog.value = false
    emit('changed', task, 'API Token 验证任务已创建')
  } catch (e) { showError(e) } finally { busy.value = false }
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
    <div class="section-title"><span class="badge" :class="selectedStatus?.state === 'authorized' ? 'succeeded' : 'interrupted'">{{ labels[selectedStatus?.state || 'missing'] || selectedStatus?.state }}</span></div>
    <dl class="details"><div v-if="selectedStatus?.accountId"><dt>账户 ID</dt><dd class="mono">{{ selectedStatus.accountId }}</dd></div><div><dt>本机授权文件</dt><dd>{{ selectedStatus?.certificatePresent ? '已保存' : '未配置' }}</dd></div><div v-if="selectedStatus?.authMethod"><dt>授权方式</dt><dd>{{ selectedStatus.authMethod === 'api_token' ? 'Cloudflare API Token' : 'Cloudflare 浏览器授权' }}</dd></div><div v-if="selectedStatus?.checkedAt && !selectedStatus.checkedAt.startsWith('0001')"><dt>最近验证</dt><dd>{{ new Date(selectedStatus.checkedAt).toLocaleString() }}</dd></div></dl>
    <ErrorNotice v-if="selectedStatus?.state === 'invalid'" :error="selectedStatus.error"/>
    <div class="form-actions"><button class="primary" :disabled="disabled || !usable || !selected" @click="selectedStatus?.certificatePresent && selectedStatus.state !== 'invalid' ? refreshAccount() : beginAuthorization()"><RefreshCw v-if="selectedStatus?.certificatePresent && selectedStatus.state !== 'invalid'" :size="18"/><ShieldCheck v-else :size="18"/>{{ selectedStatus?.certificatePresent && selectedStatus.state !== 'invalid' ? '验证当前授权' : selectedStatus?.certificatePresent ? '重新授权' : '开始授权' }}</button><button :disabled="disabled || !usable || !selected" @click="openTokenDialog"><ShieldCheck :size="18"/>使用 API Token 授权</button><button v-if="selectedStatus?.certificatePresent && selectedStatus.state !== 'invalid'" :disabled="disabled || !usable" @click="confirmReauthorize = true"><ShieldCheck :size="18"/>重新授权</button><button :disabled="disabled || !selectedStatus?.certificatePresent" @click="error = ''; confirmClear = true"><Trash2 :size="18"/>清除本机授权</button></div>
    <div v-if="active?.url" class="authorization-link"><a class="action-link primary" :href="active.url" target="_blank" rel="noopener noreferrer"><ExternalLink :size="18"/>打开 Cloudflare</a><button class="icon-button quiet" title="复制授权链接" @click="copyURL(active.url)"><Copy :size="18"/></button><p class="meta mono">{{ active.url }}</p></div>
  </div></section>
  <section class="section"><div class="tool-frame"><h2>导入证书</h2><div class="form-stack narrow"><label>cert.pem<input ref="fileInput" type="file" accept=".pem" :disabled="disabled" @change="chooseFile"/></label><button :disabled="disabled || !usable || !selectedFile" @click="importCert"><FileUp :size="18"/>验证并导入</button></div></div></section>
  <ErrorNotice v-if="error && !confirmClear && !confirmReauthorize && !dialogMode" :error="errorDetail || error" :message="error"/>
  <EditorDialog v-if="confirmReauthorize" title="确认重新授权" :busy="busy" @close="confirmReauthorize = false"><p>这会重新打开 Cloudflare 官方授权，并用新证书替换本机证书。Cloudflare 可能新增云端授权凭据；面板不会撤销旧凭据。请仅在当前证书无效、账号或授权范围需要变更时继续；现有隧道不会被删除。</p><ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/><div class="form-actions"><button class="primary" :disabled="disabled || !usable" @click="authorize(true)"><ShieldCheck :size="18"/>确认重新授权</button><button class="quiet" :disabled="busy" @click="confirmReauthorize = false">取消</button></div></EditorDialog>
  <EditorDialog v-if="tokenDialog" title="使用 Cloudflare API Token 授权" :busy="busy" @close="tokenDialog = false"><form class="form-stack" @submit.prevent="authorizeToken"><p>面板会把 Token 包装为 cloudflared 兼容的本机 cert.pem 凭据，并通过读取隧道列表验证。不会创建或撤销 Cloudflare Token；配置备份会包含此授权文件。</p><label>账户 ID<input v-model="tokenForm.accountId" required minlength="32" maxlength="32" pattern="[A-Fa-f0-9]{32}" autocomplete="off" spellcheck="false"/></label><label>区域 ID<input v-model="tokenForm.zoneId" required minlength="32" maxlength="32" pattern="[A-Fa-f0-9]{32}" autocomplete="off" spellcheck="false"/></label><label>Cloudflare API Token<input v-model="tokenForm.token" type="password" required minlength="8" maxlength="8192" autocomplete="off" spellcheck="false"/></label><div class="form-actions"><a class="action-link" href="https://dash.cloudflare.com/profile/api-tokens" target="_blank" rel="noopener noreferrer"><ExternalLink :size="18"/>查看 Cloudflare Token 列表</a></div><p class="meta">Token 至少需要账户级 Cloudflare Tunnel Read；创建和删除隧道需要 Tunnel Edit，设置域名路由还需要对应区域的 DNS Edit。</p><label v-if="selectedStatus?.certificatePresent" class="check-label"><input v-model="tokenForm.force" type="checkbox"/>确认替换当前本机授权；不会撤销 Cloudflare 上的旧 Token 或授权</label><ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/><div class="form-actions"><button class="primary" :disabled="disabled || !usable || !selected || selectedStatus?.certificatePresent && !tokenForm.force"><ShieldCheck :size="18"/>验证并授权</button><button class="quiet" type="button" :disabled="busy" @click="tokenDialog = false">取消</button></div></form></EditorDialog>
  <EditorDialog v-if="confirmClear" title="清除本机 Cloudflare 授权" :busy="busy" @close="confirmClear = false"><p>仅清除本机账户证书。现有隧道凭据与远端隧道保留，不撤销云端授权。</p><ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/><div class="form-actions"><button class="danger" :disabled="busy" @click="clear"><Trash2 :size="18"/>确认清除</button><button class="quiet" :disabled="busy" @click="confirmClear = false">取消</button></div></EditorDialog>
  <EditorDialog v-if="dialogMode === 'create' || dialogMode === 'rename'" :title="dialogMode === 'create' ? '添加 Cloudflare 账号' : '重命名账号'" :busy="busy" @close="dialogMode = ''"><form class="form-stack" @submit.prevent="saveProfile"><label>显示名称<input v-model="profileName" maxlength="64" required/></label><ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/><button class="primary" :disabled="busy || !profileName.trim()"><Plus v-if="dialogMode === 'create'" :size="18"/><Pencil v-else :size="18"/>保存</button></form></EditorDialog>
  <EditorDialog v-if="dialogMode === 'delete'" title="移除本地账号资料" :busy="busy" @close="dialogMode = ''"><p>这会删除该账号在面板中的本地证书和缓存。远端 Cloudflare 账号与隧道不会被删除；仍有关联隧道或运行任务时不能移除。</p><ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/><div class="form-actions"><button class="danger" :disabled="busy" @click="saveProfile"><Trash2 :size="18"/>确认移除</button><button class="quiet" :disabled="busy" @click="dialogMode = ''">取消</button></div></EditorDialog>
</template>
