const bindingName = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/

export function validWorkerQueueName(name) {
  return typeof name === 'string' && !!name && name.trim() === name && new TextEncoder().encode(name).length <= 256 && !/[\0\r\n\t]/.test(name) && !/[\uD800-\uDFFF]/u.test(name)
}

export function validWorkerQueueDelay(delay) {
  return delay === undefined || Number.isInteger(delay) && delay >= 0 && delay <= 86400
}

export function workerQueueDelayLabel(delay) {
  return delay === undefined ? '队列默认延迟' : validWorkerQueueDelay(delay) ? `延迟 ${delay} 秒` : '扩展延迟配置'
}

export function workerQueueRows(current) {
  return current.filter(binding => binding.type === 'queue').map(binding => ({ name: binding.name, queueName: binding.queueName || '', queueId: '', ...(binding.deliveryDelay !== undefined ? { deliveryDelay: binding.deliveryDelay } : {}), action: 'keep', existing: true, editable: binding.queueEditable === true }))
}

export function workerQueueChanges(rows) {
  return rows.filter(row => row.action !== 'keep').map(row => row.action === 'delete' ? { name: row.name, action: 'delete' } : { name: row.name.trim(), action: 'set', queueName: row.queueName, queueId: row.queueId, ...(row.deliveryDelay !== undefined ? { deliveryDelay: row.deliveryDelay } : {}) })
}

export function workerQueueBuildDraft(rows, queues, reserved) {
  const seen = new Set(), merged = rows.map(row => ({ ...row }))
  if (queues.length > 100) throw new Error('队列绑定最多 100 项')
  for (const item of queues) {
    if (!bindingName.test(item.name) || !validWorkerQueueName(item.queueName) || !validWorkerQueueDelay(item.deliveryDelay) || seen.has(item.name)) throw new Error('源码队列绑定名称或延迟无效，绑定不能重复')
    seen.add(item.name)
    if (reserved.includes(item.name)) throw new Error(`队列绑定 ${item.name} 与其他配置冲突`)
    const existing = merged.find(row => row.name === item.name)
    if (existing && !existing.editable) throw new Error(`队列绑定 ${item.name} 包含扩展配置，未载入草稿`)
    if (existing) Object.assign(existing, { queueName: item.queueName, queueId: '', deliveryDelay: item.deliveryDelay, action: 'set' })
    else merged.push({ name: item.name, queueName: item.queueName, queueId: '', ...(item.deliveryDelay !== undefined ? { deliveryDelay: item.deliveryDelay } : {}), action: 'set', existing: false, editable: true })
  }
  if (merged.length > 100) throw new Error('队列绑定最多 100 项')
  return merged
}

export function workerQueueHistoryDraft(current, bindings) {
  const rows = workerQueueRows(current), skipped = [], online = new Map(current.map(binding => [binding.name, binding])), historical = new Map(bindings.map(binding => [binding.name, binding]))
  const supported = binding => binding.type === 'queue' && validWorkerQueueName(binding.queue_name) && validWorkerQueueDelay(binding.delivery_delay) && Object.keys(binding).every(key => ['name', 'type', 'queue_name', 'delivery_delay'].includes(key))
  for (const row of rows) {
    const old = historical.get(row.name)
    if (!row.editable || old && !supported(old)) { skipped.push(row.name); continue }
    if (!old) row.action = 'delete'
    else if (row.queueName !== old.queue_name || row.deliveryDelay !== old.delivery_delay) { row.action = 'set'; row.queueName = old.queue_name; row.deliveryDelay = old.delivery_delay }
  }
  for (const old of bindings.filter(binding => binding.type === 'queue')) {
    const existing = online.get(old.name)
    if (!existing && supported(old)) rows.push({ name: old.name, queueName: old.queue_name, queueId: '', ...(old.delivery_delay !== undefined ? { deliveryDelay: old.delivery_delay } : {}), action: 'set', existing: false, editable: true })
    else if (!existing || existing.type !== 'queue') skipped.push(old.name)
  }
  return { rows, skipped: [...new Set(skipped)] }
}
