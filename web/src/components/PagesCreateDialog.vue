<script setup lang="ts">
import { computed, ref } from 'vue'
import { Plus } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import type { Task } from '../types'
import EditorDialog from './EditorDialog.vue'

const props = defineProps<{ accountId: string; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ close: []; changed: [task?: Task, message?: string] }>()
const name = ref(''), branch = ref('main'), confirmName = ref(''), submitting = ref(false)
const busy = computed(() => props.maintenance || submitting.value || props.tasks.some(task => task.targetId === `account:${props.accountId}` && activeTaskStates.includes(task.state)))
const validName = computed(() => /^[a-z0-9](?:[a-z0-9-]{0,56}[a-z0-9])?$/.test(name.value))
async function create() {
  if (busy.value || !validName.value || confirmName.value !== name.value) return
  submitting.value = true
  try {
    const task = await api<Task>(`apps/accounts/${encodeURIComponent(props.accountId)}/pages`, 'POST', { name: name.value, productionBranch: branch.value, confirmName: confirmName.value })
    emit('changed', task, '正在创建 Pages 项目'); emit('close')
  } catch (cause) { reportError(cause) } finally { submitting.value = false }
}
</script>

<template>
  <EditorDialog title="新建 Pages 项目" :busy="busy" @close="emit('close')">
    <form class="form-stack" @submit.prevent="create">
      <label>项目名称<input v-model="name" required maxlength="58" autocomplete="off" spellcheck="false"/></label>
      <label>生产分支<input v-model="branch" required maxlength="128" autocomplete="off" spellcheck="false"/></label>
      <label>输入完整名称确认<input v-model="confirmName" required :placeholder="name" autocomplete="off" spellcheck="false"/></label>
      <button class="primary" :disabled="busy || !validName || !branch || confirmName !== name"><Plus :size="18"/>创建项目</button>
    </form>
  </EditorDialog>
</template>
