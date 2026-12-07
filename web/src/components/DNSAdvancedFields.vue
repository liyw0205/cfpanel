<script setup lang="ts">
import { dnsAdvancedForms, type DNSAdvancedData, type DNSAdvancedField } from '../dns-advanced'

defineProps<{ type: string }>()
const model = defineModel<DNSAdvancedData>({ required: true })
function update(field: DNSAdvancedField, event: Event) {
  const value = (event.target as HTMLInputElement).value
  model.value[field.key] = typeof field.initial === 'number' && value !== '' ? Number(value) : value
}
</script>

<template>
  <div class="dns-advanced-fields">
  <label v-for="field in dnsAdvancedForms[type] || []" :key="`${type}:${field.key}`" :class="{ 'dns-advanced-wide': !['number', 'select'].includes(field.kind) && field.key !== 'service' }">
    {{ field.label }}
    <select v-if="field.kind === 'select'" :value="model[field.key]" @change="update(field, $event)"><option v-for="option in field.options" :key="option.value" :value="option.value">{{ option.label }}</option></select>
    <textarea v-else-if="field.kind === 'textarea'" :value="model[field.key]" :required="!field.empty" :maxlength="field.maxLength" :placeholder="field.placeholder" rows="3" spellcheck="false" @input="update(field, $event)"/>
    <input v-else :type="field.kind === 'number' ? 'number' : 'text'" :value="model[field.key]" :required="!field.empty" :min="field.min" :max="field.max" :maxlength="field.maxLength" :placeholder="field.placeholder" spellcheck="false" @input="update(field, $event)"/>
  </label>
  </div>
</template>

<style scoped>
.dns-advanced-fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px; }
.dns-advanced-fields label { min-width: 0; }
.dns-advanced-wide { grid-column: 1 / -1; }
</style>
