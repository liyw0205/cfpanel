<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ArrowUpCircle, ExternalLink, GitCompare, Hammer, RefreshCw, Settings2 } from '@lucide/vue'
import { notify, reportError } from '../feedback'
import { candidateLabel, githubSource, sourceKey, sourceUpdateLabel } from '../sourceUpdates'
import { sourceUpdates } from '../sourceUpdateStore'
import type { GitHubSelection, SourceOrigin, SourceUpdateCandidate } from '../sourceBuildTypes'
import EditorDialog from './EditorDialog.vue'

const props = defineProps<{ origin?: SourceOrigin; canSelect?: boolean; configure?: boolean; disabled?: boolean }>()
const emit = defineEmits<{ select: [value: GitHubSelection]; configure: [] }>()
const open = ref(false), now = ref(Date.now()), acknowledged = ref(false)
const origin = computed(() => githubSource(props.origin) ? props.origin : undefined)
const key = computed(() => origin.value ? sourceKey(origin.value) : '')
const result = computed(() => sourceUpdates.results.value[key.value])
const checking = computed(() => !!sourceUpdates.checking.value[key.value])
const label = computed(() => checking.value && !result.value?.checkedAt ? '正在检查上游' : sourceUpdateLabel(result.value))
const retryBlocked = computed(() => checking.value || !!result.value && now.value < Date.parse(result.value.retryAfter))
let release: (() => void) | undefined, timer: ReturnType<typeof setInterval> | undefined
let disposed = false
function automatic() {
  now.value = Date.now()
  if (document.visibilityState === 'visible' && origin.value && !props.disabled) void sourceUpdates.refresh(origin.value)
}
watch(key, () => { release?.(); release = origin.value ? sourceUpdates.subscribe(origin.value) : undefined; open.value = false; acknowledged.value = false; automatic() }, { immediate: true })
watch(() => props.disabled, automatic)
async function refresh() {
  if (!origin.value || retryBlocked.value) return
  const expected = key.value
  await sourceUpdates.refresh(origin.value, true)
  if (disposed || key.value !== expected) return
  now.value = Date.now()
  if (result.value?.error) reportError(result.value.error)
  else notify('上游检查已完成')
}
function choose(candidate: SourceUpdateCandidate) {
  if (!origin.value || !props.canSelect || props.disabled || result.value?.error || candidate.error || !candidate.commit || !['ahead', 'diverged'].includes(candidate.comparison || '') || candidate.comparison === 'diverged' && !acknowledged.value) return
  emit('select', { repository: origin.value.repository, ref: candidate.commit })
  open.value = false
}
function link(candidate: SourceUpdateCandidate, diff = false) {
  const base = `https://github.com/${origin.value?.repository}`
  return diff ? `${base}/compare/${origin.value?.commit}...${candidate.commit}` : candidate.kind === 'release' ? `${base}/releases/tag/${encodeURIComponent(candidate.ref)}` : `${base}/commit/${candidate.commit}`
}
onMounted(() => { timer = setInterval(automatic, 30000); document.addEventListener('visibilitychange', automatic) })
onUnmounted(() => { disposed = true; release?.(); clearInterval(timer); document.removeEventListener('visibilitychange', automatic) })
</script>

<template>
  <button v-if="origin" type="button" class="quiet source-update-button" :title="label" :aria-label="label" @click="open = true"><ArrowUpCircle :size="16"/>{{ label }}</button>
  <Teleport to="body"><EditorDialog v-if="open && origin" title="GitHub 上游更新" wide @close="open = false">
    <div class="form-stack upstream-details">
      <div class="section-title"><h3 class="subsection-title">{{ origin.repository }}</h3><button type="button" class="icon-button quiet" title="重新检查上游" aria-label="重新检查上游" :disabled="retryBlocked || disabled" @click="refresh"><RefreshCw :size="18"/></button></div>
      <p class="meta">比较基准：最近源码部署尝试，不代表当前线上版本。</p>
      <p class="mono">{{ origin.ref }} · {{ origin.commit }}</p>
      <p v-if="result?.checkedAt" class="meta">检查时间：{{ new Date(result.checkedAt).toLocaleString() }}</p>
      <p v-if="checking" class="meta" role="status">正在检查公开仓库</p>
      <p v-else-if="result?.error" class="meta" role="status">{{ result.error }}{{ result.checkedAt ? '；保留上次结果。' : '' }}</p>
      <p v-if="retryBlocked && result && !checking" class="meta">可重新检查：{{ new Date(result.retryAfter).toLocaleString() }}</p>
      <article v-for="candidate in result?.candidates || []" :key="candidate.kind" class="upstream-candidate">
        <h3 class="subsection-title">{{ candidate.kind === 'release' ? '最新正式发布' : candidate.defaultBranch ? '默认分支' : '跟踪版本' }}：{{ candidate.name || candidate.ref }}</h3>
        <p>{{ candidateLabel(candidate) }}</p>
        <p v-if="candidate.error" class="meta">{{ candidate.error }}</p>
        <p v-if="candidate.commit" class="meta mono">{{ candidate.ref }} · {{ candidate.commit }}</p>
        <p v-if="candidate.publishedAt" class="meta">{{ new Date(candidate.publishedAt).toLocaleString() }}</p>
        <pre v-if="candidate.body" class="upstream-notes">{{ candidate.body }}</pre>
        <p v-else-if="candidate.kind === 'release'" class="meta">此版本没有发布说明。</p>
        <p v-if="candidate.bodyTruncated" class="meta">完整说明见 GitHub 发布页。</p>
        <div class="form-actions"><a v-if="candidate.commit" class="action-link" :href="link(candidate)" target="_blank" rel="noopener noreferrer"><ExternalLink :size="17"/>{{ candidate.kind === 'release' ? '发布页面' : '查看提交' }}</a><a v-if="candidate.commit && candidate.commit !== origin.commit" class="action-link" :href="link(candidate, true)" target="_blank" rel="noopener noreferrer"><GitCompare :size="17"/>查看差异</a></div>
        <template v-if="canSelect && !candidate.error && ['ahead', 'diverged'].includes(candidate.comparison || '')">
          <label v-if="candidate.comparison === 'diverged'" class="check-label"><input v-model="acknowledged" type="checkbox"/>已核对分歧，选择此提交重新构建</label>
          <button type="button" class="quiet" :disabled="disabled || !!result?.error || candidate.comparison === 'diverged' && !acknowledged" @click="choose(candidate)"><Hammer :size="17"/>选择此提交构建</button>
        </template>
      </article>
      <p v-if="result?.noRelease" class="meta">仓库暂无正式 Release。</p>
      <button v-if="configure" type="button" class="quiet" :disabled="disabled" @click="open = false; emit('configure')"><Settings2 :size="17"/>查看应用配置</button>
    </div>
  </EditorDialog></Teleport>
</template>

<style scoped>
.source-update-button { padding: 4px 0; font-size: 12px; min-height: 28px; }
.upstream-details, .upstream-details :is(p, h3, a) { min-width: 0; overflow-wrap: anywhere; }
.upstream-candidate { border-top: 1px solid var(--line); padding-top: 16px; display: grid; gap: 12px; }
.upstream-notes { white-space: pre-wrap; overflow-wrap: anywhere; font: inherit; font-size: 14px; line-height: 1.5; max-height: 280px; overflow: auto; margin: 0; }
</style>
