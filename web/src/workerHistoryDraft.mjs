import { workerServiceHistoryDraft } from './workerServices.mjs'
import { workerDurableObjectHistoryDraft } from './workerDurableObjects.mjs'
import { workerQueueHistoryDraft } from './workerQueues.mjs'

export function workerCompatibilityError(value) {
  if (!value || typeof value.date !== 'string' || !/^20\d{2}-\d{2}-\d{2}$/.test(value.date)) return '请选择有效的兼容日期'
  const date = new Date(`${value.date}T00:00:00Z`)
  if (!Number.isFinite(date.getTime()) || date.toISOString().slice(0, 10) !== value.date) return '请选择有效的兼容日期'
  if (!Array.isArray(value.flags) || value.flags.length > 32 || new Set(value.flags).size !== value.flags.length || value.flags.some(flag => typeof flag !== 'string' || !/^[A-Za-z0-9_]{1,64}$/.test(flag))) return '兼容标记最多 32 项，不能重复或包含无效字符'
  return ''
}

export function workerScriptSettingsError(value) {
  if (!value || typeof value !== 'object') return 'Worker 脚本设置无效'
  const invalidText = text => typeof text !== 'string' || new TextEncoder().encode(text).length > 100 || /[\r\n\0]/.test(text)
  if (value.tags !== undefined && (!Array.isArray(value.tags) || value.tags.length > 10 || value.tags.some(tag => invalidText(tag) || !tag || tag.trim() !== tag) || new Set(value.tags).size !== value.tags.length)) return 'Worker 标签最多 10 项，不能为空或重复'
  if (value.tailConsumers !== undefined) {
    if (!Array.isArray(value.tailConsumers) || value.tailConsumers.length > 100 || value.tailConsumers.some(item => !item || typeof item.service !== 'string' || !/^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$/.test(item.service) || item.environment !== undefined && invalidText(item.environment) || item.namespace !== undefined && invalidText(item.namespace))) return 'Tail Consumer 名称或环境无效'
    const names = value.tailConsumers.map(item => JSON.stringify([item.service, item.environment || '', item.namespace || '']))
    if (new Set(names).size !== names.length) return 'Tail Consumer 不能重复'
  }
  if (value.streamingTailConsumers !== undefined) {
    const consumers = value.streamingTailConsumers
    if (!Array.isArray(consumers) || consumers.length > 100 || consumers.some(item => !item || typeof item.service !== 'string' || !/^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$/.test(item.service) || Object.keys(item).some(key => key !== 'service'))) return 'Streaming Tail Consumer 名称无效或包含未支持的字段'
    if (new Set(consumers.map(item => item.service)).size !== consumers.length) return 'Streaming Tail Consumer 不能重复'
  }
  if (value.observability?.headSamplingRate !== undefined && (!Number.isFinite(value.observability.headSamplingRate) || value.observability.headSamplingRate < 0 || value.observability.headSamplingRate > 1)) return '采样比例必须在 0 到 1 之间'
  return ''
}

function historyScriptSettings(settings, skipped) {
  const result = {}
  if (Object.hasOwn(settings, 'logpush')) {
    if (typeof settings.logpush !== 'boolean') throw new Error('历史 Logpush 设置无效，未载入草稿')
    result.logpush = settings.logpush
  }
  if (Object.hasOwn(settings, 'tags')) {
    if (settings.tags !== null && (!Array.isArray(settings.tags) || settings.tags.some(tag => typeof tag !== 'string'))) throw new Error('历史 Worker 标签无效，未载入草稿')
    result.tags = [...(settings.tags || [])]
  }
  if (Object.hasOwn(settings, 'tail_consumers')) {
    const consumers = settings.tail_consumers || []
    if (!Array.isArray(consumers) || consumers.some(item => !item || typeof item.service !== 'string')) throw new Error('历史 Tail Consumer 设置无效，未载入草稿')
    if (consumers.some(item => Object.keys(item).some(key => !['service', 'environment', 'namespace'].includes(key)))) skipped.add('Tail Consumer')
    else result.tailConsumers = consumers.map(item => ({ service: item.service, ...(item.environment !== undefined ? { environment: item.environment } : {}), ...(item.namespace !== undefined ? { namespace: item.namespace } : {}) }))
  }
  if (Object.hasOwn(settings, 'streaming_tail_consumers')) {
    const consumers = settings.streaming_tail_consumers ?? []
    if (!Array.isArray(consumers) || consumers.some(item => !item || typeof item.service !== 'string')) throw new Error('历史 Streaming Tail Consumer 设置无效，未载入草稿')
    if (consumers.some(item => Object.keys(item).some(key => key !== 'service'))) skipped.add('Streaming Tail Consumer')
    else result.streamingTailConsumers = consumers.map(item => ({ service: item.service }))
  }
  if (Object.hasOwn(settings, 'observability') && settings.observability !== null) {
    const source = settings.observability
    if (!source || typeof source !== 'object' || Array.isArray(source)) throw new Error('历史 Observability 设置无效，未载入草稿')
    const observability = {}
    if (typeof source.enabled === 'boolean') observability.enabled = source.enabled
    if (typeof source.head_sampling_rate === 'number') observability.headSamplingRate = source.head_sampling_rate
    if (source.logs !== undefined && source.logs !== null) {
      if (!source.logs || typeof source.logs !== 'object' || Array.isArray(source.logs)) throw new Error('历史日志设置无效，未载入草稿')
      const logs = {}
      if (typeof source.logs.enabled === 'boolean') logs.enabled = source.logs.enabled
      if (typeof source.logs.invocation_logs === 'boolean') logs.invocationLogs = source.logs.invocation_logs
      if (Object.keys(logs).length) observability.logs = logs
    }
    if (Object.keys(observability).length) result.observability = observability
  }
  if (workerScriptSettingsError(result)) throw new Error('历史 Worker 脚本设置无效，未载入草稿')
  return result
}

