export function newIngressRule() {
  const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
  return { id: `rule-${id}`, hostname: '', path: '', service: 'http://localhost:80' }
}

export function cloneIngress(value) {
  return {
    rules: value.rules.map(rule => ({ ...rule, originRequest: rule.originRequest ? { ...rule.originRequest } : undefined })),
    fallback: { ...value.fallback, originRequest: value.fallback.originRequest ? { ...value.fallback.originRequest } : undefined },
  }
}

export function copyIngressRule(rule) {
  return { ...rule, id: newIngressRule().id, originRequest: rule.originRequest ? { ...rule.originRequest } : undefined }
}

export function readService(raw, fallback = false) {
  const result = { kind: 'custom', host: '', port: '', socket: '', status: '404', raw }
  if (fallback && /^http_status:[1-5][0-9]{2}$/.test(raw)) return { ...result, kind: 'status', status: raw.slice(12) }
  for (const kind of ['unix+tls', 'unix']) {
    if (raw.startsWith(`${kind}:/`)) return { ...result, kind, socket: raw.slice(kind.length + 1) }
  }
  try {
    const url = new URL(raw), kind = url.protocol.slice(0, -1)
    if (!['http', 'https', 'tcp', 'ssh'].includes(kind) || !url.hostname || url.username || url.password || url.search || url.hash) return result
    if (url.pathname && url.pathname !== '/' || raw.endsWith('/')) return result
    // URL normalizes default HTTP ports; keep the explicit port from the authority.
    const authority = raw.slice(raw.indexOf('://') + 3)
    const explicitPort = authority.startsWith('[') ? authority.slice(authority.indexOf(']') + 1) : authority.slice(url.hostname.length)
    return { ...result, kind, host: url.hostname, port: explicitPort.startsWith(':') ? explicitPort.slice(1) : url.port }
  } catch { return result }
}

export function serviceValue(draft) {
  if (draft.kind === 'custom') return draft.raw
  if (draft.kind === 'status') return `http_status:${draft.status}`
  if (draft.kind === 'unix' || draft.kind === 'unix+tls') return `${draft.kind}:${draft.socket}`
  const host = draft.host.includes(':') && !draft.host.startsWith('[') ? `[${draft.host}]` : draft.host
  return `${draft.kind}://${host}${draft.port ? `:${draft.port}` : ''}`
}

export function serviceError(draft) {
  if (draft.kind === 'custom') return draft.raw ? '' : '请填写服务地址'
  if (draft.kind === 'status') return /^[1-5][0-9]{2}$/.test(draft.status) ? '' : '状态码应为 100 至 599'
  if (draft.kind === 'unix' || draft.kind === 'unix+tls') return /^\/[^\s?#]+$/.test(draft.socket) ? '' : '请填写绝对 socket 路径'
  if (!draft.host || /[\s/\\?#@]/.test(draft.host)) return '请填写有效主机名或 IP 地址'
  if (draft.port && !/^[0-9]+$/.test(draft.port) || draft.port && (+draft.port < 1 || +draft.port > 65535)) return '端口应为 1 至 65535 的整数'
  if (['tcp', 'ssh'].includes(draft.kind) && !draft.port) return 'TCP 和 SSH 必须填写端口'
  try {
    const url = new URL(serviceValue(draft))
    if (!url.hostname || url.username || url.password) return '请填写有效主机名或 IP 地址'
  } catch { return '请填写有效主机名或 IP 地址' }
  return ''
}

function escapeRegex(value) { return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') }

export function pathValue(mode, value) {
  if (mode === 'any') return ''
  if (mode === 'regex') return value
  if (mode === 'exact') return `^${escapeRegex(value)}$`
  const prefix = value === '/' ? '/' : value.replace(/\/+$/, '')
  return prefix === '/' ? '^/.*$' : `^${escapeRegex(prefix)}(?:/.*)?$`
}

export function readPath(raw = '') {
  if (!raw) return { mode: 'any', value: '' }
  if (raw === '^/.*$') return { mode: 'prefix', value: '/' }
  for (const [mode, suffix] of [['prefix', '(?:/.*)?$'], ['exact', '$']]) {
    if (!raw.startsWith('^') || !raw.endsWith(suffix)) continue
    const escaped = raw.slice(1, -suffix.length), value = escaped.replace(/\\([.*+?^${}()|[\]\\])/g, '$1')
    if (value.startsWith('/') && pathValue(mode, value) === raw) return { mode, value }
  }
  return { mode: 'regex', value: raw }
}

export function validProxyHostname(value) {
  return value.length <= 253 && value.includes('.') && value.split('.').every(label => /^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$/.test(label))
}

export function proxyEndpoint(ingress) {
  if (ingress.rules.length === 0 && readService(ingress.fallback.service).kind === 'tcp') return { ...readService(ingress.fallback.service), target: 'fallback', domain: '', ruleId: '' }
  if (ingress.rules.length === 1) {
    const rule = ingress.rules[0]
    if (readService(rule.service).kind === 'tcp' && rule.hostname && !rule.path) return { ...readService(rule.service), target: 'domain', domain: rule.hostname, ruleId: rule.id }
  }
  return undefined
}

export function applyProxy(ingress, draft, { fresh = false, ruleId = '' } = {}) {
  const service = { ...readService(''), kind: 'tcp', host: draft.host, port: draft.port }, error = serviceError(service)
  if (error) throw new Error(error)
  if (draft.target === 'domain' && !validProxyHostname(draft.domain)) throw new Error('请填写完整的公网域名，不含通配符或路径')
  const next = cloneIngress(ingress), value = serviceValue(service)
  if (fresh && next.rules.length === 1 && !next.rules[0].hostname && !next.rules[0].path && next.rules[0].service === 'http://localhost:80' && !next.rules[0].originRequest) next.rules = []
  if (draft.target === 'fallback') {
    const moved = next.rules.find(rule => rule.id === ruleId)
    next.rules = next.rules.filter(rule => !ruleId || rule.id !== ruleId)
    next.fallback = moved ? { service: value, originRequest: moved.originRequest } : { ...next.fallback, service: value }
  } else {
    const existing = next.rules.find(rule => rule.id === ruleId)
    if (existing) Object.assign(existing, { hostname: draft.domain, path: '', service: value })
    else {
      if (next.rules.length >= 63) throw new Error('最多支持 63 条普通规则')
      next.rules.push({ ...newIngressRule(), hostname: draft.domain, service: value })
    }
  }
  return next
}

export function accessTCPCommand(hostname, port) {
  if (!validProxyHostname(hostname) || !/^[0-9]+$/.test(String(port)) || +port < 1 || +port > 65535) return ''
  return `cloudflared access tcp --hostname ${hostname} --url 127.0.0.1:${port}`
}
