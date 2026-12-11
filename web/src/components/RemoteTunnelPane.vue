<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ArrowDown, ArrowUp, Plus, RefreshCw, Save, X } from '@lucide/vue'
import type { IngressConfig, OriginRequest, Task, TunnelView } from '../types'
import OriginSettings from './OriginSettings.vue'
import ErrorNotice from './ErrorNotice.vue'

type RemoteConfig = { revision: number; version: number; digest: string; source: string; config: unknown; pending: boolean; editable: boolean; routing?: { configMode: string; ingress?: IngressConfig; originRequest?: OriginRequest } }
const props = defineProps<{ item: TunnelView; tasks: Task[]; disabled: boolean; submit: (path: string, method?: string, body?: unknown) => Promise<Task | undefined> }>()
const taskId = ref(''), mutationId = ref(''), current = ref<RemoteConfig>(), ingress = ref<IngressConfig>({ rules: [], fallback: { service: 'http_status:404' } }), origin = ref<OriginRequest>({})
const refreshTask = computed(() => props.tasks.find(task => task.taskId === taskId.value && task.targetId === props.item.id))
const mutation = computed(() => props.tasks.find(task => task.taskId === mutationId.value && task.targetId === props.item.id))
const dirty = computed(() => current.value?.routing && JSON.stringify([ingress.value, origin.value]) !== JSON.stringify([current.value.routing.ingress, current.value.routing.originRequest || {}]))
async function refresh(force = false) {
  if (dirty.value && !force && !window.confirm('重新读取将丢弃云端配置草稿，确定继续吗？')) return
  const task = await props.submit(`tunnels/${props.item.id}/remote/configuration`)
  if (task) taskId.value = task.taskId
}
onMounted(() => refresh())
watch(() => `${refreshTask.value?.taskId}:${refreshTask.value?.state}`, () => {
  if (refreshTask.value?.state !== 'succeeded' || !refreshTask.value?.result) return
  current.value = JSON.parse(JSON.stringify(refreshTask.value.result)) as RemoteConfig
  ingress.value = JSON.parse(JSON.stringify(current.value.routing?.ingress || { rules: [], fallback: { service: 'http_status:404' } }))
  origin.value = JSON.parse(JSON.stringify(current.value.routing?.originRequest || {}))
})
watch(() => `${mutation.value?.taskId}:${mutation.value?.state}`, () => { const state = mutation.value?.state; if (state && !['queued', 'running', 'waiting_user', 'cancelling'].includes(state)) refresh(true) })
function addRule() { ingress.value.rules.push({ id: `new-${Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')}`, hostname: '', path: '', service: 'http://localhost:80' }) }
function move(index: number, delta: number) { const next = index + delta; if (next < 0 || next >= ingress.value.rules.length) return; const [rule] = ingress.value.rules.splice(index, 1); ingress.value.rules.splice(next, 0, rule) }
async function save() {
  const c = current.value
  if (!c || !window.confirm('确认保存 Cloudflare 云端配置？会影响此隧道的所有连接器。')) return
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
        <OriginSettings v-model="origin" remote/>
        <div class="section-title"><h3>匹配规则</h3><button type="button" :disabled="disabled || current.pending || ingress.rules.length >= 63" @click="addRule"><Plus :size="18"/>添加规则</button></div>
        <div v-for="(rule, index) in ingress.rules" :key="rule.id" class="ingress-rule"><div class="ingress-rule-heading"><strong>规则 {{ index + 1 }}</strong><div class="row"><button type="button" class="icon-button quiet" title="上移" :disabled="index === 0" @click="move(index, -1)"><ArrowUp :size="18"/></button><button type="button" class="icon-button quiet" title="下移" :disabled="index === ingress.rules.length - 1" @click="move(index, 1)"><ArrowDown :size="18"/></button><button type="button" class="icon-button quiet" title="删除规则" @click="ingress.rules.splice(index, 1)"><X :size="18"/></button></div></div><div class="ingress-rule-grid"><label>Hostname<input v-model="rule.hostname" spellcheck="false"/></label><label>Path 正则<input v-model="rule.path" spellcheck="false"/></label></div><label>服务地址<input v-model="rule.service" required placeholder="http://localhost:80"/></label><OriginSettings v-model="rule.originRequest" override remote/></div>
        <label>兜底服务<input v-model="ingress.fallback.service" required/></label><OriginSettings v-if="!ingress.fallback.service.startsWith('http_status:')" v-model="ingress.fallback.originRequest" override remote/>
        <button :disabled="disabled || current.pending || !dirty || current.revision !== item.revision"><Save :size="18"/>保存云端配置</button>
      </form>
      <p v-else class="notice">当前配置仅支持查看，请在 Cloudflare 编辑</p>
      <details class="ingress-import"><summary>原始云端配置</summary><pre class="configuration-json">{{ JSON.stringify(current.config, null, 2) }}</pre></details>
    </template>
  </div>
</template>
