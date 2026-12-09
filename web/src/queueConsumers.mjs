export const consumerNumberFields = [
  { key: 'batch_size', label: '批量大小', min: 1, max: 100 },
  { key: 'max_retries', label: '最大重试', min: 0, max: 100 },
  { key: 'retry_delay', label: '重试延迟（秒）', min: 0, max: 86400 },
  { key: 'max_wait_time_ms', label: '最大等待（毫秒）', min: 0, max: 60000, type: 'worker' },
  { key: 'visibility_timeout_ms', label: '可见性超时（毫秒）', min: 0, max: 43200000, type: 'http_pull' },
]

export function queueConsumerDraft(consumer, queues = []) {
  const settings = consumer?.settings || {}
  return { type: consumer?.type === 'http_pull' ? 'http_pull' : 'worker', script: consumer?.script_name || '',
    deadLetterId: queues.find(queue => queue.queue_name === consumer?.dead_letter_queue)?.queue_id || '',
    concurrency: settings.max_concurrency === null ? 'automatic' : settings.max_concurrency === undefined ? 'default' : 'fixed',
    maxConcurrency: settings.max_concurrency ?? '',
    settings: Object.fromEntries(consumerNumberFields.map(({ key }) => [key, settings[key] ?? ''])) }
}

function integer(raw, min, max, label) {
  if (typeof raw !== 'number' && typeof raw !== 'string' || String(raw).trim() === '') throw new Error(`${label}不能为空`)
  const value = Number(raw)
  if (!Number.isInteger(value) || value < min || value > max) throw new Error(`${label}需为 ${min} 至 ${max} 的整数`)
  return value
}

export function queueConsumerConfiguration(draft, targets, queueId) {
  if (!targets || !['worker', 'http_pull'].includes(draft.type)) throw new Error('消费者目标列表尚未更新')
  const configuration = { type: draft.type, settings: {} }
  for (const { key, type, label, min, max } of consumerNumberFields) {
    if (type && type !== draft.type || draft.settings[key] === '') continue
    configuration.settings[key] = integer(draft.settings[key], min, max, label)
  }
  if (draft.type === 'worker') {
    if (!targets.workers.some(worker => worker.name === draft.script)) throw new Error('请选择当前账号已部署的 Worker')
    configuration.script_name = draft.script
    if (draft.concurrency === 'automatic') configuration.settings.max_concurrency = null
    else if (draft.concurrency === 'fixed') configuration.settings.max_concurrency = integer(draft.maxConcurrency, 1, 250, '最大并发')
    else if (draft.concurrency !== 'default') throw new Error('并发模式无效')
  }
  if (draft.deadLetterId) {
    const target = targets.queues.find(queue => queue.queue_id === draft.deadLetterId)
    if (!target || target.queue_id === queueId) throw new Error('请选择其他队列作为死信队列')
    configuration.dead_letter_queue = target.queue_name
  }
  return configuration
}

export function queueConsumerMessageRisk(configuration, previous) {
  return !configuration.dead_letter_queue || !!previous && (
    !!previous.dead_letter_queue && previous.dead_letter_queue !== configuration.dead_letter_queue ||
    previous.settings.max_retries !== undefined && (configuration.settings.max_retries === undefined || configuration.settings.max_retries < previous.settings.max_retries))
}
