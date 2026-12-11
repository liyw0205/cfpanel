<script setup lang="ts">
import { computed } from 'vue'
import type { OriginRequest } from '../types'

const props = defineProps<{ modelValue?: OriginRequest; override?: boolean; remote?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: OriginRequest] }>()
const value = computed(() => props.modelValue || {})
type TextKey = 'httpHostHeader' | 'originServerName'
function set(key: keyof OriginRequest, next: string | boolean | undefined) {
  const updated = { ...value.value, [key]: next }
  if (next === undefined) delete updated[key]
  emit('update:modelValue', updated)
}
function textMode(key: TextKey) { return value.value[key] === undefined ? 'inherit' : value.value[key] === '' ? 'default' : 'custom' }
function changeMode(key: TextKey, mode: string) { set(key, mode === 'inherit' ? undefined : mode === 'default' ? '' : 'localhost') }
function textInput(key: TextKey, event: Event) { const text = (event.target as HTMLInputElement).value; set(key, text || (props.override ? '' : undefined)) }
function timeout(key: 'connectTimeout' | 'tlsTimeout', event: Event) { const seconds = (event.target as HTMLInputElement).value; set(key, seconds ? `${seconds}s` : undefined) }
async function uploadCA(event: Event) {
  const input = event.target as HTMLInputElement, file = input.files?.[0]
  if (!file) return
  if (file.size > 16384) { input.setCustomValidity('CA 文件不能超过 16 KiB'); input.reportValidity(); input.value = ''; return }
  input.setCustomValidity('')
  try { set('caPem', await file.text()) } catch { input.setCustomValidity('读取 CA 文件失败'); input.reportValidity() }
  input.value = ''
}
</script>

<template>
  <details class="ingress-import origin-settings">
    <summary>{{ override ? '源站覆盖设置' : '高级源站设置' }}</summary>
    <div class="form-stack">
      <div v-for="field in [{ key: 'httpHostHeader' as const, name: 'HTTP Host' }, { key: 'originServerName' as const, name: 'TLS SNI' }]" :key="field.key" class="form-stack">
        <label v-if="override">{{ field.name }} 设置<select :value="textMode(field.key)" @change="changeMode(field.key, ($event.target as HTMLSelectElement).value)"><option value="inherit">继承隧道默认值</option><option value="default">使用源站地址</option><option value="custom">指定主机名</option></select></label>
        <label v-if="!override || textMode(field.key) === 'custom'">{{ field.name }}<input :value="value[field.key] || ''" maxlength="253" spellcheck="false" :placeholder="override ? '主机名' : '默认使用源站地址'" @input="textInput(field.key, $event)"/></label>
      </div>
      <label>源站证书校验<select :value="value.noTLSVerify === undefined ? 'inherit' : value.noTLSVerify ? 'skip' : 'verify'" @change="set('noTLSVerify', ($event.target as HTMLSelectElement).value === 'inherit' ? undefined : ($event.target as HTMLSelectElement).value === 'skip')"><option value="inherit">{{ override ? '继承隧道默认值' : '默认校验' }}</option><option value="verify">校验证书</option><option value="skip">跳过校验</option></select></label>
      <div v-if="!remote" class="form-stack">
        <label>CA 证书<select :value="value.caPem === undefined ? 'inherit' : value.caPem ? 'custom' : 'system'" @change="set('caPem', ($event.target as HTMLSelectElement).value === 'inherit' ? undefined : '')"><option value="inherit">{{ override ? '继承隧道默认值' : '系统信任链' }}</option><option value="system">使用系统信任链</option><option v-if="value.caPem" value="custom">已载入自定义 CA</option></select></label>
        <label>上传 CA<input type="file" accept=".pem,.crt,.cer" @change="uploadCA"/></label>
        <p v-if="value.caPem" class="meta">已载入 {{ value.caPem.length }} 字符</p>
      </div>
      <div class="ingress-rule-grid">
        <label>连接超时（秒）<input type="number" min="1" max="300" step="1" :value="value.connectTimeout ? Number.parseInt(value.connectTimeout) : ''" :placeholder="override ? '继承默认值' : '30'" @input="timeout('connectTimeout', $event)"/></label>
        <label>TLS 超时（秒）<input type="number" min="1" max="300" step="1" :value="value.tlsTimeout ? Number.parseInt(value.tlsTimeout) : ''" :placeholder="override ? '继承默认值' : '10'" @input="timeout('tlsTimeout', $event)"/></label>
      </div>
    </div>
  </details>
</template>
