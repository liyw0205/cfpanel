<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { RefreshCw, Save } from '@lucide/vue'
import type { IngressConfig, OriginRequest, Task, TunnelView } from '../types'
import OriginSettings from './OriginSettings.vue'
import IngressEditor from './IngressEditor.vue'
import ProxyRoutingEditor from './ProxyRoutingEditor.vue'
import TunnelAccessPane from './TunnelAccessPane.vue'
import ErrorNotice from './ErrorNotice.vue'

type RemoteConfig = { revision: number; version: number; digest: string; source: string; config: unknown; pending: boolean; editable: boolean; routing?: { configMode: string; ingress?: IngressConfig; originRequest?: OriginRequest } }
const props = defineProps<{ item: TunnelView; tasks: Task[]; disabled: boolean; submit: (path: string, method?: string, body?: unknown) => Promise<Task | undefined> }>()
const taskId = ref(''), mutationId = ref(''), current = ref<RemoteConfig>(), ingress = ref<IngressConfig>({ rules: [], fallback: { service: 'http_status:404' } }), origin = ref<OriginRequest>({})
const proxyView = ref(false), proxyReady = ref(false)
const proxyPane = ref<InstanceType<typeof ProxyRoutingEditor>>()
const routeMode = computed({ get: () => proxyView.value ? 'proxy' : 'ingress', set: (value: string) => {
  if (proxyPane.value?.hasUnsaved() && !window.confirm('代理字段尚未应用到草稿，确定切换并丢弃这些字段吗？')) return
  proxyView.value = value === 'proxy'
} })
let preserveDraft = false
const refreshTask = computed(() => props.tasks.find(task => task.taskId === taskId.value && task.targetId === props.item.id))
const mutation = computed(() => props.tasks.find(task => task.taskId === mutationId.value && task.targetId === props.item.id))
const dirty = computed(() => current.value?.routing && JSON.stringify([ingress.value, origin.value]) !== JSON.stringify([current.value.routing.ingress, current.value.routing.originRequest || {}]))
async function refresh(force = false, preserve = false) {
  if ((dirty.value || proxyPane.value?.hasUnsaved()) && !force && !window.confirm('重新读取将丢弃云端配置草稿，确定继续吗？')) return
  const task = await props.submit(`tunnels/${props.item.id}/remote/configuration`)
  if (task) { taskId.value = task.taskId; preserveDraft = preserve }
}
onMounted(() => refresh())
watch(() => `${refreshTask.value?.taskId}:${refreshTask.value?.state}`, () => {
  if (refreshTask.value?.state !== 'succeeded' || !refreshTask.value?.result) return
  current.value = JSON.parse(JSON.stringify(refreshTask.value.result)) as RemoteConfig
  if (preserveDraft) { preserveDraft = false; return }
  proxyView.value = false
  ingress.value = JSON.parse(JSON.stringify(current.value.routing?.ingress || { rules: [], fallback: { service: 'http_status:404' } }))
  origin.value = JSON.parse(JSON.stringify(current.value.routing?.originRequest || {}))
})
watch(() => `${mutation.value?.taskId}:${mutation.value?.state}`, () => {
  if (mutation.value?.state === 'succeeded') refresh(true)
  else if (mutation.value?.result?.verifyRequired) { if (current.value) current.value.pending = true; refresh(true, true) }
})
defineExpose({ hasUnsaved: () => !!dirty.value || !!proxyPane.value?.hasUnsaved() })
async function save() {
  const c = current.value
  if (!c || proxyView.value && !proxyReady.value || !window.confirm('确认保存 Cloudflare 云端配置？会影响此隧道的所有连接器。')) return
  const task = await props.submit(`tunnels/${props.item.id}/remote/configuration`, 'PATCH', { revision: props.item.revision, version: c.version, digest: c.digest, routing: { configMode: 'ingress', ingress: ingress.value, originRequest: origin.value } })
  if (task) mutationId.value = task.taskId
}
async function verify(accept = false) {
  if (accept && !window.confirm('确认保留当前云端配置并结束本次核验？不会重复写入，也不代表上次保存成功。')) return
  const task = await props.submit(`tunnels/${props.item.id}/remote/configuration/verify`, 'POST', { acceptDigest: accept ? current.value?.digest : '' })
  if (task) mutationId.value = task.taskId
}
</script>

<template>
  <div class="form-stack">
    <div class="section-title"><h3>Cloudflare 云端配置</h3><button type="button" :disabled="disabled" @click="refresh()"><RefreshCw :size="18"/>重新读取</button></div>
    <p v-if="refreshTask && ['queued', 'running'].includes(refreshTask.state)" class="meta">正在读取云端配置</p>
    <ErrorNotice v-if="refreshTask?.state === 'failed'" :error="refreshTask.error || '读取失败，详情见日志'"/>
    <template v-if="current">
      <p class="meta">云端版本 {{ current.version }} · {{ current.source === 'cloudflare' ? '远程管理' : '本机管理' }}</p>
      <div v-if="current.pending" class="form-stack"><p class="notice">上次保存结果待核验，不会重复写入</p><div class="row"><button type="button" :disabled="disabled" @click="verify()"><RefreshCw :size="18"/>核验结果</button><button type="button" :disabled="disabled" @click="verify(true)">保留云端现状</button></div></div>
      <form v-if="current.editable" class="form-stack" @submit.prevent="save">
        <fieldset class="form-stack borderless" :disabled="disabled || current.pending">
        <label>路由模式<select :value="routeMode" aria-label="路由模式" @change="routeMode = ($event.target as HTMLSelectElement).value; ($event.target as HTMLSelectElement).value = routeMode"><option value="ingress">多规则</option><option value="proxy">代理</option></select></label>
        <OriginSettings v-model="origin" remote/>
        <ProxyRoutingEditor v-if="proxyView" ref="proxyPane" v-model="ingress" remote :disabled="disabled || current.pending" @ready="proxyReady = $event"/>
        <IngressEditor v-else v-model="ingress" remote :disabled="disabled || current.pending"/>
        <button :disabled="disabled || current.pending || !dirty || current.revision !== item.revision || (proxyView && !proxyReady)"><Save :size="18"/>保存云端配置</button>
        </fieldset>
      </form>
      <ErrorNotice v-if="mutation?.state === 'failed'" :error="mutation.error || '保存未完成，草稿已保留，详情见日志'"/>
      <p v-if="!current.editable" class="notice">当前配置仅支持查看，请在 Cloudflare 编辑</p>
      <details v-if="current.routing?.ingress" class="ingress-import"><summary>客户端访问</summary><TunnelAccessPane :ingress="current.routing.ingress" :domains="item.dnsRoutes"/></details>
      <details class="ingress-import"><summary>原始云端配置</summary><pre class="configuration-json">{{ JSON.stringify(current.config, null, 2) }}</pre></details>
    </template>
  </div>
</template>
