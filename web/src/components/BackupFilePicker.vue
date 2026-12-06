<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { ArrowUp, ChevronRight, FileArchive, Folder, RefreshCw } from '@lucide/vue'
import { api } from '../api'
import { presentError } from '../errors'
import EditorDialog from './EditorDialog.vue'
import ErrorNotice from './ErrorNotice.vue'
type Entry = { name: string; path: string }
type Listing = { path: string; parent: string; roots: Entry[]; items: Entry[]; files: Entry[]; truncated: boolean }
const props = defineProps<{ initial?: string }>()
const emit = defineEmits<{ close: []; selected: [file: Entry] }>()
const listing = ref<Listing>(), path = ref(''), busy = ref(false), error = ref('')
let epoch = 0
let controller: AbortController | undefined
async function browse(directory = '') {
  const generation = ++epoch
  controller?.abort(); const current = new AbortController(); controller = current
  busy.value = true; error.value = ''
  const timeout = setTimeout(() => current.abort(), 10000)
  try {
    const result = await api<Listing>(`backups/browse${directory ? `?path=${encodeURIComponent(directory)}` : ''}`, 'GET', undefined, undefined, current.signal)
    if (generation === epoch) { listing.value = result; path.value = result.path }
  } catch (e) { if (generation === epoch) error.value = presentError(e) }
  finally { clearTimeout(timeout); if (generation === epoch) busy.value = false }
}
onMounted(() => browse(props.initial))
onUnmounted(() => { epoch++; controller?.abort() })
</script>
<template>
  <EditorDialog title="选择本地备份压缩包" wide @close="emit('close')">
    <form class="directory-path" @submit.prevent="browse(path)"><button type="button" class="icon-button quiet" title="上级目录" :disabled="busy || !listing?.parent" @click="browse(listing?.parent)"><ArrowUp :size="18"/></button><input v-model="path" aria-label="本地备份目录"/><button class="icon-button quiet" title="打开目录" :disabled="busy"><ChevronRight :size="18"/></button></form>
    <div class="section-title"><select aria-label="快捷目录" :disabled="busy" value="" @change="browse(($event.target as HTMLSelectElement).value)"><option value="" disabled>快捷目录</option><option v-for="root in listing?.roots" :key="root.path" :value="root.path">{{ root.name }}</option></select><button class="icon-button quiet" title="刷新目录" :disabled="busy" @click="browse(listing?.path)"><RefreshCw :size="18"/></button></div>
    <ErrorNotice :error="error"/>
    <div class="directory-list">
      <p v-if="busy" class="empty">正在读取目录</p>
      <template v-else><button v-for="item in listing?.items" :key="item.path" class="directory-row quiet" @click="browse(item.path)"><Folder :size="18"/><span>{{ item.name }}</span><ChevronRight :size="18"/></button><button v-for="item in listing?.files" :key="item.path" class="directory-row quiet" @click="emit('selected', item)"><FileArchive :size="18"/><span>{{ item.name }}</span></button><p v-if="!listing?.items.length && !listing?.files.length" class="empty">暂无目录或 ZIP 文件</p></template>
    </div>
    <p v-if="listing?.truncated" class="notice">目录内容过多，仅显示部分结果</p>
  </EditorDialog>
</template>
