import { ApiError } from './api'

export async function downloadResourceContent(path: string, filename: string, signal: AbortSignal) {
  const response = await fetch(`/api/${path}`, { credentials: 'same-origin', cache: 'no-store', signal })
  if (!response.ok) {
    if (response.status === 401) window.dispatchEvent(new Event('cfpanel-unauthorized'))
    const result = await response.json().catch(() => ({}))
    throw new ApiError(result.error?.message || '资源下载失败，请稍后重试', response.status, result.error?.code || 'request_failed')
  }
  const blob = await response.blob()
  if (signal.aborted) return
  const url = URL.createObjectURL(blob), link = document.createElement('a')
  link.href = url; link.download = filename
  link.click(); setTimeout(() => URL.revokeObjectURL(url), 1000)
}
