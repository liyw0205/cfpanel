<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { ExternalLink, RefreshCw } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import { analyticsBuckets, analyticsCPU, analyticsErrorRate, analyticsNumber, invocationStatus, type AnalyticsRange, type WorkerAnalytics } from '../workerAnalytics'

const props = defineProps<{ accountId: string; workerName: string; maintenance?: boolean }>()
const range = ref<AnalyticsRange>('24h'), loading = ref(false)
const results = ref<Partial<Record<AnalyticsRange, WorkerAnalytics>>>({})
const snapshot = computed(() => results.value[range.value])
const buckets = computed(() => snapshot.value ? analyticsBuckets(snapshot.value) : [])
const maximum = computed(() => Math.max(1, ...buckets.value.map(bucket => bucket.point?.requests || 0)))
const selected = ref<number>()
const selectedBucket = computed(() => selected.value === undefined ? undefined : buckets.value[selected.value])
const stamp = (value: string) => new Date(value).toLocaleString()
let generation = 0, controller: AbortController | undefined, disposed = false

async function load(manual = false) {
  if (props.maintenance || disposed) return
  controller?.abort()
  controller = new AbortController()
  const signal = controller.signal, current = ++generation, window = range.value
  loading.value = true; selected.value = undefined
  try {
    const data = await api<WorkerAnalytics>(`apps/accounts/${encodeURIComponent(props.accountId)}/workers/${encodeURIComponent(props.workerName)}/analytics?range=${window}`, 'GET', undefined, undefined, signal)
    if (disposed || signal.aborted || current !== generation) return
    if (data.name !== props.workerName || data.range !== window) throw new Error('监控结果与当前 Worker 或时间范围不一致')
    results.value[window] = data
    if (manual) notify(data.cached ? '已读取最近一分钟的监控缓存' : 'Worker 监控已刷新')
  } catch (cause) { if (!disposed && !signal.aborted && current === generation) reportError(cause) }
  finally { if (!disposed && current === generation) loading.value = false }
}

watch(() => [props.accountId, props.workerName], () => { results.value = {}; void load() }, { immediate: true })
watch(range, () => { void load() })
watch(() => props.maintenance, value => { if (!value && !snapshot.value) void load() })
onUnmounted(() => { disposed = true; generation++; controller?.abort() })
</script>

