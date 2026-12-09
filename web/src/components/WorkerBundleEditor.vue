<script setup lang="ts">
import { computed, defineAsyncComponent, ref, watch } from 'vue'
import { FileArchive, FilePlus, FolderOpen, Hammer, Plus, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import type { WorkerBundle, WorkerModule } from '../appTypes'
import type { Task } from '../types'
import type { GitHubSelection, SourceBuildResult } from '../sourceBuildTypes'
const SourceBuildDialog = defineAsyncComponent(() => import('./SourceBuildDialog.vue'))
import { encodeBytes, guessModuleType, maxBundleSize, maxModules, moduleSize, textContent, validateBundle } from '../workerBundle.mjs'

const props = defineProps<{ modelValue: WorkerBundle; disabled?: boolean; tasks?: Task[]; initialGitHub?: GitHubSelection }>()
const emit = defineEmits<{ 'update:modelValue': [value: WorkerBundle]; busy: [value: boolean]; changed: [task?: Task, message?: string]; built: [result: SourceBuildResult, includeServices: boolean, includeQueues: boolean, includeResources: boolean, includeVariables: boolean, includeDurableObjects: boolean] }>()
const building = ref(!!props.initialGitHub)
const files = ref<HTMLInputElement>(), folder = ref<HTMLInputElement>(), archive = ref<HTMLInputElement>()
const loading = ref(false), error = ref(''), selected = ref(props.modelValue.mainModule)
const blocked = computed(() => props.disabled || loading.value)
const total = computed(() => props.modelValue.modules.reduce((size, file) => size + moduleSize(file.content), 0))
const selectedModule = computed(() => props.modelValue.modules.find(module => module.name === selected.value))
const content = computed(() => { try { return selectedModule.value ? textContent(selectedModule.value) : '' } catch { return '' } })
const validation = computed(() => validateBundle(props.modelValue))
const types = [{ value: 'esm', label: 'ES Module' }, { value: 'commonjs', label: 'CommonJS' }, { value: 'wasm', label: 'Wasm' }, { value: 'text', label: '文本' }, { value: 'data', label: '二进制数据' }]
watch(() => props.modelValue, bundle => { if (!bundle.modules.some(file => file.name === selected.value)) selected.value = bundle.mainModule })
function publish(bundle: WorkerBundle) {
  emit('update:modelValue', bundle)
  if (!bundle.modules.some(file => file.name === selected.value)) selected.value = bundle.mainModule
}
function change(index: number, patch: Partial<WorkerModule>) {
  const old = props.modelValue.modules[index]
  if (!old) return
  const module = { ...old, ...patch }
  if (selected.value === old.name) selected.value = module.name
  publish({ mainModule: props.modelValue.mainModule === old.name ? module.name : props.modelValue.mainModule, modules: props.modelValue.modules.map((file, i) => i === index ? module : file) })
}
function edit(event: Event) {
  const index = props.modelValue.modules.findIndex(file => file.name === selected.value)
  change(index, { content: encodeBytes(new TextEncoder().encode((event.target as HTMLTextAreaElement).value)) })
}
async function readFiles(event: Event, directory = false) {
  const input = event.target as HTMLInputElement, chosen = Array.from(input.files || [])
  input.value = ''
  if (!chosen.length) return
  error.value = ''
  loading.value = true; emit('busy', true)
  try {
    const previous = directory ? [] : props.modelValue.modules
    if (chosen.length + previous.length > maxModules || chosen.reduce((size, file) => size + file.size, directory ? 0 : total.value) > maxBundleSize) throw new Error('最多 128 个模块，总大小不能超过 16 MiB')
    const modules = [...previous]
    for (const file of chosen) {
      const name = directory ? file.webkitRelativePath.split('/').slice(1).join('/') : file.name
      if (modules.some(module => module.name === name)) throw new Error(`文件路径重复：${name}`)
      modules.push({ name, type: guessModuleType(name), content: encodeBytes(new Uint8Array(await file.arrayBuffer())) })
    }
    const mainModule = modules.some(file => file.name === props.modelValue.mainModule) ? props.modelValue.mainModule : modules.find(file => file.type === 'esm')?.name || ''
    publish({ mainModule, modules })
  } catch (cause) { error.value = presentError(cause) }
  finally { loading.value = false; emit('busy', false) }
}
async function readArchive(event: Event) {
  const input = event.target as HTMLInputElement, file = input.files?.[0]
  input.value = ''
  if (!file) return
  error.value = ''
  if (file.size > 20 * 1024 * 1024) { error.value = 'ZIP 文件不能超过 20 MiB'; return }
  loading.value = true; emit('busy', true)
  try {
    const data = new FormData(); data.append('file', file)
    publish(await api<WorkerBundle>('apps/worker-bundle/preview', 'POST', data))
  } catch (cause) { error.value = presentError(cause) }
  finally { loading.value = false; emit('busy', false) }
}
function add() {
  let name = 'index.js', i = 1
  while (props.modelValue.modules.some(file => file.name === name)) name = `module-${i++}.js`
  selected.value = name
  publish({ mainModule: props.modelValue.mainModule || name, modules: [...props.modelValue.modules, { name, type: 'esm', content: '' }] })
}
</script>

<template>
  <div class="form-stack worker-bundle-editor">
    <div class="row bundle-tools">
      <input ref="files" type="file" multiple hidden @change="readFiles($event)"/>
      <input ref="folder" type="file" webkitdirectory multiple hidden @change="readFiles($event, true)"/>
      <input ref="archive" type="file" accept=".zip,application/zip" hidden @change="readArchive"/>
      <button type="button" class="quiet" :disabled="blocked" @click="files?.click()"><FilePlus :size="17"/>添加文件</button>
      <button type="button" class="quiet" :disabled="blocked" @click="folder?.click()"><FolderOpen :size="17"/>选择产物目录</button>
      <button type="button" class="quiet" :disabled="blocked" @click="archive?.click()"><FileArchive :size="17"/>选择产物 ZIP</button>
      <button type="button" class="quiet" :disabled="blocked" @click="building = true"><Hammer :size="17"/>源码构建</button>
      <button type="button" class="icon-button quiet" title="新增模块" aria-label="新增模块" :disabled="blocked || modelValue.modules.length >= maxModules" @click="add"><Plus :size="18"/></button>
    </div>
    <label>入口模块<select :value="modelValue.mainModule" :disabled="blocked" @change="publish({ ...modelValue, mainModule: ($event.target as HTMLSelectElement).value })"><option value="">选择入口</option><option v-for="module in modelValue.modules.filter(file => file.type === 'esm')" :key="module.name" :value="module.name">{{ module.name }}</option></select></label>
    <div v-for="(module, index) in modelValue.modules" :key="index" class="bundle-module-row">
      <label>相对路径<input :value="module.name" :disabled="blocked" maxlength="240" autocomplete="off" spellcheck="false" @change="change(index, { name: ($event.target as HTMLInputElement).value })"/></label>
      <label>模块类型<select :value="module.type" :disabled="blocked" @change="change(index, { type: ($event.target as HTMLSelectElement).value })"><option value="">选择类型</option><option v-for="type in types" :key="type.value" :value="type.value">{{ type.label }}</option></select></label>
      <span class="meta bundle-size">{{ moduleSize(module.content).toLocaleString() }} B</span>
      <button type="button" class="icon-button quiet danger" :title="`移除 ${module.name}`" :aria-label="`移除 ${module.name}`" :disabled="blocked" @click="publish({ ...modelValue, modules: modelValue.modules.filter((_, i) => i !== index) })"><Trash2 :size="18"/></button>
    </div>
    <p class="meta">{{ modelValue.modules.length }} 个模块 · {{ total.toLocaleString() }} B / 16 MiB</p>
    <label v-if="modelValue.modules.length">编辑文件<select v-model="selected" :disabled="blocked"><option value="">选择文件</option><option v-for="module in modelValue.modules.filter(file => ['esm', 'commonjs', 'text'].includes(file.type))" :key="module.name" :value="module.name">{{ module.name }}</option></select></label>
    <label v-if="selectedModule && ['esm', 'commonjs', 'text'].includes(selectedModule.type)">{{ selectedModule.name }}<textarea :value="content" :disabled="blocked" rows="12" class="mono worker-source" spellcheck="false" autocomplete="off" @input="edit"></textarea></label>
    <p v-if="error" class="notice error-notice" role="alert">{{ error }}</p>
    <p v-else-if="modelValue.modules.length && validation" class="notice" role="status">{{ validation }}</p>
    <SourceBuildDialog v-if="building" target="workers" :initial-git-hub="initialGitHub" :tasks="tasks || []" :disabled="disabled" @close="building = false" @busy="emit('busy', $event)" @changed="(task, message) => emit('changed', task, message)" @built="(result, includeServices, includeQueues, includeResources, includeVariables, includeDurableObjects) => emit('built', result, includeServices, includeQueues, includeResources, includeVariables, includeDurableObjects)"/>
  </div>
</template>

<style scoped>
.bundle-tools { flex-wrap: wrap; }
.bundle-module-row { display: grid; grid-template-columns: minmax(0, 1.5fr) minmax(0, 1fr) 80px 40px; gap: 12px; align-items: end; }
.bundle-module-row label { min-width: 0; }
.bundle-size { align-self: center; text-align: end; overflow-wrap: anywhere; }
@media (max-width: 600px) { .bundle-module-row { grid-template-columns: minmax(0, 1fr) 40px; } .bundle-module-row label:first-child { grid-column: 1 / -1; } .bundle-size { grid-column: 1; text-align: start; } }
</style>
