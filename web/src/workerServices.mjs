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