export function createWorkerHistoryDraft(current, settings) {
  const invalid = () => { throw new Error('历史普通配置不完整或无效，未载入草稿') }
  if (!settings || !Array.isArray(settings.bindings) || settings.bindings.length > 1000 || !Array.isArray(current)) invalid()
  const compatibility = { date: settings.compatibility_date, flags: settings.compatibility_flags === undefined ? [] : settings.compatibility_flags }
  if (workerCompatibilityError(compatibility)) invalid()
  const historical = new Map(), online = new Map(current.map(binding => [binding.name, binding]))
  for (const binding of settings.bindings) {
    if (!binding || typeof binding.name !== 'string' || !/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(binding.name) || typeof binding.type !== 'string' || !binding.type || historical.has(binding.name)) invalid()
    if (binding.type === 'plain_text' && (typeof binding.text !== 'string' || new TextEncoder().encode(binding.text).length > 16384)) invalid()
    historical.set(binding.name, binding)
  }
  const skipped = new Set()
  const bindings = current.filter(binding => ['plain_text', 'secret_text', 'json'].includes(binding.type)).map(binding => {
    const old = historical.get(binding.name)
    const row = { name: binding.name, type: binding.type, value: binding.type === 'plain_text' ? binding.text || '' : '', action: 'keep', existing: true, ...(binding.type === 'json' ? { editable: !!binding.variableEditable } : {}) }
    if (binding.type !== 'plain_text') return row
    if (!old) row.action = 'delete'
    else if (old.type !== 'plain_text') skipped.add(binding.name)
    else if (old.text !== row.value) { row.action = 'set'; row.value = old.text }
    return row
  })
  for (const binding of historical.values()) {
    const existing = online.get(binding.name)
    if (binding.type === 'plain_text' && !existing) bindings.push({ name: binding.name, type: 'plain_text', action: 'set', value: binding.text, existing: false })
    else if (!['service', 'durable_object_namespace', 'queue'].includes(binding.type) && (!existing || existing.type !== binding.type)) skipped.add(binding.name)
  }
  if (bindings.filter(row => row.action !== 'keep').length > 100) invalid()
  const scriptSettings = historyScriptSettings(settings, skipped)
  const services = workerServiceHistoryDraft(current, settings.bindings)
  for (const name of services.skipped) skipped.add(name)
  const durableObjects = workerDurableObjectHistoryDraft(current, settings.bindings)
  for (const name of durableObjects.skipped) skipped.add(name)
  const queues = workerQueueHistoryDraft(current, settings.bindings)
  for (const name of queues.skipped) skipped.add(name)
  if (bindings.filter(row => row.action !== 'keep').length + services.rows.filter(row => row.action !== 'keep').length + durableObjects.rows.filter(row => row.action !== 'keep').length + queues.rows.filter(row => row.action !== 'keep').length > 100) invalid()
  return { bindings, services: services.rows, durableObjects: durableObjects.rows, queues: queues.rows, compatibility: { date: compatibility.date, flags: [...compatibility.flags] }, scriptSettings, skipped: [...skipped] }
}
