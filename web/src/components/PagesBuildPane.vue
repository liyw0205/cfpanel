<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Check, RefreshCw, Save } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import { activeTaskStates } from '../taskFeedback'
import { pagesBuildChange, validatePagesBuildDraft } from '../pagesBuild.mjs'
import type { PagesBuildSettings, PagesSnapshot } from '../appTypes'
import type { Task } from '../types'

const props = defineProps<{ accountId: string; projectName: string; tasks: Task[]; maintenance?: boolean }>()
const emit = defineEmits<{ changed: [task?: Task, message?: string]; busy: [value: boolean]; recordChanged: [] }>()
const snapshot = ref<PagesSnapshot>(), draft = ref<PagesBuildSettings>()
const reading = ref(false), submitting = ref(false), pending = ref(false), failed = ref(false), saved = ref(false), taskId = ref('')
const confirmation = ref(''), accepting = ref(false), acknowledged = ref(false)
const base = `apps/accounts/${encodeURIComponent(props.accountId)}/pages/${encodeURIComponent(props.projectName)}`
const busy = computed(() => !!props.maintenance || reading.value || submitting.value || pending.value)
const record = computed(() => snapshot.value?.record), project = computed(() => snapshot.value?.project), original = computed(() => project.value?.build)
const unresolved = computed(() => record.value?.pagesConfigIntent)
const editable = computed(() => record.value && ['ready', 'failed'].includes(record.value.status || '') && record.value.pages?.projectId === project.value?.id && original.value?.editable && !unresolved.value && !record.value.pagesDomainIntent && !record.value.pagesDeleteIntent)
const validation = computed(() => draft.value && original.value ? validatePagesBuildDraft(draft.value, original.value) : '正在读取构建设置')
const task = computed(() => props.tasks.find(item => item.taskId === taskId.value))
let disposed = false
const controller = new AbortController(), finished = new Set<string>()
watch(() => reading.value || submitting.value || pending.value, value => emit('busy', value), { immediate: true })

async function load() {
  reading.value = true
  try {
    const result = await api<PagesSnapshot>(`${base}/build`, 'GET', undefined, undefined, controller.signal)
    if (disposed) return
    snapshot.value = { ...result, project: result.project || project.value }
    if (result.project?.build) draft.value = { ...result.project.build }
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { reading.value = false }
}
async function finish(result: Task) {
  if (disposed || finished.has(result.taskId)) return
  finished.add(result.taskId); pending.value = false
  failed.value = result.state !== 'succeeded' && !result.result?.verifyRequired
  saved.value = result.result?.buildSaved === true
  if (result.state === 'succeeded' || result.result?.verifyRequired) { await load(); emit('recordChanged') }
  if (result.kind !== 'apps.pages.refresh' && (result.state === 'succeeded' || result.result?.verifyRequired) && snapshot.value?.cacheMiss) setTimeout(() => { if (!disposed) void start('refresh', true) }, 0)
}
async function start(action: 'save' | 'refresh' | 'acknowledge', automatic = false) {
  if (busy.value || action === 'save' && (!editable.value || validation.value || confirmation.value !== props.projectName)) return
  submitting.value = true; failed.value = false; saved.value = false
  try {
    const body = action === 'refresh' ? { automatic } : { confirmName: confirmation.value, revision: record.value?.revision, fingerprint: project.value?.fingerprint, ...(action === 'save' ? pagesBuildChange(draft.value!, original.value!) : {}) }
    const result = await api<Task>(action === 'refresh' ? `${base}/refresh` : action === 'save' ? `${base}/build` : `${base}/build/acknowledge`, 'POST', body)
    taskId.value = result.taskId; pending.value = activeTaskStates.includes(result.state)
    confirmation.value = ''; accepting.value = false; acknowledged.value = false
    emit('changed', result, automatic ? undefined : { save: '正在保存 Pages 构建设置', refresh: '正在读取 Pages 构建设置', acknowledge: '正在确认当前构建设置' }[action])
    if (!pending.value) await finish(result)
  } catch (cause) { if (!disposed) { failed.value = true; reportError(cause) } }
  finally { submitting.value = false }
}
watch(task, result => { if (result && !activeTaskStates.includes(result.state)) void finish(result) })
onMounted(async () => { await load(); if (snapshot.value?.cacheMiss || snapshot.value?.stale) void start('refresh', true) })
onUnmounted(() => { disposed = true; controller.abort(); draft.value = undefined; emit('busy', false) })
</script>

<template>
  <div class="form-stack pages-build-pane">
    <div class="section-title"><h3 class="subsection-title">Git 构建设置</h3><button type="button" class="icon-button quiet" aria-label="重新读取构建设置" title="重新读取构建设置" :disabled="busy" @click="start('refresh')"><RefreshCw :size="18"/></button></div>
    <dl v-if="project" class="worker-detail-grid"><div><dt>仓库</dt><dd>{{ original?.repository || project.source }}</dd></div><div><dt>生产分支</dt><dd>{{ project.productionBranch }}</dd></div></dl>
    <p v-if="failed" class="meta">构建设置暂未更新，草稿已保留；详情见日志。</p>
    <p v-if="saved" class="notice" role="status">构建设置已保存，下一次构建生效；当前部署未改变。</p>
    <p v-if="!record" class="notice">此项目尚未接管。</p>
    <p v-else-if="record.pagesDomainIntent || record.pagesDeleteIntent" class="notice">其他操作仍待核验，暂不能修改构建设置。</p>
    <template v-if="unresolved">
      <p class="notice">{{ unresolved.buildWrite ? '构建设置' : '环境配置' }}仍待核验，不会重新提交变更。</p>
      <button v-if="!accepting" type="button" class="quiet" :disabled="busy" @click="accepting = true"><Check :size="18"/>核对并接受当前设置</button>
      <form v-else class="form-stack" @submit.prevent="start('acknowledge')"><label class="check-label"><input v-model="acknowledged" type="checkbox" :disabled="busy"/>已核对远端设置，接受当前状态，不重新提交变更</label><label>输入 Pages 名称确认<input v-model="confirmation" :placeholder="projectName" :disabled="busy" autocomplete="off" spellcheck="false"/></label><button class="primary" :disabled="busy || !acknowledged || confirmation !== projectName"><Check :size="18"/>确认当前构建设置</button></form>
    </template>
    <p v-if="original && !original.editable" class="notice">构建设置包含未支持的字段，保持只读。</p>
    <form v-if="draft" class="form-stack" @submit.prevent="start('save')"><fieldset class="settings-fields form-stack" :disabled="busy || !editable">
      <label>构建命令<textarea v-model="draft.command" rows="3" maxlength="4096" autocomplete="off" spellcheck="false"/></label>
      <div class="worker-detail-grid"><label>仓库根目录<input v-model="draft.root" maxlength="1024" placeholder="/" autocomplete="off" spellcheck="false"/></label><label>构建输出目录<input v-model="draft.output" maxlength="1024" autocomplete="off" spellcheck="false"/></label></div>
      <label v-if="draft.caching !== undefined" class="check-label"><input v-model="draft.caching" type="checkbox"/>启用构建缓存</label>
      <label>输入完整项目名称确认构建设置<input v-model="confirmation" :placeholder="projectName" autocomplete="off" spellcheck="false"/></label>
      <div class="form-actions"><button class="primary" :disabled="!!validation || confirmation !== projectName"><Save :size="18"/>保存构建设置</button></div>
      <p v-if="validation && validation !== '未选择构建变更'" class="meta">{{ validation }}</p>
    </fieldset></form>
  </div>
</template>
