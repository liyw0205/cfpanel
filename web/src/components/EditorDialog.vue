<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, useId } from 'vue'
import { X } from '@lucide/vue'
import { dialogOutlet, dismissToast } from '../feedback'

const props = defineProps<{ title: string; busy?: boolean; wide?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const id = useId()
const dialog = ref<HTMLDialogElement>()
const outlet = ref<HTMLElement>()
let previousOutlet: HTMLElement | null = null

function close() {
  if (!props.busy) emit('close')
}

onMounted(() => {
  dismissToast()
  previousOutlet = dialogOutlet.value
  dialogOutlet.value = outlet.value ?? null
  dialog.value?.showModal()
})

onBeforeUnmount(() => {
  dialogOutlet.value = previousOutlet?.isConnected ? previousOutlet : null
  dialog.value?.close()
})
</script>

<template>
  <dialog ref="dialog" class="editor-dialog" :class="{'wide-dialog':wide}" :aria-labelledby="id" @cancel.prevent="close"
    @click="($event.target === dialog) && close()">
    <header class="editor-heading">
      <h2 :id="id">{{ title }}</h2>
      <button class="icon-button quiet" type="button" title="关闭" :disabled="busy" @click="close"><X :size="19"/></button>
    </header>
    <div ref="outlet" class="dialog-feedback"></div>
    <div class="editor-body"><slot/></div>
  </dialog>
</template>
