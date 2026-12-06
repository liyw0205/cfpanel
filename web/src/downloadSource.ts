export type DownloadTarget = 'panel' | 'cloudflared'
type SourceStorage = Pick<Storage, 'getItem' | 'setItem'>
const key = (target: DownloadTarget) => `cfpanel.download-source.${target}`

export function savedDownloadSource(target: DownloadTarget, available: string[], storage?: SourceStorage): string {
  try {
    const saved = (storage || window.localStorage).getItem(key(target))
    if (saved && available.includes(saved)) return saved
  } catch { /* Private browsing and storage restrictions must not block downloads. */ }
  return 'direct'
}

export function rememberDownloadSource(target: DownloadTarget, source: string, available: string[], storage?: SourceStorage) {
  if (!available.includes(source)) return
  try { (storage || window.localStorage).setItem(key(target), source) } catch { /* Selection still works without persistence. */ }
}
