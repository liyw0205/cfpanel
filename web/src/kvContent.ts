import { ApiError } from './api'

export type KVKey = { name: string; expiration?: number; metadata?: unknown }
export type KVKeysPage = { items: KVKey[]; cursor: string }
export type KVValuePreview = { size: number; encoding: 'utf8' | 'base64'; data: string; truncated: boolean; sha256: string; expiration?: number }
export type KVKeyState = { key: string; exists: boolean; size: number; sha256?: string; metadataSha256?: string; expiration?: number }
export type KVMutationPreview = { fingerprint: string; requestSha256: string; current: KVKeyState[]; targets: KVKeyState[]; skipped: string[]; overwrite: number; bytes: number }
export type KVInputValue = { key: string; encoding: 'utf8' | 'base64'; data: string; metadataJSON: string; expiration?: number | null }

export async function downloadKVContent(path: string, filename: string, signal: AbortSignal) {
  const response = await fetch(`/api/${path}`, { credentials: 'same-origin', cache: 'no-store', signal })
  if (!response.ok) {
    if (response.status === 401) window.dispatchEvent(new Event('cfpanel-unauthorized'))
    const result = await response.json().catch(() => ({}))
    throw new ApiError(result.error?.message || 'KV 下载失败，请稍后重试', response.status, result.error?.code || 'request_failed')
  }
  const blob = await response.blob()
  if (signal.aborted) return
  const url = URL.createObjectURL(blob), link = document.createElement('a')
  link.href = url; link.download = filename
  link.click(); setTimeout(() => URL.revokeObjectURL(url), 1000)
}
