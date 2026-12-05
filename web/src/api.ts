import { errorMessage } from './errors'

let csrf = ''
export function setCSRF(value: string) { csrf = value }

export class ApiError extends Error {
  constructor(public detail: string, public status: number, public code: string) { super(errorMessage(detail, code)) }
}

export async function api<T = any>(path: string, method = 'GET', body?: unknown, key?: string, signal?: AbortSignal): Promise<T> {
  const response = await fetch(`/api/${path}`, {
    method,
    credentials: 'same-origin',
    signal,
    headers: { ...(body instanceof FormData ? {} : { 'Content-Type': 'application/json' }), ...(csrf ? { 'X-CSRF-Token': csrf } : {}), ...(key ? { 'Idempotency-Key': key } : {}) },
    body: body === undefined ? undefined : body instanceof FormData ? body : JSON.stringify(body),
  })
  const result = await response.json()
  if (!response.ok) {
    if (response.status === 401 && !path.startsWith('auth/')) window.dispatchEvent(new Event('cfpanel-unauthorized'))
    throw new ApiError(result.error?.message || `HTTP ${response.status}`, response.status, result.error?.code || 'request_failed')
  }
  return result as T
}
