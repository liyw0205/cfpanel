<script setup lang="ts">
import { CircleAlert, CircleCheck, X } from '@lucide/vue'
import { dialogOutlet, dismissToast, pauseToast, resumeToast, toast } from '../feedback'
</script>

<template>
  <Teleport :to="dialogOutlet || 'body'">
    <div v-if="toast" :key="toast.id" class="toast" :class="[toast.kind, { 'dialog-toast': dialogOutlet }]"
      @mouseenter="pauseToast" @mouseleave="resumeToast" @focusin="pauseToast" @focusout="resumeToast">
      <CircleAlert v-if="toast.kind === 'alert'" :size="20" aria-hidden="true"/>
      <CircleCheck v-else :size="20" aria-hidden="true"/>
      <span :role="toast.kind">{{ toast.message }}</span>
      <button type="button" class="icon-button quiet" title="关闭提示" @click="dismissToast"><X :size="16"/></button>
    </div>
  </Teleport>
</template>
