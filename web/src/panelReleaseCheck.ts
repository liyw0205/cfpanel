import { computed, ref } from 'vue'
import type { Status } from './types'

export type PanelReleaseInfo = { current: string; latest?: string; target: string; channel?: string; available: boolean; installable: boolean; reason?: string; error?: string; stale: boolean; checkedAt: string; url?: string }
type Scope = { instanceId: string; version: string; channel: string; intervalHours: number }
type Entry = { info: PanelReleaseInfo; verified: boolean; receivedAt: number }
type Storage = Pick<globalThis.Storage, 'getItem' | 'setItem'>
const cacheKey = 'cfpanel.panel-release.v1'

export function createPanelReleaseCheck(options: {
  request: (version: string, signal: AbortSignal) => Promise<{ info: PanelReleaseInfo; status: Status }>
  onStatus?: (status: Status) => void
  storage?: Storage
  now?: () => number
}) {
  const now = options.now || Date.now
  let storage = options.storage
  try { storage ||= globalThis.localStorage } catch { /* Storage is optional. */ }
  const selection = ref(''), entries = ref<Record<string, Entry>>({}), checking = ref<string>(), errors = ref<Record<string, string>>({})
  const info = computed(() => entries.value[selection.value]?.info)
  const latest = computed(() => entries.value['']?.info)
  const error = computed(() => errors.value[selection.value] || '')
  const verified = computed(() => !!entries.value[selection.value]?.verified)
  let scope: Scope | undefined, identity = '', enabled = false, epoch = 0
  let pending: Promise<void> | undefined, controller: AbortController | undefined
  const retry = new Map<string, { at: number; failures: number }>()

  function persist() {
    if (!scope?.instanceId) return
    const versions = [...new Set(['', selection.value, ...Object.keys(entries.value).reverse()])].filter(version => Object.hasOwn(entries.value, version)).slice(0, 10)
    try { storage?.setItem(cacheKey, JSON.stringify({ identity, selection: selection.value, entries: versions.map(version => [version, entries.value[version]!.info]) })) } catch { /* Keep the in-memory result when storage is unavailable. */ }
  }
  function restore() {
    if (!scope?.instanceId) return
    try {
      const saved = JSON.parse(storage?.getItem(cacheKey) || 'null')
      if (saved?.identity !== identity || !Array.isArray(saved.entries)) return
      const restored: Record<string, Entry> = {}
      for (const [version, value] of saved.entries.slice(-10)) {
        if (typeof version !== 'string' || !value || value.current !== scope.version || typeof value.target !== 'string' ||
            typeof value.available !== 'boolean' || typeof value.installable !== 'boolean' || typeof value.stale !== 'boolean' ||
            !Number.isFinite(Date.parse(value.checkedAt)) || Date.parse(value.checkedAt) > now() + 60000 ||
            (value.latest !== undefined && typeof value.latest !== 'string') || (version && value.latest !== version)) continue
        const cached: PanelReleaseInfo = { current: value.current, latest: value.latest, target: value.target, available: value.available, installable: false, stale: value.stale, checkedAt: value.checkedAt }
        if (typeof value.reason === 'string') cached.reason = value.reason
        if (typeof value.url === 'string' && value.url.startsWith('https://github.com/liyw0205/cfpanel/releases/')) cached.url = value.url
        restored[version] = { info: cached, verified: false, receivedAt: 0 }
      }
      entries.value = restored
      if (typeof saved.selection === 'string' && Object.hasOwn(restored, saved.selection)) selection.value = saved.selection
    } catch { /* Ignore incomplete or incompatible cache entries. */ }
  }
  function cancel() {
    epoch++; controller?.abort(); controller = undefined; pending = undefined; checking.value = undefined
  }
  function configure(next?: Scope) {
    const key = next ? JSON.stringify([next.instanceId, next.version, next.channel]) : ''
    scope = next
    if (identity === key) return
    cancel(); identity = key; entries.value = {}; errors.value = {}; selection.value = ''; retry.clear()
    restore()
  }
  function setEnabled(value: boolean) { enabled = value; if (!value) cancel() }
  function select(version: string) { selection.value = version; persist() }
  function invalidate() {
    cancel()
    for (const entry of Object.values(entries.value)) entry.verified = false
  }
  function isVerified() {
    const entry = entries.value[selection.value]
    return enabled && !!entry?.verified && now() - entry.receivedAt < 5 * 60000
  }
  function refresh(force = false, version = selection.value): Promise<void> {
    if (!enabled || !scope) return Promise.resolve()
    const generation = epoch
    if (pending) {
      if (checking.value === version) return pending
      return pending.then(() => { if (enabled && generation === epoch) return refresh(force, version) })
    }
    const entry = entries.value[version], retryState = retry.get(version)
    const interval = Math.max(1, Math.min(168, scope.intervalHours || 24)) * 3600000
    if (!force && (retryState && now() < retryState.at || entry?.verified && now() - entry.receivedAt < interval)) return Promise.resolve()
    const expected = { ...scope }, abort = new AbortController()
    controller = abort; checking.value = version; errors.value[version] = ''
    if (entry) entry.verified = false
    const timeout = setTimeout(() => abort.abort(), 10000)
    const request = (async () => {
      try {
        const result = await options.request(version, abort.signal)
        if (generation !== epoch || abort.signal.aborted) return
        options.onStatus?.(result.status)
        if (result.status.version !== expected.version || (result.status.instanceId || '') !== expected.instanceId || result.info.current !== expected.version ||
            result.info.channel && result.info.channel !== expected.channel || version && result.info.latest !== version) throw new Error('程序版本或更新渠道已变化，正在重新检查')
        if (result.info.error || result.info.stale) throw new Error(result.info.error || '更新信息暂未同步')
        entries.value[version] = { info: result.info, verified: true, receivedAt: now() }
        retry.delete(version); persist()
      } catch (reason) {
        if (generation !== epoch) return
        errors.value[version] = reason instanceof Error ? reason.message : String(reason)
        const failures = (retry.get(version)?.failures || 0) + 1
        retry.set(version, { at: now() + Math.min(300000, 30000 * 2 ** Math.min(failures - 1, 4)), failures })
      } finally {
        clearTimeout(timeout)
        if (controller === abort) { pending = undefined; controller = undefined; checking.value = undefined }
      }
    })()
    pending = request
    return request
  }
  return { selection, info, latest, error, verified, checking, configure, setEnabled, select, invalidate, isVerified, refresh }
}

export type PanelReleaseCheck = ReturnType<typeof createPanelReleaseCheck>
