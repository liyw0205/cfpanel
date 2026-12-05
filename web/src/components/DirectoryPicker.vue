<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { ArrowUp, ChevronRight, Folder, FolderCheck, RefreshCw, Search } from '@lucide/vue'
import { api } from '../api'
import EditorDialog from './EditorDialog.vue'

type Entry = { name: string; path: string }
type Listing = { path: string; parent: string; roots: Entry[]; items: Entry[]; truncated: boolean }
const props = defineProps<{ initial?: string }>()
const emit = defineEmits<{ close: []; selected: [path: string] }>()
const listing = ref<Listing>(), path = ref(''), query = ref(''), busy = ref(false), error = ref('')
const visible = computed(() => listing.value?.items.filter(item => item.name.toLowerCase().includes(query.value.toLowerCase())) || [])
let request = 0
async function browse(directory = '') {
  const current = ++request
  busy.value = true; error.value = ''
  try {
    const result = await api<Listing>(`migration/directories${directory ? `?path=${encodeURIComponent(directory)}` : ''}`)
    if (current !== request) return
    listing.value = result; path.value = result.path; query.value = ''
  } catch (e) { if (current === request) error.value = e instanceof Error ? e.message : String(e) }
  finally { if (current === request) busy.value = false }
}
onMounted(() => browse(props.initial))
onUnmounted(() => { request++ })
</script>

<template>
  <EditorDialog title="选择后端目录" :wide="true" @close="emit('close')">
    <form class="directory-path" @submit.prevent="browse(path)">
      <button class="icon-button quiet" type="button" title="上级目录" :disabled="busy || !listing?.parent" @click="browse(listing?.parent)"><ArrowUp :size="18"/></button>
      <input v-model="path" aria-label="后端目录路径" spellcheck="false" autocomplete="off"/>
      <button class="icon-button quiet" title="打开目录" :disabled="busy"><ChevronRight :size="18"/></button>
    </form>
    <div class="directory-tools">
      <select aria-label="快捷目录" :disabled="busy" value="" @change="browse(($event.target as HTMLSelectElement).value)"><option value="" disabled>快捷目录</option><option v-for="root in listing?.roots" :key="root.path" :value="root.path">{{ root.name }}</option></select>
      <label class="search-input"><Search :size="17"/><input v-model="query" aria-label="筛选子目录" placeholder="筛选目录"/></label>
      <button class="icon-button quiet" title="刷新目录" :disabled="busy || !listing" @click="browse(listing?.path)"><RefreshCw :size="18"/></button>
    </div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div class="directory-list" :aria-busy="busy">
      <p v-if="busy" class="empty">正在读取目录</p>
      <template v-else><button v-for="item in visible" :key="item.path" class="directory-row quiet" @click="browse(item.path)"><Folder :size="18"/><span>{{ item.name }}</span><ChevronRight :size="17"/></button><p v-if="!visible.length" class="empty">{{ query ? '无匹配目录' : '无子目录' }}</p></template>
    </div>
    <p v-if="listing?.truncated" class="notice">目录项过多，仅显示部分结果</p>
    <p class="meta mono directory-current">{{ listing?.path }}</p>
    <div class="form-actions"><button class="primary" :disabled="busy || !listing || !!error" @click="emit('selected', listing!.path)"><FolderCheck :size="18"/>选择此目录</button></div>
  </EditorDialog>
</template>
