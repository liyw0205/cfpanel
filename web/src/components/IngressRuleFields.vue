<script setup lang="ts">
import { computed, ref, watch, watchPostEffect } from 'vue'
import type { IngressRule } from '../types'
import { pathValue, readPath } from '../ingressDraft.mjs'
import IngressServiceEditor from './IngressServiceEditor.vue'
import OriginSettings from './OriginSettings.vue'

const props = defineProps<{ rule: IngressRule; manual: boolean; disabled?: boolean; remote?: boolean; windows?: boolean }>()
const emit = defineEmits<{ change: [patch: Partial<IngressRule>] }>()
const matchMode = ref(props.rule.path ? props.rule.hostname ? 'both' : 'path' : 'domain')
const path = ref(readPath(props.rule.path))
const pathInput = ref<HTMLInputElement>()
let ownPath: string | undefined, ownMatch: string | undefined
watch(() => props.rule.path, value => { if (value !== ownPath) path.value = readPath(value); ownPath = undefined })
watch(() => [props.rule.hostname, props.rule.path], () => {
  const signature = JSON.stringify([props.rule.hostname, props.rule.path])
  if (signature !== ownMatch) matchMode.value = props.rule.path ? props.rule.hostname ? 'both' : 'path' : 'domain'
  ownMatch = undefined
})
const pathError = computed(() => !props.manual && path.value.mode !== 'any' && path.value.mode !== 'regex' && !path.value.value.startsWith('/') ? '路径必须以 / 开头' : '')
watchPostEffect(() => pathInput.value?.setCustomValidity(pathError.value))
function change(patch: Partial<IngressRule>) {
  ownMatch = JSON.stringify([patch.hostname ?? props.rule.hostname, patch.path ?? props.rule.path])
  emit('change', patch)
}
function matching(value: string) {
  matchMode.value = value
  if (value === 'domain') { ownPath = ''; path.value = readPath(''); change({ path: '' }) }
  else {
    if (path.value.mode === 'any') path.value = { mode: 'prefix', value: '/' }
    ownPath = pathValue(path.value.mode, path.value.value)
    change({ path: ownPath, ...(value === 'path' ? { hostname: '' } : {}) })
  }
}
function updatePath() {
  ownPath = pathValue(path.value.mode, path.value.value)
  change({ path: ownPath })
}
</script>

<template>
  <div class="form-stack">
    <template v-if="manual">
      <div class="ingress-rule-grid"><label>Hostname<input :value="rule.hostname" spellcheck="false" :disabled="disabled" placeholder="app.example.com 或 *.example.com" @input="change({ hostname: ($event.target as HTMLInputElement).value })"/></label><label>Path 正则<input :value="rule.path" spellcheck="false" :disabled="disabled" @input="change({ path: ($event.target as HTMLInputElement).value })"/></label></div>
      <label>服务地址<input :value="rule.service" required spellcheck="false" :disabled="disabled" @input="change({ service: ($event.target as HTMLInputElement).value })"/></label>
    </template>
    <template v-else>
      <label>匹配条件<select :value="matchMode" aria-label="匹配条件" :disabled="disabled" @change="matching(($event.target as HTMLSelectElement).value)"><option value="domain">域名</option><option value="both">域名和路径</option><option value="path">仅路径</option></select></label>
      <label v-if="matchMode !== 'path'">Hostname<input :value="rule.hostname" required spellcheck="false" :disabled="disabled" placeholder="app.example.com 或 *.example.com" @input="change({ hostname: ($event.target as HTMLInputElement).value })"/></label>
      <template v-if="matchMode !== 'domain'">
        <label>路径匹配<select v-model="path.mode" aria-label="路径匹配" :disabled="disabled" @change="updatePath()"><option value="exact">完全匹配</option><option value="prefix">目录前缀</option><option value="regex">自定义正则</option></select></label>
        <label>{{ path.mode === 'regex' ? 'Path 正则' : '路径' }}<input ref="pathInput" v-model="path.value" required spellcheck="false" :disabled="disabled" :placeholder="path.mode === 'regex' ? '^/api/.*' : '/api'" @input="updatePath()"/></label>
        <p v-if="pathError" class="error" role="alert">{{ pathError }}</p>
      </template>
      <IngressServiceEditor :model-value="rule.service" :disabled="disabled" :windows="windows" @update:model-value="change({ service: $event })"/>
    </template>
    <OriginSettings :model-value="rule.originRequest" override :remote="remote" @update:model-value="change({ originRequest: $event })"/>
  </div>
</template>
