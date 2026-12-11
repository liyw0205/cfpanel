<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Bell, BellRing, FileText } from '@lucide/vue'
import type { TunnelEvent } from '../types'
import EditorDialog from './EditorDialog.vue'
import TunnelEvents from './TunnelEvents.vue'

const props = defineProps<{ items: TunnelEvent[] }>()
const emit = defineEmits<{ logs: [] }>()
const open = ref(false), enabled = ref(false), notice = ref('')
let initialized = false, previous = new Set<string>()
const seen = ref<string[]>([])
try { const value = JSON.parse(localStorage.getItem('cfpanel:tunnel-notifications:seen') || '[]'); if (Array.isArray(value)) seen.value = value.filter(v => typeof v === 'string').slice(0, 100); enabled.value = localStorage.getItem('cfpanel:tunnel-notifications:system') === 'true' } catch {}
const unread = computed(() => props.items.filter(item => !seen.value.includes(item.id)).length)
function read() { seen.value = props.items.map(item => item.id); try { localStorage.setItem('cfpanel:tunnel-notifications:seen', JSON.stringify(seen.value)) } catch {} }
watch(open, value => { if (value) read() })
watch(() => props.items, items => {
  if (initialized && enabled.value && 'Notification' in window && Notification.permission === 'granted') {
    for (const item of items) if (!previous.has(item.id) && !seen.value.includes(item.id)) {
      try { new Notification(`CFPanel · ${item.name}`, { body: item.kind === 'reconnected' ? '隧道连接已恢复' : '隧道远端连接中断', tag: `cfpanel:${item.tunnelId}`, silent: true }) } catch {}
    }
  }
  initialized = true; previous = new Set(items.map(item => item.id)); if (open.value) read()
})
async function toggleSystem(event: Event) {
  const input = event.target as HTMLInputElement, checked = input.checked
  input.checked = enabled.value
  notice.value = ''
  if (checked) {
    if (!('Notification' in window) || !window.isSecureContext) { notice.value = '系统通知需要 HTTPS 或 localhost 环境'; return }
    try { if (await Notification.requestPermission() !== 'granted') { notice.value = '浏览器未允许系统通知'; return } } catch { notice.value = '系统通知暂不可用'; return }
  }
  enabled.value = checked
  input.checked = checked
  try { localStorage.setItem('cfpanel:tunnel-notifications:system', String(checked)) } catch {}
}
</script>
<template>
  <button class="icon-button quiet notification-button" :title="`隧道通知${unread ? `（${unread} 条未读）` : ''}`" aria-label="隧道通知" @click="open = true"><BellRing v-if="unread" :size="18"/><Bell v-else :size="18"/><span v-if="unread" class="notification-dot"></span></button>
  <EditorDialog v-if="open" title="隧道通知" @close="open = false">
    <div class="form-stack"><label class="check-label"><input type="checkbox" :checked="enabled" @change="toggleSystem"/>系统通知</label><p v-if="notice" class="notice">{{ notice }}</p><TunnelEvents :items="items"/><button class="quiet" @click="open = false; emit('logs')"><FileText :size="18"/>查看日志</button></div>
  </EditorDialog>
</template>
