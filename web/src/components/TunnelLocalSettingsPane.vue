<script setup lang="ts">
import { computed, reactive, watch } from 'vue'
import { RotateCw, Save } from '@lucide/vue'
import type { Task, TunnelView } from '../types'

const props = defineProps<{ item: TunnelView; disabled: boolean; usable: boolean; submit: (path: string, method?: string, body?: unknown) => Promise<Task | undefined> }>()
const draft = reactive({ revision: props.item.revision, displayName: props.item.displayName || '', protocol: props.item.protocol || 'auto' })
let baseline = JSON.stringify(draft)
const conflict = computed(() => draft.revision !== props.item.revision)
function reload() { Object.assign(draft, { revision: props.item.revision, displayName: props.item.displayName || '', protocol: props.item.protocol || 'auto' }); baseline = JSON.stringify(draft) }
watch(() => props.item, () => { if (JSON.stringify(draft) === baseline || draft.displayName === (props.item.displayName || '') && draft.protocol === props.item.protocol) reload() })
async function save() { await props.submit(`tunnels/${props.item.id}/local-settings`, 'PATCH', { ...draft }) }
async function autoStart(event: Event) { await props.submit(`tunnels/${props.item.id}/autostart`, 'PUT', { revision: props.item.revision, enabled: (event.target as HTMLInputElement).checked }) }
</script>

<template>
  <form class="form-stack" @submit.prevent="save">
    <label>本机显示名<input v-model="draft.displayName" maxlength="128" :disabled="disabled"/></label>
    <label>连接协议<select v-model="draft.protocol" aria-label="连接协议" :disabled="disabled"><option value="auto">自动</option><option value="quic">QUIC</option><option value="http2">HTTP/2</option></select></label>
    <label class="check-label"><input type="checkbox" :checked="item.autoStart" :disabled="disabled" @change="autoStart"/>{{ item.runtimeMode === 'systemd' ? '开机自启' : '随面板启动' }}</label>
    <p v-if="conflict" class="notice">配置版本已变化<button type="button" class="quiet" @click="reload">重新载入</button></p>
    <p v-if="item.restartRequired" class="notice">配置已保存，等待重启生效</p>
    <div class="form-actions"><button :disabled="disabled || conflict"><Save :size="18"/>保存本机设置</button><button type="button" :disabled="disabled || !usable || item.localConfigState !== 'valid'" @click="submit(`tunnels/${item.id}/restart`, 'POST', { revision: item.revision })"><RotateCw :size="18"/>重启</button></div>
  </form>
</template>
