<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ChevronLeft, ChevronRight, RefreshCw, X } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import type { WorkerConfigurationPreview } from '../appTypes'

const props = defineProps<{ accountId: string; workerName: string; snapshotId: string; revision?: number; maintenance?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; close: [] }>()
const preview = ref<WorkerConfigurationPreview>(), loading = ref(false), failed = ref(false)
const onlyChanges = ref(true), section = ref(''), pageNumber = ref(1), issuePage = ref(1)
const sections: Record<string, string> = { code: '代码', settings: '脚本配置', bindings: '绑定', domains: '域名', routes: '区域路由', workers_dev: 'workers.dev', routing: '完整路由摘要', crons: 'Cron' }
const labels: Record<string, string> = { bundle: '代码 SHA256', sourcemaps: '源码映射 SHA256', version_extras: '固定版本扩展摘要', enabled: '启用状态', previews_enabled: '预览地址', triggers: '触发器', opaque: '完整源摘要', compatibility_date: '兼容日期', compatibility_flags: '兼容标记', logpush: 'Logpush', tags: '标签', tail_consumers: 'Tail Consumers', streaming_tail_consumers: 'Streaming Tail', observability: 'Observability' }
const actions = { same: '相同', change: '变化', add: '新增', remove: '移除' }
const rows = computed(() => preview.value?.changes.filter(item => (!onlyChanges.value || item.action !== 'same') && (!section.value || item.section === section.value)) || [])
const pageCount = computed(() => Math.max(1, Math.ceil(rows.value.length / 20)))
const visibleRows = computed(() => rows.value.slice((pageNumber.value - 1) * 20, pageNumber.value * 20))
const changedCount = computed(() => preview.value?.changes.filter(item => item.action !== 'same').length || 0)
const issuePages = computed(() => Math.max(1, Math.ceil((preview.value?.issues.length || 0) / 20)))
const visibleIssues = computed(() => preview.value?.issues.slice((issuePage.value - 1) * 20, issuePage.value * 20) || [])
const controller = new AbortController()
let disposed = false

