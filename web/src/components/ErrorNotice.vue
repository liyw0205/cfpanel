<script setup lang="ts">
import { computed } from 'vue'
import { errorMessage } from '../errors'
const props = defineProps<{ error?: string; message?: string }>()
const message = computed(() => props.message || errorMessage(props.error || ''))
</script>
<template>
  <template v-if="error">
    <p class="error" role="alert">{{ message }}</p>
    <details v-if="error !== message"><summary>诊断详情</summary><pre>{{ error }}</pre></details>
  </template>
</template>
