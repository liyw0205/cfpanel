<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Check, ChevronDown, Clock, Gauge, RefreshCw } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import type { SourceTest } from '../types'
import EditorDialog from './EditorDialog.vue'
import ErrorNotice from './ErrorNotice.vue'
import { rememberDownloadSource, savedDownloadSource } from '../downloadSource'

type Source = { id: string; name: string }
type Release = { tag_name: string; html_url?: string; body?: string; published_at?: string }
const props = defineProps<{ target: 'cloudflared' | 'panel'; version: string; source: string; sources: Source[]; latestLabel: string; disabled?: boolean; initialReleases?: Release[] }>()
const emit = defineEmits<{ 'update:version': [value: string]; 'update:source': [value: string]; releases: [items: Release[]] }>()
const windowMode = ref(''), releases = ref<Release[]>([]), loading = ref(false), error = ref('')
watch(() => props.initialReleases, items => { if (items) releases.value = items }, { immediate: true })
const results = ref<Record<string, SourceTest>>({}), pending = ref<string[]>([])
const sortedSources = computed(() => [...props.sources].sort((a, b) => {
  const score = (id: string) => results.value[id]?.ok ? results.value[id]!.latencyMs : Number.POSITIVE_INFINITY
  return score(a.id) - score(b.id)
}))
let epoch = 0, disposed = false
const controllers = new Set<AbortController>()
watch(() => props.sources, items => {
  if (items.length) emit('update:source', savedDownloadSource(props.target, items.map(item => item.id)))
}, { immediate: true })
function cancel() { epoch++; controllers.forEach(controller => controller.abort()); controllers.clear(); pending.value = []; loading.value = false }
watch(() => props.version, () => { cancel(); results.value = {} })
watch(() => props.disabled, value => { if (value) close() })
onUnmounted(() => { disposed = true; cancel() })
function close() { cancel(); windowMode.value = ''; error.value = '' }
async function request<T>(path: string, method = 'GET', body?: unknown): Promise<T> {
  const controller = new AbortController(), timeout = setTimeout(() => controller.abort(), 35000)
  controllers.add(controller)
  try { return await api<T>(path, method, body, undefined, controller.signal) }
  finally { clearTimeout(timeout); controllers.delete(controller) }
}
async function loadReleases() {
  const generation = ++epoch
  loading.value = true; error.value = ''
  try {
    const response = await request<{ items: Release[] }>(props.target === 'panel' ? 'panel-update/releases' : 'cloudflared/releases')
    if (generation !== epoch || disposed) return
    releases.value = response.items; emit('releases', response.items)
  } catch (e) { if (generation === epoch && !disposed) error.value = presentError(e) }
  finally { if (generation === epoch) loading.value = false }
}
function open(mode: string) { windowMode.value = mode; error.value = ''; if (mode === 'version' && !releases.value.length) loadReleases() }
async function measure(ids: string[]) {
  if (pending.value.length) return
  const generation = ++epoch, version = props.version, queue = [...ids]
  pending.value = ids; error.value = ''
  ids.forEach(id => { delete results.value[id] })
  async function worker() {
    while (queue.length && generation === epoch && !disposed) {
      const id = queue.shift()!
      try {
        const result = await request<SourceTest>(props.target === 'panel' ? 'panel-update/sources/test' : 'update/sources/test', 'POST', { source: id, version, ...(props.target === 'cloudflared' ? { target: 'cloudflared' } : {}) })
        if (generation === epoch && !disposed) results.value[id] = result
      } catch (e) { if (generation === epoch && !disposed) results.value[id] = { id, ok: false, bytes: 0, latencyMs: 0, error: presentError(e) } }
      finally { if (generation === epoch) pending.value = pending.value.filter(item => item !== id) }
    }
  }
  await Promise.all(Array.from({ length: Math.min(3, queue.length) }, worker))
}
function chooseVersion(value: string) { emit('update:version', value); close() }
function chooseSource(value: string) { rememberDownloadSource(props.target, value, props.sources.map(item => item.id)); emit('update:source', value); close() }
</script>

<template>
  <div class="download-choices">
    <div><span class="meta">版本</span><button class="choice-trigger" :disabled="disabled" @click="open('version')"><span>{{ version || latestLabel }}</span><ChevronDown :size="18"/></button></div>
    <div><span class="meta">下载源</span><button class="choice-trigger" :disabled="disabled" @click="open('source')"><span>{{ sources.find(item => item.id === source)?.name || 'GitHub 直连' }}</span><ChevronDown :size="18"/></button></div>
  </div>
  <EditorDialog v-if="windowMode === 'version'" title="选择版本" @close="close">
    <div class="section-title"><span class="meta">{{ target === 'panel' ? 'CFPanel' : 'cloudflared' }}</span><button class="icon-button quiet" title="刷新版本列表" :disabled="loading" @click="loadReleases"><RefreshCw :size="18"/></button></div>
    <ErrorNotice :error="error"/>
    <div class="choice-list" :aria-busy="loading">
      <button class="choice-row quiet" @click="chooseVersion('')"><Check v-if="!version" :size="18"/><span>{{ latestLabel }}</span></button>
      <p v-if="loading" class="empty">正在获取版本</p>
      <button v-for="release in releases" :key="release.tag_name" class="choice-row quiet" @click="chooseVersion(release.tag_name)"><Check v-if="version === release.tag_name" :size="18"/><span>{{ release.tag_name }}</span><time v-if="release.published_at" class="meta">{{ new Date(release.published_at).toLocaleDateString() }}</time></button>
    </div>
  </EditorDialog>
  <EditorDialog v-if="windowMode === 'source'" title="选择下载源" @close="close">
    <div class="section-title"><span class="meta">{{ version || latestLabel }}</span><button :disabled="!!pending.length || !sources.length" @click="measure(sources.map(item => item.id))"><Gauge :size="18"/>批量测速</button></div>
    <ErrorNotice :error="error"/>
    <div class="source-list" aria-live="polite">
      <div v-for="item in sortedSources" :key="item.id" class="source-row">
        <button class="quiet source-select" @click="chooseSource(item.id)"><Check v-if="source === item.id" :size="18"/><span>{{ item.name }}</span></button>
        <span class="source-latency meta" :class="{ error: results[item.id] && !results[item.id]?.ok }"><Clock v-if="pending.includes(item.id)" :size="14"/>{{ pending.includes(item.id) ? '测速中' : results[item.id]?.ok ? `${results[item.id]!.latencyMs} ms` : results[item.id] ? '不可达' : '未测速' }}</span>
        <button class="icon-button quiet" :disabled="!!pending.length" :title="`测速 ${item.name}`" @click="measure([item.id])"><Gauge :size="18"/></button>
        <div v-if="results[item.id]?.error" class="source-error"><ErrorNotice :error="results[item.id]!.error"/></div>
      </div>
    </div>
  </EditorDialog>
</template>
