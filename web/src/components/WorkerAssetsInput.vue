<script setup lang="ts">
import { computed, watch } from 'vue'
import type { PagesArtifact, WorkerAssets } from '../appTypes'
import { validateWorkerAssets } from '../workerAssets.mjs'
import PagesArtifactInput from './PagesArtifactInput.vue'

const props = defineProps<{ modelValue?: WorkerAssets; disabled?: boolean; existing?: boolean; existingBinding?: string }>()
const emit = defineEmits<{ 'update:modelValue': [assets: WorkerAssets | undefined]; busy: [busy: boolean]; valid: [valid: boolean] }>()
const enabled = computed({
  get: () => !!props.modelValue,
  set: (value: boolean) => emit('update:modelValue', value ? { artifact: { files: [] }, binding: props.existingBinding ?? 'ASSETS', config: { html_handling: 'auto-trailing-slash', not_found_handling: 'none', run_worker_first: false } } : undefined),
})
const artifact = computed({
  get: () => props.modelValue?.artifact || { files: [] },
  set: (value: PagesArtifact) => { if (props.modelValue) emit('update:modelValue', { ...props.modelValue, artifact: value }) },
})
const binding = computed({
  get: () => props.modelValue?.binding || '',
  set: (value: string) => { if (props.modelValue) emit('update:modelValue', { ...props.modelValue, binding: value }) },
})
function setConfig(key: keyof WorkerAssets['config'], value: string | boolean) {
  if (props.modelValue) emit('update:modelValue', { ...props.modelValue, config: { ...props.modelValue.config, [key]: value } })
}
const invalid = computed(() => validateWorkerAssets(props.modelValue))
watch(invalid, value => emit('valid', !value), { immediate: true })
</script>

<template>
  <div class="form-stack worker-assets-input">
    <label class="check-label"><input v-model="enabled" type="checkbox" :disabled="disabled"/>{{ existing ? '替换静态资源' : '上传静态资源' }}</label>
    <p v-if="!enabled && existing" class="meta">当前静态资源保持不变</p>
    <template v-if="modelValue">
      <PagesArtifactInput v-model="artifact" kind="workers" :disabled="disabled" @busy="emit('busy', $event)"/>
      <label>资源绑定名称<input v-model="binding" maxlength="64" pattern="[A-Za-z_][A-Za-z0-9_]{0,63}" :disabled="disabled" :readonly="existingBinding !== undefined" placeholder="留空不创建代码绑定" autocomplete="off" spellcheck="false"/></label>
      <div class="worker-assets-config">
        <label>HTML 路径<select aria-label="HTML 路径" :value="modelValue.config.html_handling" :disabled="disabled" @change="setConfig('html_handling', ($event.target as HTMLSelectElement).value)"><option value="auto-trailing-slash">自动处理尾斜线</option><option value="force-trailing-slash">始终保留尾斜线</option><option value="drop-trailing-slash">移除尾斜线</option><option value="none">保持原始路径</option></select></label>
        <label>未找到资源<select aria-label="未找到资源" :value="modelValue.config.not_found_handling" :disabled="disabled" @change="setConfig('not_found_handling', ($event.target as HTMLSelectElement).value)"><option value="none">默认 404</option><option value="404-page">使用 404 页面</option><option value="single-page-application">SPA 首页回退</option></select></label>
      </div>
      <label class="check-label"><input type="checkbox" :checked="modelValue.config.run_worker_first" :disabled="disabled" @change="setConfig('run_worker_first', ($event.target as HTMLInputElement).checked)"/>优先运行 Worker</label>
      <p v-if="invalid && artifact.files.length" class="notice error-notice" role="alert">{{ invalid }}</p>
    </template>
  </div>
</template>

<style scoped>
.worker-assets-config { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 12px; }
.worker-assets-config > label { min-width: 0; }
@media (max-width: 600px) { .worker-assets-config { grid-template-columns: minmax(0, 1fr); } }
</style>
