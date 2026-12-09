<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Download, Eye, FileClock, FileCode, RefreshCw } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { downloadWorkerHistory } from '../workerHistoryDownload'
import type { WorkerHistoryDetail, WorkerHistoryEntry } from '../appTypes'

const props = defineProps<{ accountId: string; workerName: string; canEdit: boolean; canLoadCrons?: boolean; maintenance?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; loadCode: [snapshotId: string, restoreConfig: boolean]; loadCrons: [snapshotId: string] }>()
const items = ref<WorkerHistoryEntry[]>([]), detail = ref<WorkerHistoryDetail>()
const restoreConfig = ref(false)
const loading = ref(false), failed = ref(false), limit = ref(10)
const busy = computed(() => loading.value || !!props.maintenance)
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/workers/${encodeURIComponent(props.workerName)}/history`
const controller = new AbortController()
let disposed = false
function label(item: WorkerHistoryEntry) { return item.purpose === 'cron' ? 'Cron 修改前快照' : item.purpose === 'delete' ? '删除前快照' : item.versionId }

async function load(id?: string) {
  if (busy.value) return
  loading.value = true; failed.value = false
  try {
    if (id) {
      const result = await api<WorkerHistoryDetail>(`${base}/${id}`, 'GET', undefined, undefined, controller.signal)
      if (!disposed) { detail.value = result; restoreConfig.value = false }
    } else {
      const result = await api<{items: WorkerHistoryEntry[]; limit: number}>(base, 'GET', undefined, undefined, controller.signal)
      if (!disposed) { items.value = result.items; limit.value = result.limit; detail.value = undefined }
    }
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { loading.value = false }
}

async function download(id: string) {
  if (busy.value) return
  loading.value = true
  try {
    await downloadWorkerHistory(props.accountId, props.workerName, id, controller.signal)
  } catch (cause) { if (!disposed) reportError(cause) }
  finally { loading.value = false }
}

watch(busy, value => emit('busy', value), { immediate: true })
onMounted(() => load())
onUnmounted(() => { disposed = true; controller.abort(); detail.value = undefined; emit('busy', false) })
</script>

<template>
  <div class="form-stack worker-history">
    <div class="worker-detail-toolbar"><h3 class="subsection-title">修改与删除前快照</h3><button class="icon-button quiet" title="刷新历史" aria-label="刷新历史" :disabled="busy" @click="load()"><RefreshCw :size="18"/></button></div>
    <p class="meta">最近 {{ limit }} 份 · 包含完整模块和可回读配置 · 不含 Secret 原值、静态资产文件及资源数据</p>
    <p v-if="loading" class="meta" role="status">正在读取快照</p>
    <p v-else-if="failed" class="meta">本次读取未完成，请重试刷新。</p>
    <p v-else-if="!items.length" class="meta">暂无快照。下一次修改或删除前会自动保存。</p>
    <div v-if="items.length" class="table-scroll"><table class="history-list"><thead><tr><th>保存时间 / 版本</th><th>模块</th><th>操作</th></tr></thead><tbody>
      <tr v-for="item in items" :key="item.id"><td><time class="meta">{{ new Date(item.createdAt).toLocaleString() }}</time><span class="mono">{{ label(item) }}</span></td><td>{{ item.moduleCount }}</td><td><div class="row history-actions">
        <button type="button" class="icon-button quiet" :title="`查看 ${label(item)}${item.purpose ? '' : ' 快照'}`" :aria-label="`查看 ${label(item)}${item.purpose ? '' : ' 快照'}`" :disabled="busy" @click="load(item.id)"><Eye :size="18"/></button>
        <button type="button" class="icon-button quiet" :title="`下载 ${label(item)}${item.purpose ? '' : ' 快照'}`" :aria-label="`下载 ${label(item)}${item.purpose ? '' : ' 快照'}`" :disabled="busy" @click="download(item.id)"><Download :size="18"/></button>
      </div></td></tr>
    </tbody></table></div>
    <section v-if="detail" class="form-stack">
      <h3 class="subsection-title">{{ label(detail.entry) }}</h3>
      <dl class="worker-detail-grid"><div><dt>入口</dt><dd class="mono">{{ detail.bundle.mainModule }}</dd></div><div v-if="detail.entry.deploymentId"><dt>部署 ID</dt><dd class="mono">{{ detail.entry.deploymentId }}</dd></div><div><dt>关联任务</dt><dd class="mono">{{ detail.id }}</dd></div><div><dt>产物 SHA256</dt><dd class="mono">{{ detail.entry.bundleSha256 }}</dd></div><div v-if="detail.scriptType"><dt>脚本格式</dt><dd>{{ detail.scriptType === 'service_worker' ? 'Service Worker' : 'ES Module' }}</dd></div></dl>
      <div class="table-scroll"><table class="worker-binding-table"><thead><tr><th>模块</th><th>类型</th></tr></thead><tbody><tr v-for="module in detail.bundle.modules" :key="module.name"><td class="mono">{{ module.name }}</td><td>{{ detail.scriptType === 'service_worker' ? 'Service Worker' : module.type }}</td></tr></tbody></table></div>
      <details><summary>可回读配置（含普通变量）</summary><pre class="history-settings mono">{{ JSON.stringify(detail.settings, null, 2) }}</pre></details>
      <details v-if="detail.deletion"><summary>删除前关联预览</summary><pre class="history-settings mono">{{ JSON.stringify(detail.deletion, null, 2) }}</pre></details>
      <template v-if="detail.entry.purpose === 'cron'">
        <h4 class="subsection-title">Cron 快照 · UTC</h4>
        <p v-for="cron in detail.crons" :key="cron" class="mono">{{ cron }}</p>
        <p v-if="detail.crons?.length === 0" class="meta">没有 Cron 触发器，载入后确认保存将清空全部 Cron。</p>
        <p class="meta">快照记录修改前状态，不表示关联任务成功；载入仅替换 Cron 草稿，不部署代码。</p>
        <button type="button" class="quiet" :disabled="busy || !canLoadCrons || !detail.entry.hasCronSnapshot" @click="emit('loadCrons', detail.id)"><FileClock :size="18"/>载入历史 Cron 草稿</button>
      </template>
      <template v-else>
      <label class="check-label"><input v-model="restoreConfig" type="checkbox" :disabled="busy || !canEdit || detail.scriptType === 'service_worker'"/>同时载入支持的历史配置</label>
      <p class="meta">载入会替换未提交草稿，确认部署后才生效。{{ restoreConfig ? '载入普通变量、服务及 DO 绑定、兼容配置及支持的脚本设置；Secret、KV/D1/R2 绑定及未支持字段保留当前值，类型冲突不自动替换。' : '只载入代码，所有配置保留当前值。' }}快照记录操作前状态，不表示关联任务已成功。</p>
      <button type="button" class="quiet" :disabled="busy || !canEdit || detail.scriptType === 'service_worker'" @click="emit('loadCode', detail.id, restoreConfig)"><FileCode :size="18"/>{{ restoreConfig ? '载入历史配置草稿' : '载入历史代码草稿' }}</button>
      </template>
    </section>
  </div>
</template>

<style scoped>
.worker-history { min-width: 0; }
.worker-history th { white-space: nowrap; }
.worker-history td { overflow-wrap: anywhere; }
.history-list { min-width: 0; }
.history-list th, .history-list td { padding: 12px 8px; }
.history-list time { display: block; margin-bottom: 4px; }
.history-actions { gap: 4px; }
.history-actions button { flex-shrink: 0; }
.history-settings { white-space: pre-wrap; overflow-wrap: anywhere; max-height: 320px; overflow: auto; font-size: 13px; }
</style>
