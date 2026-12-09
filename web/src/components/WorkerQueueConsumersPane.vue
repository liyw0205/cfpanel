<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { Eye, RefreshCw } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import type { Queue, QueuesSnapshot } from '../queueTypes'
import type { SourceBuildQueueConsumer } from '../sourceBuildTypes'

const props = defineProps<{ accountId: string; workerName: string; source?: SourceBuildQueueConsumer[]; disabled?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; select: [queue: Queue, source?: SourceBuildQueueConsumer] }>()
const queues = ref<Queue[]>([]), loading = ref(false), loaded = ref(false), checkedAt = ref('')
const rows = computed(() => {
  const names = new Set(props.source?.map(item => item.queueName) || [])
  for (const queue of queues.value) if (queue.consumers?.some(item => item.type === 'worker' && item.script_name === props.workerName)) names.add(queue.queue_name)
  return [...names].map(name => ({ name, source: props.source?.find(item => item.queueName === name), matches: queues.value.filter(queue => queue.queue_name === name) }))
})
const lifetime = new AbortController()
let disposed = false
async function load() {
  if (loading.value) return
  loading.value = true; emit('busy', true)
  const controller = new AbortController(), stop = () => controller.abort(), timeout = setTimeout(stop, 65000)
  lifetime.signal.addEventListener('abort', stop, { once: true })
  try {
    const result = await api<QueuesSnapshot>(`apps/accounts/${encodeURIComponent(props.accountId)}/queues?provider=workers`, 'GET', undefined, undefined, controller.signal)
    if (!disposed) { queues.value = result.items; checkedAt.value = result.checkedAt; loaded.value = true }
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { clearTimeout(timeout); lifetime.signal.removeEventListener('abort', stop); loading.value = false; emit('busy', false) }
}
onMounted(load)
onUnmounted(() => { disposed = true; lifetime.abort(); emit('busy', false) })
</script>

<template>
  <section class="form-stack">
    <div class="section-title"><h3 class="subsection-title">队列消费者</h3><button type="button" class="icon-button quiet" title="刷新 Worker 消费队列" aria-label="刷新 Worker 消费队列" :disabled="loading || disabled" @click="load"><RefreshCw :size="18"/></button></div>
    <p v-if="loading" class="meta" role="status">正在读取当前账号队列</p>
    <p v-if="checkedAt" class="meta">读取时间：{{ new Date(checkedAt).toLocaleString() }}</p>
    <div class="table-scroll"><table class="application-table"><thead><tr><th>队列</th><th>源码配置</th><th>状态</th><th>操作</th></tr></thead><tbody>
      <tr v-for="row in rows" :key="row.name"><td class="mono">{{ row.name }}</td><td>{{ row.source ? '最近源码部署草稿' : '无' }}<div v-if="row.source?.deadLetterQueue" class="meta">死信：{{ row.source.deadLetterQueue }}</div></td><td>{{ !loaded ? '尚未读取' : row.matches.length === 1 ? '已找到' : row.matches.length ? '名称不唯一' : '未找到' }}</td><td><button type="button" class="icon-button quiet" :title="`管理 ${row.name} 消费者`" :aria-label="`管理队列 ${row.name} 消费者`" :disabled="loading || disabled || row.matches.length !== 1" @click="emit('select', row.matches[0]!, row.source)"><Eye :size="18"/></button></td></tr>
      <tr v-if="!rows.length && !loading"><td colspan="4" class="meta">{{ loaded ? '暂无已返回的消费队列或源码配置' : '队列列表尚未同步' }}</td></tr>
    </tbody></table></div>
  </section>
</template>
