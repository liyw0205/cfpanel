<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Archive, Download, FileUp, FolderOpen, RefreshCw, RotateCcw, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import { presentError } from '../errors'
import type { Task } from '../types'
import EditorDialog from './EditorDialog.vue'
import ErrorNotice from './ErrorNotice.vue'
import TaskList from './TaskList.vue'
import BackupFilePicker from './BackupFilePicker.vue'
type Backup = { id: string; name: string; size: number; createdAt: string }
const props = defineProps<{ tasks: Task[]; maintenance: boolean; dataDir: string; canRestore: boolean }>()
const emit = defineEmits<{ changed: [task?: Task] }>()
const items = ref<Backup[]>([]), limit = ref(5), busy = ref(false), error = ref(''), loading = ref(false)
const selected = ref<Backup>(), action = ref(''), picker = ref(false), local = ref<{ name: string; path: string }>()
const upload = ref<File>(), input = ref<HTMLInputElement>(), uploadMode = ref<'save' | 'restore'>('save')
const backupTasks = computed(() => props.tasks.filter(task => task.kind.startsWith('backup.')))
const disabled = computed(() => busy.value || props.maintenance || backupTasks.value.some(task => ['queued', 'running', 'waiting_user', 'cancelling'].includes(task.state)))
let epoch = 0, disposed = false, key = '', fingerprint = ''
let controller: AbortController | undefined
async function load() {
  const generation = ++epoch
  controller?.abort(); const current = new AbortController(); controller = current
  loading.value = true; error.value = ''
  const timeout = setTimeout(() => current.abort(), 10000)
  try { const result = await api<{ items: Backup[]; limit: number }>('backups', 'GET', undefined, undefined, current.signal); if (generation === epoch) { items.value = result.items; limit.value = result.limit } }
  catch (e) { if (!disposed && generation === epoch) error.value = presentError(e) }
  finally { clearTimeout(timeout); if (generation === epoch) loading.value = false }
}
watch(backupTasks, (next, previous) => {
  for (const task of next) {
    if (!previous.some(item => item.taskId === task.taskId && ['queued', 'running', 'cancelling'].includes(item.state))) continue
    if (task.state === 'succeeded') { notify(task.kind === 'backup.restore' ? '配置恢复完成' : '备份已保存'); load(); emit('changed') }
    else if (['failed', 'partial', 'interrupted'].includes(task.state)) reportError(task.error || '备份操作失败')
  }
})
onMounted(load)
onUnmounted(() => { disposed = true; epoch++; controller?.abort() })
async function submit(path: string, method = 'POST', body?: unknown) {
  if (disabled.value) return
  busy.value = true; error.value = ''
  const next = JSON.stringify([path, method, body instanceof FormData ? [upload.value?.name, upload.value?.size, upload.value?.lastModified] : body])
  if (!key || fingerprint !== next) { key = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join(''); fingerprint = next }
  try {
    const result = await api<Task>(path, method, body, key)
    key = ''; action.value = ''; selected.value = undefined; local.value = undefined; upload.value = undefined; if (input.value) input.value.value = ''
    if (method === 'DELETE') { notify('备份已删除'); await load() }
    else { notify('备份任务已提交'); emit('changed', result); if (result.state === 'succeeded') { await load(); emit('changed') } }
  } catch (e) { error.value = presentError(e) }
  finally { busy.value = false }
}
function selectUpload(event: Event) {
  const file = (event.target as HTMLInputElement).files?.[0]
  if (!file) return
  if (file.size > 32 * 1024 * 1024 || !file.name.toLowerCase().endsWith('.zip')) { error.value = '请选择不超过 32 MiB 的 ZIP 备份'; return }
  upload.value = file; error.value = ''; action.value = uploadMode.value === 'restore' ? 'restore-upload' : 'upload'
}
function chooseUpload(mode: 'save' | 'restore') { uploadMode.value = mode; if (input.value) input.value.value = ''; input.value?.click() }
function selectLocal(file: { name: string; path: string }) { picker.value = false; local.value = file; error.value = ''; action.value = 'local' }
function confirm() {
  if (action.value === 'delete' && selected.value) return submit(`backups/${selected.value.id}`, 'DELETE')
  if (action.value === 'restore' && selected.value) return submit(`backups/${selected.value.id}/restore`, 'POST', { confirm: true })
  if (local.value) return submit('backups/import', 'POST', { path: local.value.path, restore: action.value === 'restore-local', confirm: true })
  if (upload.value) { const form = new FormData(); form.append('file', upload.value); return submit(`backups/upload${action.value === 'restore-upload' ? '?restore=true&confirm=true' : ''}`, 'POST', form) }
}
const restoring = computed(() => action.value.startsWith('restore'))
const dialogTitle = computed(() => action.value === 'delete' ? '删除备份' : restoring.value ? '恢复配置' : '保存备份')
function size(value: number) { return value < 1024 * 1024 ? `${(value / 1024).toFixed(1)} KiB` : `${(value / 1024 / 1024).toFixed(1)} MiB` }
</script>
<template>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>配置备份</h2><span class="badge interrupted">{{ items.length }} / {{ limit }}</span></div>
    <div class="form-actions"><button class="primary" :disabled="disabled || items.length >= limit" @click="submit('backups')"><Archive :size="18"/>创建备份</button><button :disabled="disabled || items.length >= limit" @click="chooseUpload('save')"><FileUp :size="18"/>上传压缩包</button><button :disabled="disabled || !canRestore" @click="chooseUpload('restore')"><RotateCcw :size="18"/>上传并恢复</button><button :disabled="disabled" @click="picker = true"><FolderOpen :size="18"/>选择本地备份</button><input ref="input" hidden type="file" accept=".zip,application/zip" @change="selectUpload"/></div>
    <p v-if="items.length >= limit" class="notice">已保留 {{ limit }} 份备份，请删除一份后再创建或上传。</p>
    <p v-if="!canRestore" class="notice">本机隧道正在运行或已启用自启，配置恢复暂不可用。</p>
    <ErrorNotice v-if="error && !action" :error="error"/>
  </div></section>
  <section class="section"><div class="tool-frame">
    <div class="section-title"><h2>备份列表</h2><button class="icon-button quiet" title="刷新备份列表" :disabled="loading" @click="load"><RefreshCw :size="18"/></button></div>
    <p v-if="loading && !items.length" class="empty">正在读取备份</p><p v-else-if="!items.length" class="empty">暂无备份</p>
    <div v-else class="backup-list"><article v-for="item in items" :key="item.id" class="backup-row"><div class="backup-info"><strong>{{ item.name }}</strong><span class="meta">{{ new Date(item.createdAt).toLocaleString() }} · {{ size(item.size) }}</span></div><div class="row"><a class="icon-button quiet action-link" :href="`/api/backups/${item.id}/download`" :download="item.name" title="下载压缩包"><Download :size="18"/></a><button class="icon-button quiet" title="恢复此备份" :disabled="disabled || !canRestore" @click="selected = item; action = 'restore'; error = ''"><RotateCcw :size="18"/></button><button class="icon-button quiet danger" title="删除此备份" :disabled="disabled" @click="selected = item; action = 'delete'; error = ''"><Trash2 :size="18"/></button></div></article></div>
  </div></section>
  <section class="section"><div class="tool-frame"><h2>备份任务</h2><TaskList :tasks="backupTasks" :all-tasks="tasks" @changed="emit('changed', $event)"/></div></section>
  <BackupFilePicker v-if="picker" :initial="dataDir" @close="picker = false" @selected="selectLocal"/>
  <EditorDialog v-if="action" :title="dialogTitle" :busy="busy" @close="action = ''; error = ''">
    <p class="mono backup-filename">{{ selected?.name || upload?.name || local?.name }}</p>
    <template v-if="restoring"><p class="notice">恢复会替换面板设置与本机隧道配置。管理 Token、监听地址和运行环境保留，恢复后的隧道保持停止并关闭自启。</p><p v-if="!canRestore" class="error">请先停止全部本机隧道并关闭其自动启动。</p></template>
    <p v-if="action === 'delete'" class="notice">删除后无法从此列表恢复。已下载的压缩包不受影响。</p>
    <ErrorNotice :error="error"/>
    <div class="form-actions"><button :class="action === 'delete' ? 'danger' : 'primary'" :disabled="disabled || (restoring && !canRestore) || (!restoring && action !== 'delete' && items.length >= limit)" @click="confirm"><Trash2 v-if="action === 'delete'" :size="18"/><RotateCcw v-else-if="restoring" :size="18"/><Archive v-else :size="18"/>{{ action === 'delete' ? '确认删除' : restoring ? '确认恢复' : '保存备份' }}</button><button v-if="action === 'local'" :disabled="disabled || !canRestore" @click="action = 'restore-local'"><RotateCcw :size="18"/>恢复此压缩包</button></div>
  </EditorDialog>
</template>
