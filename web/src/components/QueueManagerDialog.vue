<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { ArrowLeft, Eye, RefreshCw, Search } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import type { Queue, QueuesSnapshot } from '../queueTypes'
import EditorDialog from './EditorDialog.vue'

const props = defineProps<{ accountId: string; provider: 'workers' | 'pages' }>()
const emit = defineEmits<{ close: [] }>()
const items = ref<Queue[]>([]), selected = ref<Queue>(), query = ref(''), loading = ref(false), loaded = ref(false), checkedAt = ref('')
const filtered = computed(() => items.value.filter(item => `${item.queue_name} ${item.queue_id}`.toLowerCase().includes(query.value.trim().toLowerCase())))
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/queues`
const settingsLabels: Record<string, string> = { batch_size: '批量大小', max_concurrency: '最大并发', max_retries: '最大重试', max_wait_time_ms: '最大等待（毫秒）', retry_delay: '重试延迟（秒）', visibility_timeout_ms: '可见性超时（毫秒）' }
let controller: AbortController | undefined, disposed = false, epoch = 0

async function load(queueID = '', manual = false) {
  if (loading.value) return
  const generation = ++epoch, abort = new AbortController()
  controller = abort; loading.value = true
  const timeout = setTimeout(() => abort.abort(), 65000)
  try {
    const result = await api<QueuesSnapshot>(`${base}${queueID ? `/${encodeURIComponent(queueID)}` : ''}?provider=${props.provider}`, 'GET', undefined, undefined, abort.signal)
    if (disposed || generation !== epoch) return
    if (queueID) selected.value = result.items[0]
    else { items.value = result.items; loaded.value = true }
    checkedAt.value = result.checkedAt
    if (manual) notify('Queues 刷新成功')
  } catch (cause) { if (!disposed && generation === epoch) reportError(cause) }
  finally { clearTimeout(timeout); if (!disposed && generation === epoch) loading.value = false }
}
onMounted(() => load())
onUnmounted(() => { disposed = true; epoch++; controller?.abort() })
</script>

<template>
  <Teleport to="body">
    <EditorDialog :title="selected ? `Queues · ${selected.queue_name}` : 'Cloudflare Queues'" wide @close="emit('close')">
      <div class="form-stack">
        <div class="section-title"><button v-if="selected" class="quiet" :disabled="loading" @click="selected = undefined"><ArrowLeft :size="17"/>返回列表</button><label v-else class="search-input"><Search :size="18"/><input v-model="query" placeholder="搜索队列" aria-label="搜索队列"/></label><button class="icon-button quiet" title="刷新 Queues" aria-label="刷新 Queues" :disabled="loading" @click="load(selected?.queue_id, true)"><RefreshCw :size="18"/></button></div>
        <p v-if="loading" class="meta" role="status">正在读取 Queues</p>
        <p v-if="checkedAt" class="meta">读取时间：{{ new Date(checkedAt).toLocaleString() }}</p>
        <template v-if="selected">
          <dl class="details"><div><dt>Queue ID</dt><dd class="mono">{{ selected.queue_id }}</dd></div><div><dt>区域</dt><dd>{{ selected.jurisdiction || '默认' }}</dd></div><div><dt>投递状态</dt><dd>{{ selected.settings.delivery_paused === undefined ? '未知' : selected.settings.delivery_paused ? '已暂停' : '正常' }}</dd></div><div><dt>投递延迟</dt><dd>{{ selected.settings.delivery_delay === undefined ? '未知' : `${selected.settings.delivery_delay} 秒` }}</dd></div><div><dt>消息保留时间</dt><dd>{{ selected.settings.message_retention_period === undefined ? '未知' : `${selected.settings.message_retention_period} 秒` }}</dd></div></dl>
          <div class="section-title"><h3>生产者</h3><span class="meta">已返回 {{ selected.producers?.length || 0 }} / {{ selected.producers_total_count ?? '未知' }}</span></div>
          <div class="table-scroll"><table><thead><tr><th>类型</th><th>目标</th></tr></thead><tbody><tr v-for="(item, index) in selected.producers || []" :key="index"><td>{{ item.type }}</td><td class="mono">{{ item.script || item.bucket_name || '未知' }}</td></tr><tr v-if="!selected.producers?.length"><td colspan="2" class="meta">{{ selected.producers_total_count === 0 ? '暂无生产者' : '未返回生产者详情' }}</td></tr></tbody></table></div>
          <div class="section-title"><h3>消费者</h3><span class="meta">已返回 {{ selected.consumers?.length || 0 }} / {{ selected.consumers_total_count ?? '未知' }}</span></div>
          <div class="table-scroll"><table class="application-table"><thead><tr><th>类型与目标</th><th>Consumer ID</th><th>配置</th></tr></thead><tbody><tr v-for="(item, index) in selected.consumers || []" :key="item.consumer_id || index"><td>{{ item.type }}<div class="mono">{{ item.script_name || item.queue_name || (item.type === 'http_pull' ? 'HTTP 拉取' : '未知') }}</div></td><td class="mono">{{ item.consumer_id || '未知' }}</td><td><p v-if="item.dead_letter_queue">死信队列：{{ item.dead_letter_queue }}</p><div v-for="(value, key) in item.settings" :key="key">{{ settingsLabels[key] || key }}：{{ value }}</div></td></tr><tr v-if="!selected.consumers?.length"><td colspan="3" class="meta">{{ selected.consumers_total_count === 0 ? '暂无消费者' : '未返回消费者详情' }}</td></tr></tbody></table></div>
        </template>
        <div v-else class="table-scroll"><table class="application-table"><thead><tr><th>队列</th><th>投递状态</th><th>生产者</th><th>消费者</th><th>操作</th></tr></thead><tbody><tr v-for="item in filtered" :key="item.queue_id"><td><span class="mono">{{ item.queue_name }}</span><div class="meta">{{ item.queue_id }}</div></td><td>{{ item.settings.delivery_paused === undefined ? '未知' : item.settings.delivery_paused ? '已暂停' : '正常' }}</td><td>{{ item.producers_total_count ?? '未知' }}</td><td>{{ item.consumers_total_count ?? '未知' }}</td><td><button class="icon-button quiet" :title="`查看 ${item.queue_name}`" :aria-label="`查看队列 ${item.queue_name}`" :disabled="loading" @click="load(item.queue_id)"><Eye :size="18"/></button></td></tr><tr v-if="!filtered.length && !loading"><td colspan="5" class="meta">{{ loaded ? query ? '没有匹配的队列' : '当前账号暂无队列' : '队列列表尚未同步' }}</td></tr></tbody></table></div>
      </div>
    </EditorDialog>
  </Teleport>
</template>
