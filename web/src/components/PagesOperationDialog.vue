<script setup lang="ts">
import { computed, ref } from 'vue'
import { Play, RotateCcw, Undo2 } from '@lucide/vue'
import type { PagesDeployment, PagesProject, WorkerRecord } from '../appTypes'
import type { Task } from '../types'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import EditorDialog from './EditorDialog.vue'

const props = defineProps<{ accountId: string; project: PagesProject; record?: WorkerRecord; action: 'trigger' | 'retry' | 'rollback'; target?: PagesDeployment; maintenance?: boolean }>()
const emit = defineEmits<{ close: []; changed: [task: Task, message?: string]; busy: [value: boolean] }>()
const confirmation = ref(''), environment = ref('preview'), branch = ref(''), submitting = ref(false)
const title = computed(() => ({ trigger: '部署 Git 分支', retry: '重试部署', rollback: '回滚生产部署' }[props.action]))
const targetBranch = computed(() => props.action === 'trigger' ? environment.value === 'production' ? props.project.productionBranch : branch.value.trim() : props.target?.deployment_trigger?.metadata?.branch || '')
const targetEnvironment = computed(() => props.action === 'trigger' ? environment.value : props.target?.environment || '')
const blocked = computed(() => props.maintenance || submitting.value || !props.record || !['ready', 'failed'].includes(props.record.status || '') || props.record.pages?.projectId !== props.project.id || props.record.pagesConfigIntent || props.record.pagesDomainIntent || props.record.pagesDeleteIntent)
const valid = computed(() => confirmation.value === props.project.name && !!targetBranch.value && new TextEncoder().encode(targetBranch.value).length <= 128 && !/[\r\n\t\0]/.test(targetBranch.value) && (targetBranch.value === props.project.productionBranch) === (targetEnvironment.value === 'production'))
async function submit() {
  if (blocked.value || !valid.value) return
  submitting.value = true; emit('busy', true)
  try {
    const body = { confirmName: confirmation.value, revision: props.record!.revision, fingerprint: props.project.fingerprint, action: props.action, branch: targetBranch.value, environment: targetEnvironment.value, ...(props.target ? { targetDeploymentId: props.target.id, commitHash: props.target.deployment_trigger?.metadata?.commit_hash || '' } : {}) }
    const task = await api<Task>(`apps/accounts/${encodeURIComponent(props.accountId)}/pages/${encodeURIComponent(props.project.name)}/operation`, 'POST', body)
    emit('changed', task, `正在${title.value}`)
    if (activeTaskStates.includes(task.state) || task.state === 'succeeded' || task.result?.verifyRequired) emit('close')
  } catch (cause) { reportError(cause) }
  finally { submitting.value = false; emit('busy', false) }
}
</script>

<template>
  <EditorDialog :title="title" :busy="!!maintenance || submitting" @close="emit('close')">
    <form class="form-stack" @submit.prevent="submit">
      <dl class="worker-detail-grid"><div><dt>项目</dt><dd>{{ project.name }}</dd></div><div v-if="target"><dt>目标部署</dt><dd class="mono">{{ target.id }}</dd></div><div v-if="target"><dt>分支</dt><dd>{{ targetBranch }}</dd></div><div v-if="target"><dt>提交</dt><dd class="mono">{{ target.deployment_trigger?.metadata?.commit_hash || '无' }}</dd></div></dl>
      <template v-if="action === 'trigger'">
        <label>部署环境<select v-model="environment" :disabled="!!blocked"><option value="preview">预览</option><option value="production">生产</option></select></label>
        <label>Git 分支<input v-if="environment === 'production'" :value="project.productionBranch" disabled/><input v-else v-model="branch" :disabled="!!blocked" maxlength="128" autocomplete="off" spellcheck="false"/></label>
        <p class="notice">部署所选分支的最新提交，使用当前构建设置与对应环境配置。</p>
      </template>
      <p v-else-if="action === 'retry'" class="notice">重新构建所选提交。当前构建设置和环境配置可能与原部署不同。</p>
      <p v-else class="notice">生产入口将切换到此成功部署。项目配置及 KV、D1、R2 中的数据不会回滚。</p>
      <label>输入完整项目名称确认<input v-model="confirmation" :disabled="!!blocked" :placeholder="project.name" autocomplete="off" spellcheck="false"/></label>
      <div class="form-actions"><button class="primary" :disabled="!!blocked || !valid"><Play v-if="action === 'trigger'" :size="18"/><Undo2 v-else-if="action === 'rollback'" :size="18"/><RotateCcw v-else :size="18"/>{{ title }}</button></div>
    </form>
  </EditorDialog>
</template>
