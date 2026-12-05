<script setup lang="ts">
import { computed, ref } from 'vue'
import { Copy, ExternalLink, FileUp, RefreshCw, ShieldCheck, Trash2 } from '@lucide/vue'
import { ApiError, api } from '../api'
import { copyText } from '../clipboard'
import { notify } from '../feedback'
import type { AuthorizationStatus, Task } from '../types'
import EditorDialog from './EditorDialog.vue'
import TaskList from './TaskList.vue'
import ErrorNotice from './ErrorNotice.vue'
import { presentError } from '../errors'

const props = defineProps<{ status?: AuthorizationStatus; usable: boolean; tasks: Task[]; maintenance: boolean }>()
const emit = defineEmits<{ changed: [task?: Task] }>()
const busy = ref(false), error = ref(''), confirmClear = ref(false), selectedFile = ref<File>(), fileInput = ref<HTMLInputElement>()
const errorDetail = ref('')
function showError(reason: unknown) { error.value = presentError(reason); errorDetail.value = reason instanceof ApiError ? reason.detail : '' }
const accountTasks = computed(() => props.tasks.filter(t => t.kind.startsWith('cloudflare.')))
const active = computed(() => accountTasks.value.find(t => ['queued', 'running', 'waiting_user', 'cancelling'].includes(t.state)))
const disabled = computed(() => busy.value || !!active.value || props.maintenance)
const labels: Record<string, string> = { missing: '未授权', invalid: '证书无效', unverified: '待验证', authorized: '已授权', unknown: '状态未知' }
let requestKey = ''

async function authorize() {
  busy.value = true; error.value = ''
  requestKey ||= Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
  try { await api('cloudflare/login', 'POST', undefined, requestKey); requestKey = ''; notify('授权任务已创建'); emit('changed') } catch (e) { showError(e) } finally { busy.value = false }
}
function chooseFile(event: Event) { selectedFile.value = (event.target as HTMLInputElement).files?.[0]; error.value = '' }
async function importCert() {
  const file = selectedFile.value; if (!file) return
  busy.value = true; error.value = ''
  try {
    if (file.size > 65536) throw new Error('证书文件不能超过 64 KiB')
    const form = new FormData(); form.append('file', file)
    const task = await api<Task>('cloudflare/cert/import', 'POST', form)
    selectedFile.value = undefined; if (fileInput.value) fileInput.value.value = ''; notify('证书验证任务已创建'); emit('changed', task)
  } catch (e) { showError(e) } finally { busy.value = false }
}
async function clear() {
  busy.value = true; error.value = ''
  try { await api('cloudflare/logout', 'POST', { confirm: true }); confirmClear.value = false; notify('清除授权任务已创建'); emit('changed') } catch (e) { showError(e) } finally { busy.value = false }
}
async function copyURL(raw: string) { errorDetail.value = ''; if (await copyText(raw)) notify('授权链接已复制'); else error.value = '复制失败' }
</script>

<template>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>账户授权</h2><span class="badge" :class="status?.state === 'authorized' ? 'succeeded' : 'interrupted'">{{ labels[status?.state || 'missing'] }}</span></div>
    <dl class="details"><div v-if="status?.accountId"><dt>账户 ID</dt><dd class="mono">{{ status.accountId }}</dd></div><div><dt>本机证书</dt><dd>{{ status?.certificatePresent ? '已保存' : '未配置' }}</dd></div><div v-if="status?.checkedAt && !status.checkedAt.startsWith('0001')"><dt>验证时间</dt><dd>{{ new Date(status.checkedAt).toLocaleString() }}<span v-if="status.stale" class="badge interrupted">已过期</span></dd></div></dl>
    <ErrorNotice :error="status?.error"/>
    <div class="form-actions"><button class="primary" :disabled="disabled || !usable" @click="authorize"><ShieldCheck :size="18"/>{{ status?.certificatePresent ? '重新授权' : '开始授权' }}</button><button :disabled="disabled || !status?.certificatePresent" @click="error = ''; confirmClear = true"><Trash2 :size="18"/>清除本机授权</button></div>
    <div v-if="active?.url" class="authorization-link"><a class="action-link primary" :href="active.url" target="_blank" rel="noopener noreferrer"><ExternalLink :size="18"/>打开 Cloudflare</a><button class="icon-button quiet" title="复制授权链接" @click="copyURL(active.url)"><Copy :size="18"/></button><p class="meta mono">{{ active.url }}</p></div>
  </div></section>
  <section class="section"><div class="tool-frame"><h2>导入证书</h2><div class="form-stack narrow"><label>cert.pem<input ref="fileInput" type="file" accept=".pem" :disabled="disabled" @change="chooseFile"/></label><button :disabled="disabled || !usable || !selectedFile" @click="importCert"><FileUp :size="18"/>验证并导入</button></div></div></section>
  <ErrorNotice v-if="error && !confirmClear" :error="errorDetail || error" :message="error"/>
  <section class="section"><div class="tool-frame"><h2>授权任务</h2><TaskList :tasks="accountTasks"/></div></section>
  <EditorDialog v-if="confirmClear" title="清除本机 Cloudflare 授权" :busy="busy" @close="confirmClear = false"><p>仅清除本机账户证书。现有隧道凭据与远端隧道保留，不撤销云端授权。</p><ErrorNotice v-if="error" :error="errorDetail || error" :message="error"/><div class="form-actions"><button class="danger" :disabled="busy" @click="clear"><Trash2 :size="18"/>确认清除</button><button class="quiet" :disabled="busy" @click="confirmClear = false">取消</button></div></EditorDialog>
</template>
