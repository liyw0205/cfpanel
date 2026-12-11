<script setup lang="ts">
import type { TunnelEvent } from '../types'
defineProps<{ items: TunnelEvent[] }>()
</script>
<template>
  <div class="tunnel-events">
    <p v-if="!items.length" class="empty">暂无连接事件</p>
    <article v-for="item in items" :key="item.id" class="tunnel-event">
      <div class="section-title"><strong>{{ item.name }}</strong><span class="badge" :class="item.kind === 'reconnected' ? 'succeeded' : 'failed'">{{ item.kind === 'reconnected' ? '连接已恢复' : '远端连接中断' }}</span></div>
      <time class="meta">{{ new Date(item.at).toLocaleString() }}</time><div class="meta mono">{{ item.tunnelId }}</div>
    </article>
  </div>
</template>
