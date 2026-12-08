import { ref } from 'vue'
import type { GitHubSource, SourceOrigin, SourceUpdateCheck, SourceUpdateCandidate } from './sourceBuildTypes'

const cacheKey = 'cfpanel.source-updates.v1'
const commit = /^[a-f0-9]{40}$/
const repository = /^[A-Za-z0-9][A-Za-z0-9-]{0,38}\/[A-Za-z0-9_.-]{1,100}$/
export function githubSource(value?: SourceOrigin): value is GitHubSource {
  return value?.type === 'github' && typeof value.repository === 'string' && repository.test(value.repository) && !/\/\.{1,2}$/.test(value.repository) && typeof value.ref === 'string' && value.ref.length > 0 && value.ref.length <= 256 && typeof value.commit === 'string' && commit.test(value.commit)
}
export function sourceKey(value: GitHubSource) { return JSON.stringify([value.repository, value.ref, value.commit]) }
export function candidateLabel(value: SourceUpdateCandidate) {
  if (value.error || !value.comparison) return '暂无法比较'
  return { ahead: `新增 ${value.aheadBy} 个提交`, behind: `比来源旧 ${value.behindBy} 个提交`, identical: '与来源相同', diverged: '提交历史有分歧' }[value.comparison]
}
export function sourceUpdateLabel(value?: SourceUpdateCheck) {
  if (!value?.checkedAt) return value?.error ? '上游暂未同步' : '检查上游'
  if (value.candidates.some(item => item.comparison === 'ahead' && !item.error)) return value.error ? '上游有更新（缓存）' : '上游有更新'
  if (value.candidates.some(item => item.comparison === 'diverged' && !item.error)) return '上游历史有分歧'
  if (value.error || value.candidates.some(item => item.error)) return '上游暂未同步'
  return '上游无新提交'
}
function validResult(value: SourceUpdateCheck, origin: GitHubSource, now: number) {
  return value && githubSource(value.origin) && sourceKey(value.origin) === sourceKey(origin) &&
    [value.attemptedAt, value.nextCheckAt, value.retryAfter].every(date => typeof date === 'string' && Number.isFinite(Date.parse(date))) &&
    Date.parse(value.attemptedAt) <= now + 60000 && Date.parse(value.nextCheckAt) <= now + 86460000 && Date.parse(value.retryAfter) <= now + 86460000 &&
    (!value.checkedAt || Number.isFinite(Date.parse(value.checkedAt)) && Date.parse(value.checkedAt) <= now + 60000) &&
    typeof value.noRelease === 'boolean' && (!value.error || typeof value.error === 'string' && value.error.length <= 512) &&
    Array.isArray(value.candidates) && value.candidates.length <= 2 && value.candidates.every(item => item && ['ref', 'release'].includes(item.kind) && typeof item.ref === 'string' && item.ref.length <= 256 &&
      (!item.commit || commit.test(item.commit)) && (!item.comparison || ['ahead', 'behind', 'identical', 'diverged'].includes(item.comparison)) &&
      Number.isSafeInteger(item.aheadBy) && item.aheadBy >= 0 && Number.isSafeInteger(item.behindBy) && item.behindBy >= 0 &&
      (!item.name || typeof item.name === 'string' && item.name.length <= 512) && (!item.body || typeof item.body === 'string' && item.body.length <= 32000) &&
      (!item.error || typeof item.error === 'string' && item.error.length <= 512))
}

export function createSourceUpdates(options: {
  request: (origin: GitHubSource, force: boolean, signal: AbortSignal) => Promise<SourceUpdateCheck>
  storage?: Pick<Storage, 'getItem' | 'setItem'>
  now?: () => number
}) {
  const now = options.now || Date.now
  let storage = options.storage
  try { storage ||= globalThis.localStorage } catch { /* Optional browser cache. */ }
  const results = ref<Record<string, SourceUpdateCheck>>({}), checking = ref<Record<string, boolean>>({})
  const pending = new Map<string, { promise: Promise<void>; controller: AbortController }>(), subscribers = new Map<string, number>()
  try {
    const saved = JSON.parse(storage?.getItem(cacheKey) || '[]')
    if (Array.isArray(saved)) for (const value of saved.slice(-24)) {
      if (githubSource(value?.origin) && validResult(value, value.origin, now())) results.value[sourceKey(value.origin)] = value
    }
  } catch { /* Ignore incomplete caches. */ }
  function persist() {
    const values = Object.values(results.value).sort((a, b) => Date.parse(a.attemptedAt) - Date.parse(b.attemptedAt))
    for (const value of values.slice(0, -128)) if (!pending.has(sourceKey(value.origin))) delete results.value[sourceKey(value.origin)]
    try { storage?.setItem(cacheKey, JSON.stringify(values.slice(-24))) } catch { /* In-memory results remain usable. */ }
  }
  function subscribe(origin: GitHubSource) {
    const key = sourceKey(origin)
    subscribers.set(key, (subscribers.get(key) || 0) + 1)
    return () => {
      const count = (subscribers.get(key) || 1) - 1
      if (count) subscribers.set(key, count)
      else { subscribers.delete(key); pending.get(key)?.controller.abort(); pending.delete(key); delete checking.value[key] }
    }
  }
  function refresh(origin: GitHubSource, force = false): Promise<void> {
    if (!githubSource(origin)) return Promise.resolve()
    const key = sourceKey(origin), active = pending.get(key), previous = results.value[key]
    if (active) return active.promise
    if (previous && now() < Date.parse(force ? previous.retryAfter : previous.nextCheckAt)) return Promise.resolve()
    const controller = new AbortController()
    checking.value[key] = true
    const timeout = setTimeout(() => controller.abort('timeout'), 50000)
    let response: Promise<SourceUpdateCheck>
    try { response = options.request({ ...origin }, force, controller.signal) }
    catch (reason) { response = Promise.reject(reason) }
    const promise = (async () => {
      try {
        const value = await response
        if (controller.signal.aborted) return
        if (!validResult(value, origin, now())) throw new Error('invalid upstream result')
        results.value[key] = value.error && previous?.checkedAt && (!value.checkedAt || Date.parse(value.checkedAt) < Date.parse(previous.checkedAt))
          ? { ...value, checkedAt: previous.checkedAt, candidates: previous.candidates, noRelease: previous.noRelease } : value
        persist()
      } catch {
        if (controller.signal.aborted && controller.signal.reason !== 'timeout') return
        const stamp = new Date(now()).toISOString(), retry = new Date(now() + 300000).toISOString()
        results.value[key] = { ...(previous || { origin: { ...origin }, candidates: [], noRelease: false }), attemptedAt: stamp, retryAfter: retry, nextCheckAt: retry, error: '上游检查未完成，稍后可重试' }
        persist()
      } finally {
        clearTimeout(timeout)
        if (pending.get(key)?.controller === controller) { pending.delete(key); delete checking.value[key] }
      }
    })()
    pending.set(key, { promise, controller })
    return promise
  }
  return { results, checking, refresh, subscribe }
}
