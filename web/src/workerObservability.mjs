export const workerObservabilityFields = [
  { key: 'enabled', name: 'enabled', label: '启用 Observability', kind: 'boolean' },
  { key: 'headSamplingRate', name: 'head_sampling_rate', label: '请求采样比例', kind: 'rate', nullable: true },
  { key: 'redactQueryString', name: 'redact_query_string', label: '隐藏查询参数', kind: 'boolean' },
]

export const workerObservabilityGroups = [
  { key: 'agents', label: 'Agent', fields: [
    { key: 'enabled', name: 'enabled', label: '启用 Agent', kind: 'boolean' },
    { key: 'headSamplingRate', name: 'head_sampling_rate', label: 'Agent 采样比例', kind: 'rate', nullable: true },
    { key: 'persist', name: 'persist', label: '持久保存 Agent', kind: 'boolean' },
  ] },
  { key: 'issues', label: '问题检测', fields: [
    { key: 'enabled', name: 'enabled', label: '启用问题检测', kind: 'boolean' },
  ] },
  { key: 'logs', label: 'Worker 日志', fields: [
    { key: 'enabled', name: 'enabled', label: '启用 Worker 日志', kind: 'boolean' },
    { key: 'invocationLogs', name: 'invocation_logs', label: '启用调用日志', kind: 'boolean' },
    { key: 'headSamplingRate', name: 'head_sampling_rate', label: '日志采样比例', kind: 'rate', nullable: true },
    { key: 'persist', name: 'persist', label: '持久保存日志', kind: 'boolean' },
    { key: 'destinations', name: 'destinations', label: '日志目标', kind: 'destinations' },
  ] },
  { key: 'traces', label: '请求跟踪', fields: [
    { key: 'enabled', name: 'enabled', label: '启用请求跟踪', kind: 'boolean' },
    { key: 'headSamplingRate', name: 'head_sampling_rate', label: '跟踪采样比例', kind: 'rate', nullable: true },
    { key: 'persist', name: 'persist', label: '持久保存跟踪', kind: 'boolean' },
    { key: 'destinations', name: 'destinations', label: '跟踪目标', kind: 'destinations' },
    { key: 'propagationPolicy', name: 'propagation_policy', label: '跟踪传播策略', kind: 'policy', nullable: true },
  ] },
]

const object = value => value !== null && typeof value === 'object' && !Array.isArray(value)
const same = (a, b) => JSON.stringify(a) === JSON.stringify(b)

function fieldsError(value, fields) {
  for (const [key, item] of Object.entries(value)) {
    const field = fields.find(field => field.key === key)
    if (!field) return 'Observability 包含未支持的字段'
    if (item === null && field.nullable) continue
    if (field.kind === 'boolean' && typeof item !== 'boolean') return `${field.label}必须为布尔值`
    if (field.kind === 'rate' && (!Number.isFinite(item) || item < 0 || item > 1)) return `${field.label}必须在 0 到 1 之间，或明确重置为 null`
    if (field.kind === 'destinations' && (!Array.isArray(item) || item.some(text => typeof text !== 'string' || !text || text.trim() !== text || /[\r\n\0]/.test(text)))) return `${field.label}无效，不能为空或包含换行`
    if (field.kind === 'policy' && !['authenticated', 'accept'].includes(item)) return '跟踪传播策略无效'
  }
  return ''
}

export function workerObservabilityError(value) {
  if (value === null) return ''
  if (!object(value) || !Object.keys(value).length) return 'Observability 没有有效的设置字段'
  const root = Object.fromEntries(Object.entries(value).filter(([key]) => !workerObservabilityGroups.some(group => group.key === key)))
  const error = fieldsError(root, workerObservabilityFields)
  if (error) return error
  for (const group of workerObservabilityGroups) {
    if (!Object.hasOwn(value, group.key) || value[group.key] === null) continue
    const node = value[group.key]
    if (!object(node) || !Object.keys(node).length) return `${group.label}没有有效的设置字段`
    const error = fieldsError(node, group.fields)
    if (error) return error
  }
  return ''
}

