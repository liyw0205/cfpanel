const bindingName = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/
const serviceName = /^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$/

export function validWorkerService(service, entrypoint = '') {
  return typeof service === 'string' && serviceName.test(service) && typeof entrypoint === 'string' && (!entrypoint || bindingName.test(entrypoint))
}

export function workerServiceRows(current) {
  return current.filter(binding => binding.type === 'service').map(binding => ({ name: binding.name, service: binding.service || '', entrypoint: binding.entrypoint || '', action: 'keep', existing: true, editable: binding.serviceEditable === true }))
}

export function workerServiceChanges(rows) {
  return rows.filter(row => row.action !== 'keep').map(row => row.action === 'delete' ? { name: row.name, action: 'delete' } : { name: row.name.trim(), action: 'set', service: row.service, ...(row.entrypoint ? { entrypoint: row.entrypoint } : {}) })
}

export function workerServiceBuildDraft(rows, services, reserved) {
  const merged = rows.map(row => ({ ...row })), seen = new Set(), occupied = new Set(reserved)
  if (services.length > 100) throw new Error('服务绑定最多 100 项')
  for (const item of services) {
    if (!bindingName.test(item.name) || !validWorkerService(item.service, item.entrypoint ?? '') || seen.has(item.name)) throw new Error('源码服务绑定名称、目标或入口无效，名称不能重复')
    seen.add(item.name)
    if (occupied.has(item.name)) throw new Error(`服务绑定 ${item.name} 与变量、资源、静态资源或只读绑定冲突`)
    const row = merged.find(row => row.name.trim() === item.name)
    if (row?.existing && !row.editable) throw new Error(`服务绑定 ${item.name} 为只读，不能载入源码配置`)
    if (row) Object.assign(row, { service: item.service, entrypoint: item.entrypoint || '', action: 'set' })
    else merged.push({ name: item.name, service: item.service, entrypoint: item.entrypoint || '', action: 'set', existing: false, editable: true })
  }
  if (merged.filter(row => row.action !== 'delete').length > 100) throw new Error('合并后的服务绑定超过 100 项')
  return merged
}

export function workerServiceHistoryDraft(current, bindings) {
  const rows = workerServiceRows(current), skipped = [], online = new Map(current.map(binding => [binding.name, binding])), historical = new Map(bindings.map(binding => [binding.name, binding]))
  const supported = binding => binding.type === 'service' && validWorkerService(binding.service, binding.entrypoint ?? '') && (binding.environment === undefined || binding.environment === null || binding.environment === '') && Object.keys(binding).every(key => ['name', 'type', 'service', 'entrypoint', 'environment'].includes(key))
  for (const row of rows) {
    const old = historical.get(row.name)
    if (!row.editable || old && !supported(old)) { skipped.push(row.name); continue }
    if (!old) row.action = 'delete'
    else if (row.service !== old.service || row.entrypoint !== (old.entrypoint || '')) { row.action = 'set'; row.service = old.service; row.entrypoint = old.entrypoint || '' }
  }
  for (const old of bindings.filter(binding => binding.type === 'service')) {
    const existing = online.get(old.name)
    if (!existing && supported(old)) rows.push({ name: old.name, service: old.service, entrypoint: old.entrypoint || '', action: 'set', existing: false, editable: true })
    else if (!existing || existing.type !== 'service') skipped.push(old.name)
  }
  return { rows, skipped: [...new Set(skipped)] }
}
