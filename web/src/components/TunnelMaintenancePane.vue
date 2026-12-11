<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Download, FileUp, History, RefreshCw, RotateCcw, Save } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import type { Task, TunnelView } from '../types'
import ErrorNotice from './ErrorNotice.vue'

type Change = { field: string; before: unknown; after: unknown }
type Snapshot = { id: string; revision: number; createdAt: string; reason: string; configuration: unknown }
type Preview = { revision: number; changes: Change[]; archiveHash?: string; hasCredentials?: boolean }
const props = defineProps<{ item: TunnelView; tasks: Task[]; disabled: boolean; submit: (path: string, method?: string, body?: unknown) => Promise<Task | undefined> }>()
const items = ref<Snapshot[]>([]), loading = ref(false), error = ref(''), snapshotId = ref(''), preview = ref<Preview>(), file = ref<File>(), previewTaskId = ref('')
const includeCredentials = ref(false), restoreConfig = ref(true), restoreCredentials = ref(false)
const previewTask = computed(() => props.tasks.find(task => task.taskId === previewTaskId.value && task.targetId === props.item.id))
const archivePreview = computed(() => previewTask.value?.state === 'succeeded' ? previewTask.value.result as Preview | undefined : undefined)
const stale = computed(() => (preview.value?.revision ?? archivePreview.value?.revision) !== props.item.revision)
const exportURL = computed(() => `/api/tunnels/${props.item.id}/archive?revision=${props.item.revision}&includeCredentials=${includeCredentials.value}`)
let request = 0
onUnmounted(() => { request++ })
function value(v: unknown) { return v === undefined || v === null ? '-' : JSON.stringify(v, null, 2) }
async function load() {
  const ticket = ++request, id = props.item.id
  loading.value = true; error.value = ''
  try { const result = await api<{ items: Snapshot[] }>(`tunnels/${id}/history`); if (ticket === request) items.value = result.items }
  catch (e) { if (ticket === request) error.value = presentError(e) }
  finally { if (ticket === request) loading.value = false }
}
watch(() => props.item.revision, () => { preview.value = undefined; snapshotId.value = ''; load() }, { immediate: true })
watch(() => props.item.configSource, source => { if (source === 'cloudflare') restoreConfig.value = false }, { immediate: true })
watch(() => props.tasks.filter(task => task.targetId === props.item.id && task.kind.startsWith('tunnel.history.') && !['queued', 'running', 'cancelling', 'waiting_user'].includes(task.state)).map(task => `${task.taskId}:${task.state}`).join(','), () => load())
async function compare(item: Snapshot) {
  const ticket = ++request
  loading.value = true; error.value = ''; preview.value = undefined; snapshotId.value = item.id
  try { const result = await api<Preview>(`tunnels/${props.item.id}/history/${item.id}?revision=${props.item.revision}`); if (ticket === request) preview.value = result }
  catch (e) { if (ticket === request) error.value = presentError(e) }
  finally { if (ticket === request) loading.value = false }
}
async function rollback() {
  if (!preview.value || stale.value || !window.confirm('确认回滚到所选配置？当前配置将保留到历史，凭据和云端资源不变。')) return
  await props.submit(`tunnels/${props.item.id}/history/${snapshotId.value}/rollback`, 'POST', { revision: preview.value.revision, confirm: true })
}
function choose(event: Event) { file.value = (event.target as HTMLInputElement).files?.[0]; previewTaskId.value = ''; restoreConfig.value = props.item.configSource !== 'cloudflare'; restoreCredentials.value = false }
async function inspectArchive() {
  if (!file.value) return
  if (file.value.size > 524288) { error.value = '隧道 ZIP 不能超过 512 KiB'; return }
  const body = new FormData(); body.append('file', file.value)
  const task = await props.submit(`tunnels/${props.item.id}/archive/preview?revision=${props.item.revision}`, 'POST', body)
  if (task) previewTaskId.value = task.taskId
}
async function restore() {
  const result = archivePreview.value
  if (!file.value || !result || result.revision !== props.item.revision || (!restoreConfig.value && !restoreCredentials.value) || !window.confirm('确认恢复选中的本机隧道配置或凭据？不会修改云端资源。')) return
  const body = new FormData(); body.append('file', file.value)
  const query = new URLSearchParams({ revision: String(result.revision), archiveHash: result.archiveHash || '', configuration: String(restoreConfig.value), credentials: String(restoreCredentials.value), confirm: 'true' })
  await props.submit(`tunnels/${props.item.id}/archive/restore?${query}`, 'POST', body)
}
</script>

