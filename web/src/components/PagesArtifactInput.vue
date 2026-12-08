<script setup lang="ts">
import { computed, defineAsyncComponent, ref } from 'vue'
import { FileArchive, FilePlus, FolderOpen, Hammer, X } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import { encodeBytes, moduleSize } from '../workerBundle.mjs'
import { maxPagesSize, maxPagesFiles, pagesFileKind, validatePagesFiles } from '../pagesArtifact.mjs'
import { validateWorkerAssetFiles } from '../workerAssets.mjs'
import type { PagesArtifact } from '../appTypes'
import type { Task } from '../types'
import type { GitHubSelection, SourceBuildReceipt } from '../sourceBuildTypes'
const SourceBuildDialog = defineAsyncComponent(() => import('./SourceBuildDialog.vue'))

const props = defineProps<{ modelValue: PagesArtifact; disabled?: boolean; kind?: 'pages' | 'workers'; tasks?: Task[]; initialGitHub?: GitHubSelection }>()
const emit = defineEmits<{ 'update:modelValue': [artifact: PagesArtifact]; busy: [busy: boolean]; changed: [task?: Task, message?: string]; built: [receipt: SourceBuildReceipt]; sourceClosed: [] }>()
const building = ref(!!props.initialGitHub)
const folder = ref<HTMLInputElement>(), archive = ref<HTMLInputElement>(), files = ref<HTMLInputElement>()
const root = ref(''), error = ref(''), loading = ref(false)
const blocked = computed(() => props.disabled || loading.value)
const total = computed(() => props.modelValue.files.reduce((sum, file) => sum + moduleSize(file.content), 0))
function publish(artifact: PagesArtifact) {
  const invalid = props.kind === 'workers' ? validateWorkerAssetFiles(artifact.files) : validatePagesFiles(artifact.files)
  if (invalid) throw new Error(invalid)
  emit('update:modelValue', artifact)
}
async function readFiles(event: Event, directory = false) {
  const input = event.target as HTMLInputElement, chosen = Array.from(input.files || [])
  input.value = ''
  if (!chosen.length) return
  loading.value = true; emit('busy', true); error.value = ''
  try {
    if (chosen.length > maxPagesFiles || chosen.reduce((sum, file) => sum + file.size, 0) > maxPagesSize || chosen.some(file => file.size > 25 * 1024 * 1024)) throw new Error('最多 20,000 个文件，单文件 25 MiB，合计 64 MiB')
    const result: PagesArtifact = { files: [] }
    for (const file of chosen) result.files.push({ name: directory ? file.webkitRelativePath.split('/').slice(1).join('/') : file.name, content: encodeBytes(new Uint8Array(await file.arrayBuffer())) })
    publish(result)
  } catch (cause) { error.value = presentError(cause) }
  finally { loading.value = false; emit('busy', false) }
}
async function readArchive(event: Event) {
  const input = event.target as HTMLInputElement, chosen = input.files?.[0]
  input.value = ''
  if (!chosen) return
  error.value = ''; loading.value = true; emit('busy', true)
  try {
    if (chosen.size > maxPagesSize) throw new Error('ZIP 不能超过 64 MiB')
    const body = new FormData(); body.append('file', chosen)
    publish(await api<PagesArtifact>(`apps/${props.kind === 'workers' ? 'worker-assets' : 'pages-artifact'}/preview?root=${encodeURIComponent(root.value.trim())}`, 'POST', body))
  } catch (cause) { error.value = presentError(cause) }
  finally { loading.value = false; emit('busy', false) }
}
</script>

<template>
  <div class="form-stack">
    <div class="form-actions">
      <input ref="folder" type="file" webkitdirectory multiple hidden @change="readFiles($event, true)"/>
      <input ref="files" type="file" multiple hidden @change="readFiles($event)"/>
      <input ref="archive" type="file" accept=".zip,application/zip" hidden @change="readArchive"/>
      <button type="button" class="quiet" :disabled="blocked" @click="folder?.click()"><FolderOpen :size="17"/>产物目录</button>
      <button type="button" class="quiet" :disabled="blocked" @click="files?.click()"><FilePlus :size="17"/>产物文件</button>
      <button type="button" class="quiet" :disabled="blocked" @click="archive?.click()"><FileArchive :size="17"/>产物 ZIP</button>
      <button v-if="kind !== 'workers'" type="button" class="quiet" :disabled="blocked" @click="building = true"><Hammer :size="17"/>源码构建</button>
      <button type="button" class="icon-button quiet" title="清空产物" aria-label="清空产物" :disabled="blocked || !modelValue.files.length" @click="emit('update:modelValue', { files: [] }); error = ''"><X :size="18"/></button>
    </div>
    <label>ZIP 内产物根目录<input v-model="root" :disabled="blocked" placeholder="留空使用 ZIP 根目录" autocomplete="off" spellcheck="false"/></label>
    <p v-if="loading" class="meta" role="status">正在读取产物</p>
    <p v-else class="meta">{{ modelValue.files.length.toLocaleString() }} 个文件 · {{ total.toLocaleString() }} B</p>
    <div v-if="modelValue.files.length" class="table-scroll pages-file-list"><table><colgroup><col/><col class="pages-kind-column"/><col class="pages-size-column"/></colgroup><thead><tr><th>路径</th><th>类型</th><th>大小</th></tr></thead><tbody><tr v-for="file in modelValue.files.slice(0, 30)" :key="file.name"><td class="mono">{{ file.name }}</td><td>{{ pagesFileKind(file.name) }}</td><td>{{ moduleSize(file.content).toLocaleString() }} B</td></tr></tbody></table></div>
    <p v-if="modelValue.files.length > 30" class="meta">另有 {{ modelValue.files.length - 30 }} 个文件</p>
    <p v-if="error" class="notice error-notice" role="alert">{{ error }}</p>
    <SourceBuildDialog v-if="building" target="pages" :initial-git-hub="initialGitHub" :tasks="tasks || []" :disabled="disabled" @close="building = false; emit('sourceClosed')" @busy="emit('busy', $event)" @changed="(task, message) => emit('changed', task, message)" @built="result => { if (result.artifact) { publish(result.artifact); emit('built', result.receipt) } }"/>
  </div>
</template>

<style scoped>
.pages-file-list { max-height: 240px; overflow: auto; }
.pages-file-list table { min-width: 480px; table-layout: fixed; }
.pages-kind-column { width: 112px; }
.pages-size-column { width: 128px; }
.pages-file-list td { overflow-wrap: anywhere; }
.pages-file-list :is(th, td):nth-child(n + 2) { white-space: nowrap; }
</style>
