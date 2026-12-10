<script setup lang="ts">
import { computed } from 'vue'
import type { WorkerObservabilityField, WorkerObservabilityFieldDraft } from '../workerObservability.mjs'
const props = defineProps<{ field: WorkerObservabilityField; row: WorkerObservabilityFieldDraft; disabled: boolean }>()
const textValue = computed({ get: () => String(props.row.value), set: (value: string) => { props.row.value = value } })
</script>

<template>
  <div class="observability-field">
    <div class="observability-field-title">
      <span>{{ field.label }}</span>
      <select v-model="row.mode" :aria-label="`${field.label} 操作`" :disabled="disabled">
        <option value="keep">保留</option><option value="set">设置</option><option v-if="field.nullable" value="null">重置为 null</option>
      </select>
    </div>
    <span v-if="row.mode === 'keep'" class="meta observability-value">{{ row.original }}</span>
    <span v-else-if="row.mode === 'null'" class="meta observability-value">null</span>
    <label v-else-if="field.kind === 'boolean'" class="check-label observability-value"><input v-model="row.value" type="checkbox" :aria-label="field.label" :disabled="disabled"/>启用</label>
    <input v-else-if="field.kind === 'rate'" v-model.number="row.value" type="number" min="0" max="1" step="0.01" :aria-label="field.label" :disabled="disabled"/>
    <select v-else-if="field.kind === 'policy'" v-model="row.value" :aria-label="field.label" :disabled="disabled"><option value="authenticated">authenticated</option><option value="accept">accept</option></select>
    <textarea v-else v-model="textValue" :aria-label="field.label" :disabled="disabled" rows="3" placeholder="每行一个目标" spellcheck="false"/>
  </div>
</template>

<style scoped>
.observability-field { min-width: 0; display: grid; grid-template-rows: auto minmax(40px, auto); gap: 8px; align-content: start; }
.observability-field-title { display: flex; gap: 12px; align-items: center; justify-content: space-between; flex-wrap: wrap; }
.observability-field-title > span { font-size: 14px; line-height: 20px; overflow-wrap: anywhere; }
.observability-field-title > select { width: 136px; max-width: 100%; }
.observability-value { align-self: center; margin: 0; overflow-wrap: anywhere; white-space: pre-wrap; }
</style>