function summary(value: string) { return /^[a-f0-9]{64}$/.test(value) ? `${value.slice(0, 8)}...` : value || '无' }
async function load() {
  if (disposed || loading.value || props.maintenance) return
  loading.value = true; failed.value = false; preview.value = undefined
  try {
    const result = await api<WorkerConfigurationPreview>(`apps/accounts/${encodeURIComponent(props.accountId)}/workers/${encodeURIComponent(props.workerName)}/history/${encodeURIComponent(props.snapshotId)}/preview`, 'GET', undefined, undefined, controller.signal)
    if (disposed) return
    if (result.name !== props.workerName || result.snapshotId !== props.snapshotId || result.revision !== props.revision) throw new Error('当前管理记录已变化，请刷新后重新对比')
    preview.value = result; pageNumber.value = 1; issuePage.value = 1
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { loading.value = false }
}

watch(loading, value => emit('busy', value), { immediate: true })
watch([onlyChanges, section], () => { pageNumber.value = 1 })
watch(() => props.revision, () => { preview.value = undefined; failed.value = true })
onMounted(load)
onUnmounted(() => { disposed = true; controller.abort(); preview.value = undefined; emit('busy', false) })
</script>

<template>
  <section class="form-stack configuration-preview" aria-label="组合快照差异">
    <div class="worker-detail-toolbar"><h3 class="subsection-title">组合快照差异</h3><div class="row preview-actions">
      <button type="button" class="icon-button quiet" title="重新对比" aria-label="重新对比" :disabled="loading || maintenance" @click="load"><RefreshCw :size="18"/></button>
      <button type="button" class="icon-button quiet" title="关闭对比" aria-label="关闭对比" @click="emit('close')"><X :size="18"/></button>
    </div></div>
    <p v-if="loading" class="meta" role="status">正在读取当前代码、配置和关联</p>
    <p v-else-if="failed" class="meta">本次对比未完成，请重试。</p>
    <template v-if="preview">
      <p class="meta">{{ changedCount }} 项差异 · 核对时间 {{ new Date(preview.checkedAt).toLocaleString() }} · 远端未修改</p>
      <details v-if="preview.issues.length" open><summary>需核对 · {{ preview.issues.length }}</summary><ul class="preview-issues"><li v-for="(issue, index) in visibleIssues" :key="`${issue.code}:${issue.key}:${index}`"><span v-if="issue.key" class="mono">{{ issue.key }}: </span>{{ issue.message }}</li></ul>
        <div v-if="issuePages > 1" class="preview-pagination"><button type="button" class="icon-button quiet" title="上一页" aria-label="上一页核对项" :disabled="issuePage <= 1" @click="issuePage--"><ChevronLeft :size="18"/></button><span class="meta">{{ issuePage }} / {{ issuePages }}</span><button type="button" class="icon-button quiet" title="下一页" aria-label="下一页核对项" :disabled="issuePage >= issuePages" @click="issuePage++"><ChevronRight :size="18"/></button></div>
      </details>
      <div class="preview-filters"><label class="check-label"><input v-model="onlyChanges" type="checkbox"/>仅显示差异</label><label>范围<select v-model="section" aria-label="对比范围"><option value="">全部</option><option v-for="(label, key) in sections" :key="key" :value="key">{{ label }}</option></select></label></div>
      <p v-if="!rows.length" class="meta">{{ onlyChanges ? '当前范围没有差异' : '当前范围没有配置项' }}</p>
      <div v-else class="table-scroll"><table class="preview-table"><thead><tr><th>配置项</th><th>当前</th><th>快照</th><th>差异</th></tr></thead><tbody>
        <tr v-for="item in visibleRows" :key="`${item.section}:${item.key}`"><td><span class="meta">{{ sections[item.section] || item.section }}</span><span>{{ labels[item.key] || item.key }}</span><span class="meta action-compact">{{ actions[item.action] }}{{ item.readOnly ? ' · 只读' : '' }}</span></td><td class="mono" :title="item.current">{{ summary(item.current) }}</td><td class="mono" :title="item.snapshot">{{ summary(item.snapshot) }}</td><td>{{ actions[item.action] }}<span v-if="item.readOnly" class="meta">只读</span></td></tr>
      </tbody></table></div>
      <div v-if="pageCount > 1" class="preview-pagination"><button type="button" class="icon-button quiet" title="上一页" aria-label="上一页差异" :disabled="pageNumber <= 1" @click="pageNumber--"><ChevronLeft :size="18"/></button><span class="meta">{{ pageNumber }} / {{ pageCount }}</span><button type="button" class="icon-button quiet" title="下一页" aria-label="下一页差异" :disabled="pageNumber >= pageCount" @click="pageNumber++"><ChevronRight :size="18"/></button></div>
    </template>
  </section>
</template>

<style scoped>
.configuration-preview { min-width: 0; }
.preview-actions { gap: 4px; }
.preview-issues { margin: 0; padding-left: 24px; font-size: 14px; line-height: 20px; overflow-wrap: anywhere; }
.preview-filters { display: flex; flex-wrap: wrap; align-items: center; gap: 16px; }
.preview-filters > label { display: flex; align-items: center; gap: 8px; }
.preview-filters select { width: 160px; }
.preview-table { table-layout: fixed; width: 100%; min-width: 480px; }
.preview-table td { padding: 12px 8px; overflow-wrap: anywhere; }
.preview-table td:first-child { width: 32%; }
.preview-table td span { display: block; }
.preview-table .action-compact { display: none; }
.preview-pagination { display: flex; justify-content: center; align-items: center; gap: 12px; }
@media (max-width: 600px) {
  .preview-table { min-width: 0; }
  .preview-table th:first-child { width: 36%; }
  .preview-table th:last-child, .preview-table td:last-child { display: none; }
  .preview-table .action-compact { display: block; }
}
</style>
