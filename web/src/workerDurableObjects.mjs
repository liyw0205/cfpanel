const classNamePattern = /^[A-Za-z_$][A-Za-z0-9_$]{0,127}$/
const scriptName = /^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$/
const namespaceID = /^[a-f0-9]{32}$/

export function validWorkerDurableObject(id, className, script = '') {
  return typeof id === 'string' && namespaceID.test(id) && typeof className === 'string' && classNamePattern.exec(className)?.[0] === className && typeof script === 'string' && (!script || scriptName.test(script))
}

export function workerDurableObjectRows(current) {
  return current.filter(binding => binding.type === 'durable_object_namespace').map(binding => ({ name: binding.name, namespaceId: binding.namespaceId || '', className: binding.className || '', scriptName: binding.scriptName || '', action: 'keep', existing: true, editable: binding.durableObjectEditable === true }))
}

export function workerDurableObjectChanges(rows) {
  return rows.filter(row => row.action !== 'keep').map(row => row.action === 'delete' ? { name: row.name, action: 'delete' } : { name: row.name.trim(), action: 'set', namespaceId: row.namespaceId, className: row.className, ...(row.scriptName ? { scriptName: row.scriptName } : {}) })
}

export function workerDurableObjectHistoryDraft(current, bindings) {
  const rows = workerDurableObjectRows(current), skipped = [], online = new Map(current.map(binding => [binding.name, binding])), historical = new Map(bindings.map(binding => [binding.name, binding]))
  const supported = binding => binding.type === 'durable_object_namespace' && validWorkerDurableObject(binding.namespace_id, binding.class_name, binding.script_name ?? '') && (binding.environment === undefined || binding.environment === null || binding.environment === '') && Object.keys(binding).every(key => ['name', 'type', 'namespace_id', 'class_name', 'script_name', 'environment'].includes(key))
  for (const row of rows) {
    const old = historical.get(row.name)
    if (!row.editable || old && !supported(old)) { skipped.push(row.name); continue }
    if (!old) row.action = 'delete'
    else if (row.namespaceId !== old.namespace_id || row.className !== old.class_name || row.scriptName !== (old.script_name || '')) { row.action = 'set'; row.namespaceId = old.namespace_id; row.className = old.class_name; row.scriptName = old.script_name || '' }
  }
  for (const old of bindings.filter(binding => binding.type === 'durable_object_namespace')) {
    const existing = online.get(old.name)
    if (!existing && supported(old)) rows.push({ name: old.name, namespaceId: old.namespace_id, className: old.class_name, scriptName: old.script_name || '', action: 'set', existing: false, editable: true })
    else if (!existing || existing.type !== 'durable_object_namespace') skipped.push(old.name)
  }
  return { rows, skipped: [...new Set(skipped)] }
}
