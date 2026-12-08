<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { RefreshCw } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import type { WorkerHistoryEntry } from '../appTypes'
import EditorDialog from './EditorDialog.vue'
import WorkerHistoryPane from './WorkerHistoryPane.vue'

const props = defineProps<{ accountId: string; maintenance?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const items = ref<{ name: string; count: number; latest: WorkerHistoryEntry }[]>([])
const selected = ref(''), loading = ref(false), detailBusy = ref(false), failed = ref(false)
const busy = computed(() => loading.value || detailBusy.value || !!props.maintenance)
const controller = new AbortController()
let disposed = false
async function load() {
  if (busy.value) return
  loading.value = true; failed.value = false
  try {
    const result = await api<{ items: typeof items.value }>(`apps/accounts/${encodeURIComponent(props.accountId)}/worker-history`, 'GET', undefined, undefined, controller.signal)
    if (!disposed) {
      items.value = result.items
      if (!items.value.some(item => item.name === selected.value)) selected.value = items.value[0]?.name || ''
    }
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { loading.value = false }
}
onMounted(load)
onUnmounted(() => { disposed = true; controller.abort() })
</script>

<template>
  <EditorDialog title="Worker 历史快照" :busy="busy" wide @close="emit('close')">
    <div class="worker-detail-toolbar"><label>Worker<select v-model="selected" :disabled="busy" aria-label="历史 Worker"><option v-for="item in items" :key="item.name" :value="item.name">{{ item.name }} ({{ item.count }})</option></select></label><button class="icon-button quiet" aria-label="刷新快照列表" title="刷新快照列表" :disabled="busy" @click="load"><RefreshCw :size="18"/></button></div>
    <p v-if="loading" class="meta" role="status">正在读取快照列表</p>
    <p v-else-if="failed" class="meta">本次读取未完成，可重试刷新；详情见日志。</p>
    <p v-else-if="!items.length" class="meta">此账号暂无 Worker 快照。</p>
    <WorkerHistoryPane v-if="selected" :key="selected" :account-id="accountId" :worker-name="selected" :can-edit="false" :maintenance="maintenance" @busy="detailBusy = $event"/>
  </EditorDialog>
</template>
