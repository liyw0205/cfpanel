<script setup lang="ts">
import { computed, reactive, ref, watch, watchPostEffect } from 'vue'
import { readService, serviceError, serviceValue, type ServiceDraft, type ServiceKind } from '../ingressDraft.mjs'

const props = defineProps<{ modelValue: string; fallback?: boolean; disabled?: boolean; windows?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: string] }>()
const draft = reactive<ServiceDraft>(readService(props.modelValue, props.fallback))
const fields = ref<HTMLElement>()
let emitted: string | undefined
watch(() => props.modelValue, value => { if (value !== emitted) Object.assign(draft, readService(value, props.fallback)); emitted = undefined })
const error = computed(() => serviceError(draft))
watchPostEffect(() => {
  const message = error.value
  const field = draft.kind === 'custom' ? 'raw' : draft.kind === 'status' ? 'status' : draft.kind.startsWith('unix') ? 'socket' : serviceError({ ...draft, port: '1' }) ? 'host' : 'port'
  fields.value?.querySelectorAll<HTMLInputElement>('input').forEach(input => input.setCustomValidity(input.dataset.field === field ? message : ''))
})
function commit() { emitted = serviceValue(draft); emit('update:modelValue', emitted) }
function kind(value: ServiceKind) {
  draft.kind = value
  if (!draft.host) draft.host = '127.0.0.1'
  if (value === 'ssh' && !draft.port) draft.port = '22'
  commit()
}
function input(key: 'host' | 'port' | 'socket' | 'status' | 'raw', event: Event) {
  draft[key] = (event.target as HTMLInputElement).value
  commit()
}
</script>

<template>
  <div ref="fields" class="form-stack service-fields">
    <label>服务类型<select :value="draft.kind" aria-label="服务类型" :disabled="disabled" @change="kind(($event.target as HTMLSelectElement).value as ServiceKind)"><option value="http">HTTP 网站</option><option value="https">HTTPS 网站</option><option value="tcp">TCP</option><option value="ssh">SSH</option><option value="unix" :disabled="windows">Unix socket</option><option value="unix+tls" :disabled="windows">Unix TLS socket</option><option v-if="fallback" value="status">固定状态码</option><option value="custom">手动服务地址</option></select></label>
    <label v-if="draft.kind === 'custom'">{{ fallback ? '兜底服务' : '服务地址' }}<input data-field="raw" :value="draft.raw" required spellcheck="false" :disabled="disabled" @input="input('raw', $event)"/></label>
    <label v-else-if="draft.kind === 'status'">状态码<input data-field="status" :value="draft.status" type="number" min="100" max="599" step="1" required :disabled="disabled" @input="input('status', $event)"/></label>
    <label v-else-if="draft.kind === 'unix' || draft.kind === 'unix+tls'">Socket 路径<input data-field="socket" :value="draft.socket" required spellcheck="false" :disabled="disabled" placeholder="/run/app.sock" @input="input('socket', $event)"/></label>
    <div v-else class="ingress-rule-grid"><label>源站主机<input data-field="host" :value="draft.host" required spellcheck="false" :disabled="disabled" placeholder="127.0.0.1" @input="input('host', $event)"/></label><label>源站端口<input data-field="port" :value="draft.port" type="number" min="1" max="65535" step="1" :required="draft.kind === 'tcp' || draft.kind === 'ssh'" :disabled="disabled" @input="input('port', $event)"/></label></div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <output v-else class="meta mono service-preview">{{ modelValue }}</output>
  </div>
</template>
