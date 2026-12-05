<script setup lang="ts">
import { computed, ref } from 'vue'
import { FolderInput, FolderOpen, FolderUp, RefreshCw, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import TaskList from './TaskList.vue'
import DirectoryPicker from './DirectoryPicker.vue'
import type { Task } from '../types'

type LegacyTunnel = { configFile: string; id?: string; originUrl?: string; protocol?: string; credentialsPresent: boolean; credentialsValid: boolean; ingressRules: number; adoptable: boolean; reasons?: string[]; fingerprint?: string; legacyUnit?: string; unitFragment?: string; unitState: string; unitEnabled: boolean; unitVerified: boolean }
type Preview = { directory: string; certificatePresent: boolean; certificateValid: boolean; certificateAccount?: string; items: LegacyTunnel[] }
const props = defineProps<{ tasks: Task[]; managedIds?: string[] }>()
const emit = defineEmits<{ changed: [task?: Task] }>()
const directory = ref(''), preview = ref<Preview>(), busy = ref(false), confirmStopped = ref(false), error = ref('')
const source = ref<'backend' | 'upload'>('backend'), pickerOpen = ref(false), folderInput = ref<HTMLInputElement>(), uploadID = ref(''), uploadedName = ref('')
const active = computed(() => busy.value || props.tasks.some(task => ['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state) && (task.kind.startsWith('cloudflare.') || task.kind === 'cloudflared.install' || task.kind.startsWith('tunnel.'))))
async function discardUpload() {
  if (uploadID.value) await api(`migration/upload/${uploadID.value}`, 'DELETE')
  uploadID.value = ''; uploadedName.value = ''; preview.value = undefined; confirmStopped.value = false
}
async function switchSource(value: 'backend' | 'upload') {
  if (active.value || source.value === value) return
  try { await discardUpload(); source.value = value; error.value = '' } catch (e) { error.value = e instanceof Error ? e.message : String(e) }
}
async function uploadFolder(event: Event) {
  const files = Array.from((event.target as HTMLInputElement).files || [])
  if (!files.length) return
  busy.value = true; error.value = ''
  try {
    await discardUpload()
    const selected = files.filter(file => /^(cert\.pem|[0-9a-f-]{36}\.json|.+\.ya?ml)$/i.test(file.name))
    if (!selected.length) throw new Error('文件夹中未找到证书、隧道凭据或 YAML 配置')
    if (selected.length > 128 || selected.reduce((sum, file) => sum + file.size, 0) > 2097152) throw new Error('配置目录最多 128 个文件、总计 2 MiB')
    const form = new FormData()
    for (const file of selected) form.append('files', file, file.name)
    const result = await api<{ uploadId: string; preview: Preview }>('migration/upload', 'POST', form)
    uploadID.value = result.uploadId; preview.value = result.preview; uploadedName.value = files[0].webkitRelativePath.split('/')[0] || '上传目录'
  } catch (e) { error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false; if (folderInput.value) folderInput.value.value = '' }
}
function selectDirectory(path: string) { directory.value = path; pickerOpen.value = false; inspect() }

async function inspect() {
  if (!directory.value.trim()) return
  busy.value = true; error.value = ''; preview.value = undefined; confirmStopped.value = false
  try { preview.value = await api<Preview>(`migration/preview?path=${encodeURIComponent(directory.value.trim())}`) }
  catch (e) { error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
async function adopt(item: LegacyTunnel) {
  if (!preview.value || !item.id || !item.fingerprint || !confirmStopped.value) return
  busy.value = true; error.value = ''
  try {
    const task = await api<Task>(uploadID.value ? 'migration/upload/import' : 'migration/import', 'POST', { ...(uploadID.value ? { uploadId: uploadID.value } : { path: preview.value.directory }), id: item.id, fingerprint: item.fingerprint, confirmLegacyStopped: true })
    notify('目录导入任务已创建'); confirmStopped.value = false; emit('changed', task)
  } catch (e) { error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
</script>

<template>
  <section class="section"><div class="tool-frame">
    <h2>旧配置目录</h2>
    <div class="tunnel-modes" role="tablist" aria-label="目录来源"><button role="tab" :aria-selected="source === 'backend'" :class="{ selected: source === 'backend' }" :disabled="active" @click="switchSource('backend')"><FolderOpen :size="18"/>后端目录</button><button role="tab" :aria-selected="source === 'upload'" :class="{ selected: source === 'upload' }" :disabled="active" @click="switchSource('upload')"><FolderUp :size="18"/>上传文件夹</button></div>
    <form v-if="source === 'backend'" class="form-grid" @submit.prevent="inspect">
      <label>后端绝对路径<div class="inline-control"><input v-model="directory" required autocomplete="off" spellcheck="false" :disabled="active" placeholder="配置目录"/><button class="icon-button quiet" type="button" title="选择后端目录" :disabled="active" @click="pickerOpen = true"><FolderOpen :size="18"/></button></div></label>
      <div class="form-actions"><button class="primary" :disabled="active"><RefreshCw :size="17"/>扫描目录</button></div>
    </form>
    <div v-else class="form-stack"><input ref="folderInput" type="file" webkitdirectory multiple hidden @change="uploadFolder"/><div class="form-actions"><button class="primary" :disabled="active" @click="folderInput?.click()"><FolderUp :size="18"/>选择文件夹</button><button v-if="uploadID" :disabled="active" @click="discardUpload().catch(reportError)"><Trash2 :size="18"/>清除上传</button></div><p v-if="uploadedName" class="meta mono">{{ uploadedName }}</p></div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
  </div></section>
  <template v-if="preview">
    <section class="section">
      <div class="section-title"><h2>Cloudflare 证书</h2><span class="badge" :class="preview.certificateValid ? 'succeeded' : 'interrupted'">{{ preview.certificateValid ? '有效' : preview.certificatePresent ? '无效' : '未找到' }}</span></div>
      <dl v-if="preview.certificateAccount" class="details"><div><dt>账号 ID</dt><dd class="mono">{{ preview.certificateAccount }}</dd></div></dl>
      <p class="meta mono">{{ uploadedName || preview.directory }}</p>
    </section>
    <section class="section"><div class="tool-frame">
      <h2>隧道配置</h2>
      <p v-if="preview.items.length === 0" class="empty">未找到 YAML 配置</p>
      <article v-for="item in preview.items" :key="item.configFile" class="task-row">
        <div class="task-heading"><div><strong>{{ item.configFile }}</strong><span class="badge" :class="item.adoptable ? 'succeeded' : 'interrupted'">{{ managedIds?.includes(item.id || '') ? '已接管' : item.adoptable ? '可导入' : '需处理' }}</span></div></div>
        <dl class="details"><div><dt>UUID</dt><dd class="mono">{{ item.id || '未识别' }}</dd></div><div><dt>源站</dt><dd>{{ item.originUrl || '未识别' }}</dd></div><div><dt>凭据</dt><dd>{{ item.credentialsValid ? '有效' : item.credentialsPresent ? '无效' : '缺失' }}</dd></div><div><dt>Ingress 规则</dt><dd>{{ item.ingressRules }}</dd></div><div v-if="item.unitState !== 'not_applicable'"><dt>旧 systemd unit</dt><dd class="mono">{{ item.legacyUnit }} · {{ item.unitState }}{{ item.unitEnabled ? ' · 已启用' : '' }}</dd></div><div v-if="item.unitFragment"><dt>Unit 路径</dt><dd class="mono">{{ item.unitFragment }}<span v-if="!item.unitVerified">（身份不匹配）</span></dd></div></dl>
        <p v-for="reason in item.reasons" :key="reason" class="notice">{{ reason }}</p>
        <button v-if="item.adoptable && !managedIds?.includes(item.id || '')" class="primary" :disabled="active || !confirmStopped" @click="adopt(item)"><FolderInput :size="17"/>导入并接管</button>
      </article>
      <label class="check-label"><input v-model="confirmStopped" type="checkbox" :disabled="active"/>我已停止原机器上的隧道进程并禁用自启；导入后隧道保持停止</label>
      <p class="notice">旧服务运行状态不会由面板修改；旧配置、证书和二进制保持不变。导入前请确认旧服务已停止，避免重复连接。</p>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
    </div></section>
    <section class="section"><div class="tool-frame"><h2>迁移任务</h2><TaskList :tasks="props.tasks.filter(task => task.kind === 'tunnel.migrate')"/></div></section>
  </template>
  <DirectoryPicker v-if="pickerOpen" :initial="directory" @close="pickerOpen = false" @selected="selectDirectory"/>
</template>
