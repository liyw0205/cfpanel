<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Copy } from '@lucide/vue'
import type { IngressConfig } from '../types'
import { accessTCPCommand, validProxyHostname } from '../ingressDraft.mjs'
import { copyText } from '../clipboard'

const props = defineProps<{ ingress: IngressConfig; domains?: string[] }>()
const options = computed(() => [...props.ingress.rules.filter(rule => /^(tcp|ssh):\/\//.test(rule.service)).map(rule => ({ id: rule.id, name: rule.hostname || rule.path || rule.id, hostname: rule.hostname || '', service: rule.service })), ...(/^(tcp|ssh):\/\//.test(props.ingress.fallback.service) ? [{ id: '', name: '兜底规则', hostname: '', service: props.ingress.fallback.service }] : [])])
const selected = ref(options.value[0]?.id || ''), hostname = ref(''), port = ref('10802'), proxyType = ref('tcp'), copied = ref(false), error = ref('')
const item = computed(() => options.value.find(option => option.id === selected.value))
const domains = computed(() => Array.from(new Set([item.value?.hostname || '', ...(props.domains || [])])).filter(validProxyHostname))
watch(() => item.value?.id, () => { hostname.value = domains.value.length === 1 ? domains.value[0] : ''; copied.value = false }, { immediate: true })
const command = computed(() => accessTCPCommand(hostname.value, port.value))
watch(command, () => { copied.value = false; error.value = '' })
async function copy() { if (command.value) { copied.value = await copyText(command.value); if (!copied.value) error.value = '复制失败' } }
</script>

<template>
  <div class="form-stack">
    <h3>客户端访问</h3>
    <p v-if="!options.length" class="empty">没有已保存的 TCP 或 SSH 路由</p>
    <template v-else>
      <label>访问规则<select v-model="selected" aria-label="访问规则"><option v-for="option in options" :key="option.id" :value="option.id">{{ option.name }} · {{ option.service }}</option></select></label>
      <label>公网域名<input v-model="hostname" :list="'access-domains'" spellcheck="false" placeholder="socks.example.com"/></label><datalist id="access-domains"><option v-for="domain in domains" :key="domain" :value="domain"/></datalist>
      <div class="ingress-rule-grid"><label>客户端代理类型<select v-model="proxyType" aria-label="客户端代理类型"><option value="socks5">SOCKS5</option><option value="http">HTTP 代理</option><option value="tcp">TCP / SSH</option></select></label><label>客户端监听端口<input v-model="port" type="number" min="1" max="65535" step="1"/></label></div>
      <div v-if="command" class="access-command"><code>{{ command }}</code><button type="button" class="icon-button quiet" title="复制连接命令" aria-label="复制连接命令" @click="copy"><Copy :size="18"/></button></div>
      <p v-if="copied" class="meta" role="status">连接命令已复制</p><p v-if="error" class="error" role="alert">{{ error }}</p>
      <p class="meta">{{ proxyType === 'socks5' ? 'SOCKS5' : proxyType === 'http' ? 'HTTP 代理' : 'TCP / SSH' }}客户端地址：<code>127.0.0.1:{{ port || '10802' }}</code>。在客户端机器运行连接命令，认证沿用原代理服务与 Cloudflare Access 策略；此方式不支持 UDP。</p>
    </template>
  </div>
</template>
