import type { Task } from './types.ts'

export const tokenServiceLabels: Record<string, string> = { dns: 'DNS', pages: 'Pages', workers: 'Workers' }

export type TokenScopeCheck = { service: string; state: 'verified' | 'denied' | 'invalid' | 'unavailable'; message?: string; discoveryLimited?: boolean }

export function tokenScopeChecks(task: Task): TokenScopeCheck[] {
  if (task.kind !== 'cloudflare.api-token.set' || !Array.isArray(task.result?.checks)) return []
  return task.result.checks.filter((check): check is TokenScopeCheck => !!check && typeof check === 'object' && typeof check.service === 'string' && Object.hasOwn(tokenServiceLabels, check.service) && ['verified', 'denied', 'invalid', 'unavailable'].includes(check.state))
}

export function deniedTokenServices(task: Task): string[] {
  if (task.result?.invalidToken === true) return []
  return tokenScopeChecks(task).filter(check => check.state === 'denied').map(check => check.service)
}

export function partialTokenMessage(task: Task): string | undefined {
  const denied = deniedTokenServices(task)
  const compatibility = tokenScopeChecks(task).some(check => check.service === 'workers' && check.state === 'verified' && check.discoveryLimited === true)
  if (task.state !== 'succeeded' || task.result?.saved !== true || (!denied.length && !compatibility)) return
  const services = Array.isArray(task.result.services) ? task.result.services.filter(value => typeof value === 'string' && Object.hasOwn(tokenServiceLabels, value)) : []
  if (!services.length) return
  const base = `全局 Token 已保存，可用于 ${services.map(value => tokenServiceLabels[value as string]).join('、')}`
  const permission = denied.length ? `；${denied.map(value => tokenServiceLabels[value]).join('、')} 缺少所选账号或服务的读取权限，已取消勾选。` : '。'
  return base + permission + (compatibility ? 'Workers 已通过兼容接口验证，列表仅包含已部署脚本。' : '')
}
