<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { Check } from '@lucide/vue'
import type { IngressConfig } from '../types'
import { applyProxy, proxyEndpoint, readService, serviceError, serviceValue, validProxyHostname, type ProxyDraft } from '../ingressDraft.mjs'

const model = defineModel<IngressConfig>({ required: true })
const props = defineProps<{ disabled?: boolean; fresh?: boolean; remote?: boolean }>()
const emit = defineEmits<{ ready: [value: boolean] }>()
const endpoint = proxyEndpoint(model.value)
const proxyType = ref(endpoint ? 'tcp' : 'socks5')
const draft = reactive<ProxyDraft>({ host: endpoint?.host || '127.0.0.1', port: endpoint?.port || '10801', domain: endpoint?.domain || '', target: endpoint?.target || (props.fresh ? 'fallback' : 'domain') })
const ruleId = ref(endpoint?.ruleId || ''), error = ref('')
const initialDraft = JSON.stringify(draft)
const service = computed(() => ({ ...readService(''), kind: 'tcp' as const, host: draft.host, port: draft.port }))
const valid = computed(() => !serviceError(service.value) && (draft.target === 'fallback' || validProxyHostname(draft.domain)))
const ready = computed(() => valid.value && (draft.target === 'fallback' ? model.value.fallback.service === serviceValue(service.value) : model.value.rules.some(rule => rule.id === ruleId.value && rule.hostname?.toLowerCase() === draft.domain.toLowerCase() && !rule.path && rule.service === serviceValue(service.value))))
watch(ready, value => emit('ready', value), { immediate: true })
defineExpose({ hasUnsaved: () => !ready.value && JSON.stringify(draft) !== initialDraft })
watch(() => JSON.stringify(draft), () => { error.value = '' })
function typeChanged() { if (!endpoint && proxyType.value === 'http' && draft.port === '10801') draft.port = '' }
function apply() {
  if (!valid.value) { error.value = serviceError(service.value) || '请填写完整的公网域名'; return }
  if (draft.target === 'fallback' && (model.value.fallback.service !== 'http_status:404' && model.value.fallback.service !== serviceValue(service.value) || ruleId.value) && !window.confirm(ruleId.value ? '确认替换兜底服务？当前代理域名规则及源站覆盖将移入兜底，其他规则保留。' : '确认替换兜底服务？其他规则保留。')) return
  try {
    const next = applyProxy(model.value, draft, { fresh: props.fresh, ruleId: ruleId.value })
    if (draft.target === 'domain') ruleId.value = next.rules.find(rule => rule.hostname === draft.domain && rule.service === serviceValue(service.value))?.id || ''
    else ruleId.value = ''
    model.value = next
  } catch (e) { error.value = e instanceof Error ? e.message : '生成代理规则失败' }
}
</script>

<template>
  <div class="proxy-editor form-stack">
    <label>代理类型<select v-model="proxyType" aria-label="代理类型" :disabled="disabled" @change="typeChanged"><option v-if="endpoint" value="tcp">TCP 代理（协议未指定）</option><option value="socks5">SOCKS5</option><option value="http">HTTP 正向代理</option></select></label>
    <div class="ingress-rule-grid"><label>代理主机<input v-model="draft.host" required spellcheck="false" :disabled="disabled"/></label><label>代理端口<input v-model="draft.port" type="number" min="1" max="65535" step="1" required :disabled="disabled"/></label></div>
    <label>代理路由<select v-model="draft.target" aria-label="代理路由" :disabled="disabled"><option value="domain">指定域名规则</option><option value="fallback">作为兜底</option></select></label>
    <label v-if="draft.target === 'domain'">代理域名<input v-model="draft.domain" required spellcheck="false" :disabled="disabled" placeholder="socks.example.com"/></label>
    <div class="proxy-result"><output class="mono">{{ serviceValue(service) }}</output><span v-if="ready" class="badge succeeded">已应用到草稿</span></div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div class="form-actions"><button type="button" :disabled="disabled || !valid || ready" @click="apply"><Check :size="18"/>应用代理规则</button></div>
    <p v-if="remote" class="meta">本机地址指各个 cloudflared 连接器所在机器。</p>
  </div>
</template>