<template>
  <div class="form-stack worker-analytics">
    <div class="worker-detail-toolbar analytics-toolbar">
      <label>时间范围<select v-model="range" aria-label="监控时间范围" :disabled="maintenance"><option value="1h">最近 1 小时</option><option value="24h">最近 24 小时</option><option value="7d">最近 7 天</option></select></label>
      <button type="button" class="icon-button quiet" title="刷新 Worker 监控" aria-label="刷新 Worker 监控" :disabled="loading || maintenance" @click="load(true)"><RefreshCw :size="18" :class="{ spinner: loading }"/></button>
    </div>
    <p v-if="loading" class="meta" role="status">正在读取 Worker 监控</p>
    <p v-if="!snapshot && !loading" class="meta">尚未读取监控数据</p>
    <template v-if="snapshot">
      <p class="meta analytics-stamp">{{ stamp(snapshot.start) }} 至 {{ stamp(snapshot.end) }}<br/>读取于 {{ stamp(snapshot.checkedAt) }}{{ snapshot.cached ? ' · 缓存' : '' }}</p>
      <p v-if="!snapshot.totals" class="notice" role="status">所选时段没有可用监控数据</p>
      <template v-else>
        <dl class="analytics-totals">
          <div><dt>请求数</dt><dd>{{ analyticsNumber(snapshot.totals.requests) }}</dd></div>
          <div><dt>运行时错误</dt><dd>{{ analyticsNumber(snapshot.totals.errors) }}</dd></div>
          <div><dt>错误率</dt><dd>{{ analyticsErrorRate(snapshot.totals.requests, snapshot.totals.errors) }}</dd></div>
          <div><dt>子请求</dt><dd>{{ analyticsNumber(snapshot.totals.subrequests) }}</dd></div>
          <div><dt>CPU P50</dt><dd>{{ snapshot.totals.requests ? analyticsCPU(snapshot.totals.cpuTimeP50Ms) : '无请求数据' }}</dd></div>
          <div><dt>CPU P99</dt><dd>{{ snapshot.totals.requests ? analyticsCPU(snapshot.totals.cpuTimeP99Ms) : '无请求数据' }}</dd></div>
        </dl>
        <div class="section-title"><h3 class="subsection-title">请求趋势</h3><span class="meta">每 {{ snapshot.bucketSeconds / 60 }} 分钟 · 峰值 {{ analyticsNumber(maximum === 1 && !snapshot.series.some(point => point.requests) ? 0 : maximum) }}</span></div>
        <div class="analytics-chart" role="group" aria-label="Worker 请求趋势">
          <button v-for="(bucket,index) in buckets" :key="bucket.time" type="button" class="analytics-bar" :class="{ missing: !bucket.point, active: selected === index }" :aria-label="`${stamp(bucket.time)}：${bucket.point ? `请求 ${analyticsNumber(bucket.point.requests)}，运行时错误 ${analyticsNumber(bucket.point.errors)}` : '无数据'}`" :aria-pressed="selected === index" :title="`${stamp(bucket.time)}：${bucket.point ? analyticsNumber(bucket.point.requests) + ' 次请求' : '无数据'}`" @focus="selected = index" @mouseenter="selected = index" @click="selected = index">
            <span v-if="bucket.point" class="analytics-request-bar" :style="{ height: `${Math.max(1, bucket.point.requests / maximum * 100)}%` }"/>
            <span v-if="bucket.point?.errors" class="analytics-error-bar" :style="{ height: `${Math.max(1, bucket.point.errors / maximum * 100)}%` }"/>
          </button>
        </div>
        <p class="meta analytics-inspection" aria-live="polite">{{ selectedBucket ? `${stamp(selectedBucket.time)} · ${selectedBucket.point ? `请求 ${analyticsNumber(selectedBucket.point.requests)} · 运行时错误 ${analyticsNumber(selectedBucket.point.errors)}` : '无数据'}` : '请求 / 运行时错误' }}</p>
        <details><summary>时段明细</summary><div class="table-scroll analytics-series"><table><thead><tr><th>时段起点</th><th>请求</th><th>运行时错误</th></tr></thead><tbody><tr v-for="bucket in buckets" :key="bucket.time"><td>{{ stamp(bucket.time) }}</td><td>{{ bucket.point ? analyticsNumber(bucket.point.requests) : '无数据' }}</td><td>{{ bucket.point ? analyticsNumber(bucket.point.errors) : '无数据' }}</td></tr></tbody></table></div></details>
        <h3 class="subsection-title">调用状态</h3>
        <div class="table-scroll"><table class="analytics-statuses"><thead><tr><th>状态</th><th>请求</th><th>运行时错误</th></tr></thead><tbody><tr v-for="item in snapshot.statuses" :key="item.status"><td>{{ invocationStatus(item.status) }}</td><td>{{ analyticsNumber(item.requests) }}</td><td>{{ analyticsNumber(item.errors) }}</td></tr></tbody></table></div>
      </template>
    </template>
    <p class="meta">统计可能采样且有数分钟延迟；运行时错误不等同 HTTP 状态码。数据不作为账单或剩余配额。</p>
    <div class="analytics-permission"><span class="meta">当前 Workers Token 需具备 Account Analytics Read。</span><a class="action-link" href="https://dash.cloudflare.com/profile/api-tokens" target="_blank" rel="noopener noreferrer"><ExternalLink :size="16"/>获取 Token</a></div>
  </div>
</template>

<style scoped>
.worker-analytics, .analytics-toolbar label { min-width: 0; }
.worker-analytics p { margin: 0; }
.analytics-toolbar { align-items: flex-end; }
.analytics-toolbar label { display: grid; gap: 6px; }
.analytics-stamp, .analytics-inspection, .analytics-statuses td { overflow-wrap: anywhere; }
.analytics-totals { display: grid; grid-template-columns: repeat(3,minmax(0,1fr)); gap: 12px; margin: 0; }
.analytics-totals div { min-width: 0; border: 1px solid var(--line); border-radius: 6px; padding: 12px; }
.analytics-totals dt { color: var(--muted); font-size: 13px; }
.analytics-totals dd { margin: 6px 0 0; font-size: 20px; font-weight: 600; overflow-wrap: anywhere; }
.analytics-chart { display: flex; align-items: stretch; gap: 2px; height: 160px; border-bottom: 1px solid var(--line); padding-top: 6px; }
.analytics-chart .analytics-bar { position: relative; display: block; flex: 1 1 0; min-width: 0; height: 100%; padding: 0; border: 0; border-radius: 0; background: transparent; box-shadow: none; }
.analytics-chart .analytics-bar:hover, .analytics-chart .analytics-bar.active { background: var(--subtle); }
.analytics-bar span { position: absolute; bottom: 0; left: 0; right: 0; pointer-events: none; }
.analytics-request-bar { background: var(--accent); }
.analytics-error-bar { background: var(--danger); }
.analytics-bar.missing { border-bottom: 1px dashed var(--muted); }
.analytics-inspection { min-height: 40px; }
.analytics-series { max-height: 280px; margin-top: 8px; }
.analytics-statuses, .analytics-series table { min-width: 0; table-layout: fixed; }
.analytics-statuses th, .analytics-statuses td, .analytics-series th, .analytics-series td { padding: 10px 6px; overflow-wrap: anywhere; }
.analytics-permission { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; }
@media (max-width: 540px) { .analytics-totals { grid-template-columns: repeat(2,minmax(0,1fr)); gap: 8px; } .analytics-totals dd { font-size: 18px; } }
</style>
