<script setup lang="ts">
import { ref } from 'vue'
import { ArrowDown, ArrowUp, Copy, Plus, X } from '@lucide/vue'
import type { IngressConfig, IngressRule } from '../types'
import { copyIngressRule, newIngressRule } from '../ingressDraft.mjs'
import IngressRuleFields from './IngressRuleFields.vue'
import IngressServiceEditor from './IngressServiceEditor.vue'
import OriginSettings from './OriginSettings.vue'

const model = defineModel<IngressConfig>({ required: true })
defineProps<{ disabled?: boolean; remote?: boolean; windows?: boolean; matchedRule?: string; matchedFallback?: boolean }>()
const manual = ref(false)
function update(index: number, patch: Partial<IngressRule>) { model.value = { ...model.value, rules: model.value.rules.map((rule, i) => i === index ? { ...rule, ...patch } : rule) } }
function add(index?: number) {
  if (model.value.rules.length >= 63) return
  const rules = [...model.value.rules]
  if (index === undefined) rules.push(newIngressRule())
  else rules.splice(index + 1, 0, copyIngressRule(rules[index]))
  model.value = { ...model.value, rules }
}
function remove(index: number) { model.value = { ...model.value, rules: model.value.rules.filter((_, i) => i !== index) } }
function move(index: number, delta: number) { const rules = [...model.value.rules], next = index + delta; if (next < 0 || next >= rules.length) return; [rules[index], rules[next]] = [rules[next], rules[index]]; model.value = { ...model.value, rules } }
function fallback(service: string) { const value = { ...model.value.fallback, service }; if (service.startsWith('http_status:')) delete value.originRequest; model.value = { ...model.value, fallback: value } }
</script>

<template>
  <div class="ingress-editor">
    <div class="section-title"><h3>匹配规则</h3><div class="row"><div class="segmented" role="group" aria-label="规则编辑方式"><button type="button" :aria-pressed="!manual" :disabled="disabled" @click="manual = false">可视化</button><button type="button" :aria-pressed="manual" :disabled="disabled" @click="manual = true">手动</button></div><button type="button" :disabled="disabled || model.rules.length >= 63" @click="add()"><Plus :size="18"/>添加规则</button></div></div>
    <details v-for="(rule, index) in model.rules" :key="rule.id" class="ingress-rule" :class="{ 'matched-rule': matchedRule === rule.id }" :open="manual || index === 0 || (!rule.hostname && !rule.path)">
      <summary class="ingress-rule-heading"><span class="rule-summary"><strong>规则 {{ index + 1 }}</strong><span class="meta">{{ rule.hostname || rule.path || '未配置匹配条件' }}</span><span class="mono meta">{{ rule.service }}</span></span><span class="row"><button type="button" class="icon-button quiet" title="上移" aria-label="上移" :disabled="disabled || index === 0" @click.stop.prevent="move(index, -1)"><ArrowUp :size="18"/></button><button type="button" class="icon-button quiet" title="下移" aria-label="下移" :disabled="disabled || index === model.rules.length - 1" @click.stop.prevent="move(index, 1)"><ArrowDown :size="18"/></button><button type="button" class="icon-button quiet" title="复制规则" aria-label="复制规则" :disabled="disabled || model.rules.length >= 63" @click.stop.prevent="add(index)"><Copy :size="18"/></button><button type="button" class="icon-button quiet" title="删除规则" aria-label="删除规则" :disabled="disabled" @click.stop.prevent="remove(index)"><X :size="18"/></button></span></summary>
      <div class="rule-fields"><IngressRuleFields :rule="rule" :manual="manual" :disabled="disabled" :remote="remote" :windows="windows" @change="update(index, $event)"/></div>
    </details>
    <div class="ingress-fallback" :class="{ 'matched-rule': matchedFallback }"><h3>兜底规则</h3><label v-if="manual">兜底服务<input :value="model.fallback.service" required :disabled="disabled" @input="fallback(($event.target as HTMLInputElement).value)"/></label><IngressServiceEditor v-else :model-value="model.fallback.service" fallback :disabled="disabled" :windows="windows" @update:model-value="fallback"/><OriginSettings v-if="!model.fallback.service.startsWith('http_status:')" :model-value="model.fallback.originRequest" override :remote="remote" @update:model-value="model = { ...model, fallback: { ...model.fallback, originRequest: $event } }"/></div>
  </div>
</template>