<template>
  <div class="form-stack">
    <div class="section-title"><h3>配置历史</h3><div class="row"><button type="button" class="icon-button quiet" title="刷新历史" aria-label="刷新历史" :disabled="loading || disabled" @click="load"><RefreshCw :size="18"/></button><button type="button" :disabled="disabled || item.configSource === 'cloudflare'" @click="submit(`tunnels/${item.id}/history`, 'POST', { revision: item.revision })"><Save :size="18"/>保存快照</button></div></div>
    <p v-if="!items.length" class="empty">暂无配置历史</p>
    <div v-else class="table-scroll"><table class="configuration-history-table"><thead><tr><th>时间</th><th>版本</th><th>操作</th></tr></thead><tbody><tr v-for="entry in items" :key="entry.id"><td>{{ new Date(entry.createdAt).toLocaleString() }}</td><td>{{ entry.revision }}</td><td><button type="button" :disabled="loading || disabled" @click="compare(entry)"><History :size="16"/>比较</button></td></tr></tbody></table></div>
    <div v-if="preview" class="form-stack"><p v-if="!preview.changes.length" class="meta">与当前配置相同</p><details v-for="change in preview.changes" :key="change.field" class="ingress-import"><summary>{{ change.field }}</summary><div class="history-diff"><pre>{{ value(change.before) }}</pre><pre>{{ value(change.after) }}</pre></div></details><button type="button" :disabled="disabled || stale || !preview.changes.length || item.configSource === 'cloudflare'" @click="rollback"><RotateCcw :size="18"/>回滚到此配置</button></div>
    <div class="section-title"><h3>独立导出与恢复</h3></div>
    <label class="check-label"><input v-model="includeCredentials" type="checkbox"/>导出包含隧道凭据</label>
    <div class="form-actions"><a class="button" :href="exportURL" download><Download :size="18"/>导出隧道 ZIP</a></div>
    <label>隧道 ZIP<input type="file" accept=".zip,application/zip" :disabled="disabled" @change="choose"/></label><button type="button" :disabled="disabled || !file" @click="inspectArchive"><FileUp :size="18"/>预览恢复</button>
    <p v-if="previewTask && ['queued', 'running'].includes(previewTask.state)" class="meta">正在读取压缩包</p>
    <div v-if="archivePreview" class="form-stack"><details v-for="change in archivePreview.changes" :key="change.field" class="ingress-import"><summary>{{ change.field }}</summary><div class="history-diff"><pre>{{ value(change.before) }}</pre><pre>{{ value(change.after) }}</pre></div></details><label v-if="item.configSource !== 'cloudflare'" class="check-label"><input v-model="restoreConfig" type="checkbox"/>恢复配置</label><label v-if="archivePreview.hasCredentials" class="check-label"><input v-model="restoreCredentials" type="checkbox"/>恢复凭据（需停止隧道）</label><p v-if="archivePreview.revision !== item.revision" class="notice">当前配置已变化，请重新预览</p><button type="button" :disabled="disabled || archivePreview.revision !== item.revision || (!restoreConfig && !restoreCredentials) || (restoreCredentials && !['stopped', 'failed'].includes(item.localRuntimeState))" @click="restore"><RotateCcw :size="18"/>恢复所选内容</button></div>
    <ErrorNotice v-if="error" :error="error"/>
  </div>
</template>
