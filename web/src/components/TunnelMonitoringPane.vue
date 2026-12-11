<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { RefreshCw } from '@lucide/vue'
import { api } from '../api'
import type { TrafficSample, TunnelMonitoring, TunnelView } from '../types'

const props = defineProps<{ item: TunnelView }>()
const data = ref<TunnelMonitoring>(), loading = ref(false), failed = ref(false)
let disposed = false, timer: ReturnType<typeof setInterval> | undefined, controller: AbortController | undefined
async function load() {
  if (loading.value || disposed || document.visibilityState !== 'visible') return
  loading.value = true; controller = new AbortController()
  const timeout = setTimeout(() => controller?.abort(), 12000)
  try { const result = await api<TunnelMonitoring>(`tunnels/${props.item.id}/monitoring`, 'GET', undefined, undefined, controller.signal); if (!disposed) { data.value = result; failed.value = false } } catch { if (!disposed) failed.value = true } finally { clearTimeout(timeout); loading.value = false; controller = undefined }
}
onMounted(() => { load(); timer = setInterval(load, 30000); document.addEventListener('visibilitychange', load) })
onUnmounted(() => { disposed = true; clearInterval(timer); controller?.abort(); document.removeEventListener('visibilitychange', load) })
const latest = computed(() => data.value?.samples.at(-1))
type Metric = 'requestsPerSecond' | 'errorsPerSecond' | 'sentBytesPerSecond' | 'receivedBytesPerSecond'
const charts: { title: string; keys: Metric[]; labels: string[]; bytes: boolean }[] = [
  { title: '请求趋势', keys: ['requestsPerSecond', 'errorsPerSecond'], labels: ['请求', '错误'], bytes: false },
  { title: 'QUIC 流量趋势', keys: ['sentBytesPerSecond', 'receivedBytesPerSecond'], labels: ['发送', '接收'], bytes: true },
]
function format(value?: number | null, bytes = false) { if (value == null) return '-'; if (!bytes) return `${value.toFixed(2)}/s`; if (value >= 1048576) return `${(value / 1048576).toFixed(1)} MiB/s`; if (value >= 1024) return `${(value / 1024).toFixed(1)} KiB/s`; return `${value.toFixed(0)} B/s` }
function paths(keys: Metric[]) {
  const samples = data.value?.samples || [], max = Math.max(1, ...samples.flatMap(s => keys.map(key => s[key] ?? 0)))
  const first = Date.parse(samples[0]?.at || ''), last = Date.parse(samples.at(-1)?.at || '')
  return keys.map(key => { let path = '', connected = false; samples.forEach(s => { if (s[key] == null) { connected = false; return }; const x = 10 + (last > first ? (Date.parse(s.at) - first) / (last - first) : 0) * 620, y = 150 - s[key]! / max * 130; path += `${connected ? 'L' : 'M'}${x.toFixed(1)},${y.toFixed(1)} `; connected = true }); return path })
}
function hasMetric(samples: TrafficSample[], keys: Metric[]) { return samples.some(s => keys.some(key => s[key] != null)) }
function date(value?: string) { return value && !value.startsWith('0001') ? new Date(value).toLocaleString() : '-' }
</script>
<template>
  <div class="form-stack tunnel-monitoring">
    <div class="section-title"><h3>连接器明细</h3><button class="icon-button quiet" title="刷新连接器与趋势" aria-label="刷新连接器与趋势" :disabled="loading" @click="load"><RefreshCw :size="18"/></button></div>
    <p v-if="failed || data?.stale" class="notice" role="status">{{ data?.checkedAt && !data.checkedAt.startsWith('0001') ? '连接器状态暂未更新，显示上次结果' : loading ? '正在读取连接器' : '连接器状态暂不可用' }}</p>
    <p v-else class="meta">{{ date(data?.checkedAt) }}</p>
    <p v-if="data && !data.connectors.length" class="empty">暂无活动连接器</p>
    <article v-for="connector in data?.connectors" :key="connector.id" class="connector-detail">
      <div class="section-title"><strong>{{ connector.version || '版本未知' }} · {{ connector.arch || '-' }}</strong><span class="meta">{{ connector.conns.length }} 条连接</span></div><div class="meta mono">{{ connector.id }}</div><p class="meta">启动：{{ date(connector.run_at) }}</p>
      <div v-for="connection in connector.conns" :key="connection.id" class="connector-connection"><span>{{ connection.colo_name || '未知机房' }}</span><span class="badge" :class="connection.is_pending_reconnect ? 'interrupted' : 'succeeded'">{{ connection.is_pending_reconnect ? '正在重连' : '已连接' }}</span><span class="meta mono">{{ connection.origin_ip }}</span><time class="meta">{{ date(connection.opened_at) }}</time></div>
    </article>
    <div class="section-title"><h3>本机运行趋势</h3><span class="meta">{{ date(data?.metricsAt) }}</span></div>
    <p v-if="item.ownership !== 'managed'" class="notice">接管本机连接器后可读取运行趋势</p>
    <p v-else-if="item.localRuntimeState !== 'running'" class="notice">连接器未运行，保留已有趋势</p>
    <p v-else-if="data?.metricsError || !data?.samples.length" class="notice">本机指标尚未就绪，下一次采样自动刷新</p>
    <div v-for="chart in charts" :key="chart.title" class="traffic-chart">
      <div class="section-title"><h4>{{ chart.title }}</h4><div class="row"><span v-for="(key, index) in chart.keys" :key="key" class="meta" :class="`chart-series-${index}`">{{ chart.labels[index] }} {{ format(latest?.[key], chart.bytes) }}</span></div></div>
      <svg v-if="hasMetric(data?.samples || [], chart.keys)" viewBox="0 0 640 160" role="img" :aria-label="chart.title" preserveAspectRatio="none"><path d="M10,150H630" class="chart-axis"/><path v-for="(path, index) in paths(chart.keys)" :key="index" :d="path" :class="`chart-series-${index}`" fill="none" stroke-width="2" vector-effect="non-scaling-stroke"/></svg>
      <p v-else class="empty">{{ chart.bytes ? '当前连接器未提供 QUIC 字节指标' : '等待连续两次采样' }}</p>
    </div>
  </div>
</template>
