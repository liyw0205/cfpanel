<script setup lang="ts">
import { Unlink } from '@lucide/vue'
import type { SourceBuildReceipt } from '../sourceBuildTypes'
defineProps<{ receipt?: SourceBuildReceipt; disabled?: boolean }>()
const emit = defineEmits<{ clear: [] }>()
</script>

<template>
  <div v-if="receipt" class="section-title build-association"><span class="meta">已关联构建 {{ receipt.buildId }}<template v-if="receipt.origin?.commit"> · {{ receipt.origin.commit.slice(0, 12) }}</template></span><button type="button" class="icon-button quiet" title="移除构建来源关联" aria-label="移除构建来源关联" :disabled="disabled" @click="emit('clear')"><Unlink :size="18"/></button></div>
</template>

<style scoped>
.build-association { overflow-wrap: anywhere; }
.build-association span { min-width: 0; }
</style>
