<script setup lang="ts">
import { workerObservabilityFields, workerObservabilityGroups, type WorkerObservabilityDraft } from '../workerObservability.mjs'
import WorkerObservabilityField from './WorkerObservabilityField.vue'
defineProps<{ editable: boolean }>()
const draft = defineModel<WorkerObservabilityDraft>({ required: true })
</script>

<template>
  <div class="observability-settings">
    <label class="observability-operation">Observability 操作<select v-model="draft.mode" aria-label="Observability 操作" :disabled="!editable"><option value="keep">保留</option><option value="set">设置</option><option value="null">重置为 null</option></select></label>
    <p v-if="!editable" class="meta">当前 Observability 含未支持的字段，保留原配置。</p>
    <template v-if="draft.mode !== 'null'">
      <div class="observability-fields">
        <WorkerObservabilityField v-for="field in workerObservabilityFields" :key="field.key" :field="field" :row="draft.fields[field.key]!" :disabled="!editable || draft.mode !== 'set'"/>
      </div>
      <section v-for="group in workerObservabilityGroups" :key="group.key" class="observability-group">
        <div class="observability-group-title"><h4>{{ group.label }}</h4><select v-model="draft.groups[group.key]!.mode" :aria-label="`${group.label} 操作`" :disabled="!editable || draft.mode !== 'set'"><option value="keep">保留</option><option value="set">设置</option><option value="null">重置为 null</option></select></div>
        <span v-if="draft.groups[group.key]!.mode === 'null'" class="meta">null</span>
        <div v-else class="observability-fields">
          <WorkerObservabilityField v-for="field in group.fields" :key="field.key" :field="field" :row="draft.groups[group.key]!.fields[field.key]!" :disabled="!editable || draft.mode !== 'set' || draft.groups[group.key]!.mode !== 'set'"/>
        </div>
      </section>
    </template>
  </div>
</template>

<style scoped>
.observability-settings { display: grid; gap: 16px; min-width: 0; }
.observability-operation { max-width: 320px; }
.observability-fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px 24px; }
.observability-group { display: grid; gap: 12px; border-top: 1px solid var(--line); padding-top: 16px; }
.observability-group-title { display: flex; gap: 12px; align-items: center; justify-content: space-between; flex-wrap: wrap; }
.observability-group-title h4 { font-size: 16px; line-height: 24px; margin: 0; }
.observability-group-title select { width: 160px; max-width: 100%; }
@media (max-width: 600px) { .observability-fields { grid-template-columns: minmax(0, 1fr); } }
</style>