// History uses Cloudflare's names. Skip the entire object rather than partially replaying future fields.
export function workerObservabilityHistory(value) {
  if (value === null) return { change: null, skipped: false }
  if (!object(value)) throw new Error('历史 Observability 设置无效，未载入草稿')
  let skipped = false
  const convert = (node, fields) => Object.fromEntries(Object.entries(node).flatMap(([name, value]) => {
    const field = fields.find(field => field.name === name)
    if (!field) { skipped = true; return [] }
    return [[field.key, Array.isArray(value) ? [...value] : value]]
  }))
  const root = Object.fromEntries(Object.entries(value).filter(([key]) => !workerObservabilityGroups.some(group => group.key === key)))
  const change = convert(root, workerObservabilityFields)
  for (const group of workerObservabilityGroups) {
    if (!Object.hasOwn(value, group.key)) continue
    const node = value[group.key]
    if (node === null) change[group.key] = null
    else if (object(node)) change[group.key] = convert(node, group.fields)
    else throw new Error('历史 Observability 设置无效，未载入草稿')
  }
  if (skipped) return { skipped: true }
  if (workerObservabilityError(change)) throw new Error('历史 Observability 设置无效，未载入草稿')
  return { change, skipped: false }
}

export function workerObservabilityDraft(current, historical) {
  const fields = (source, history, shape) => Object.fromEntries(shape.map(field => {
    const staged = object(history) && Object.hasOwn(history, field.key)
    const value = staged ? history[field.key] : source?.[field.name]
    return [field.key, {
      mode: staged ? value === null ? 'null' : 'set' : 'keep',
      original: source?.[field.name] === undefined ? '未设置' : source[field.name] === null ? 'null' : field.kind === 'boolean' ? source[field.name] ? '开启' : '关闭' : field.kind === 'destinations' ? source[field.name].join('、') || '无' : String(source[field.name]),
      value: field.kind === 'boolean' ? value ?? false : field.kind === 'rate' ? value ?? 1 : field.kind === 'policy' ? value ?? 'authenticated' : (value || []).join('\n'),
    }]
  }))
  return {
    mode: historical === undefined ? 'keep' : historical === null ? 'null' : 'set',
    fields: fields(current, historical, workerObservabilityFields),
    groups: Object.fromEntries(workerObservabilityGroups.map(group => {
      const staged = object(historical) && Object.hasOwn(historical, group.key)
      const node = historical?.[group.key]
      return [group.key, { mode: staged ? node === null ? 'null' : 'set' : 'keep', fields: fields(current?.[group.key], node, group.fields) }]
    })),
  }
}

export function workerObservabilityPatch(current, draft) {
  if (draft.mode === 'keep') return undefined
  if (draft.mode === 'null') return current === null ? undefined : null
  const fields = (source, values, shape) => Object.fromEntries(shape.flatMap(field => {
    const row = values[field.key]
    if (row.mode === 'keep') return []
    const value = row.mode === 'null' ? null : field.kind === 'destinations' ? String(row.value).split(/\r?\n/).map(text => text.trim()).filter(Boolean) : row.value
    return same(value, source?.[field.name]) ? [] : [[field.key, value]]
  }))
  const patch = fields(current, draft.fields, workerObservabilityFields)
  for (const group of workerObservabilityGroups) {
    const node = draft.groups[group.key], before = current?.[group.key]
    if (node.mode === 'keep') continue
    if (node.mode === 'null') {
      if (before !== null) patch[group.key] = null
    } else {
      const value = fields(before, node.fields, group.fields)
      if (Object.keys(value).length) patch[group.key] = value
    }
  }
  return Object.keys(patch).length ? patch : undefined
}

export function workerObservabilityDraftError(current, draft) {
  const change = workerObservabilityPatch(current, draft)
  if (change === undefined || change === null) return ''
  const error = workerObservabilityError(change)
  if (error) return error
  const enabled = Object.hasOwn(change, 'enabled') ? change.enabled : current?.enabled
  if (typeof enabled !== 'boolean') return '首次设置 Observability 需指定启用状态'
  const logs = Object.hasOwn(change, 'logs') ? change.logs : current?.logs
  if (logs && ['enabled', 'invocationLogs'].some(key => typeof (change.logs && Object.hasOwn(change.logs, key) ? change.logs[key] : current?.logs?.[key === 'invocationLogs' ? 'invocation_logs' : key]) !== 'boolean')) return '设置 Worker 日志需指定日志与调用日志的启用状态'
  return ''
}
