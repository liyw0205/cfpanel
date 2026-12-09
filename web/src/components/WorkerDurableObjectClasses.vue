<script setup lang="ts">
import { computed, watch } from 'vue'
import { Plus, Trash2 } from '@lucide/vue'
import type { WorkerDurableObjectClass } from '../appTypes'
import { validateWorkerDurableObjectClasses } from '../workerDurableObjectClasses.mjs'

const props = defineProps<{ modelValue: WorkerDurableObjectClass[]; reserved: string[]; bindingCount: number; reservedClasses?: string[]; exportsCount?: number; disabled?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [rows: WorkerDurableObjectClass[]]; valid: [value: boolean] }>()
const error = computed(() => validateWorkerDurableObjectClasses(props.modelValue, props.reserved, props.bindingCount, props.reservedClasses, props.exportsCount))
watch(error, value => emit('valid', !value), { immediate: true })
function change(index: number, patch: Partial<WorkerDurableObjectClass>) {
  emit('update:modelValue', props.modelValue.map((row, i) => i === index ? { ...row, ...patch } : row))
}
</script>

<template>
  <div class="form-stack worker-do-classes">
    <div class="section-title"><h3 class="subsection-title">新建 SQLite DO 类</h3><button type="button" class="quiet" :disabled="disabled || modelValue.length + bindingCount >= 100 || modelValue.length + (exportsCount || 0) >= 100" @click="emit('update:modelValue', [...modelValue, { name: '', className: '' }])"><Plus :size="17"/>添加 DO 类</button></div>
    <div v-for="(row, index) in modelValue" :key="index" class="worker-do-class-row">
      <label>新类的绑定名称<input :value="row.name" :disabled="disabled" required maxlength="64" pattern="[A-Za-z_][A-Za-z0-9_]{0,63}" autocomplete="off" spellcheck="false" @input="change(index, { name: ($event.target as HTMLInputElement).value })"/></label>
      <label>导出的 DO 类名<input :value="row.className" :disabled="disabled" required maxlength="128" pattern="[A-Za-z_$][A-Za-z0-9_$]{0,127}" autocomplete="off" spellcheck="false" @input="change(index, { className: ($event.target as HTMLInputElement).value })"/></label>
      <button type="button" class="icon-button quiet danger" :disabled="disabled" title="移除新增 DO 类" :aria-label="`移除第 ${index + 1} 个 DO 类`" @click="emit('update:modelValue', modelValue.filter((_, i) => i !== index))"><Trash2 :size="18"/></button>
    </div>
    <p v-if="error && modelValue.length" class="notice error-notice" role="status">{{ error }}</p>
  </div>
</template>

<style scoped>
.worker-do-classes, .worker-do-class-row label { min-width: 0; }
.worker-do-class-row { display: grid; grid-template-columns: minmax(0,1fr) minmax(0,1fr) 40px; align-items: end; gap: 12px; padding: 12px; border: 1px solid var(--line); border-radius: 8px; }
@media (max-width: 600px) { .worker-do-class-row > label:first-child { grid-column: 1 / -1; } .worker-do-class-row > label:nth-child(2) { grid-column: 1 / 3; } }
</style>
