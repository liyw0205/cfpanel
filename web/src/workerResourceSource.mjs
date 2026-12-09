const namePattern = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/
const patterns = { kv_namespace: /^[a-f0-9]{32}$/, d1: /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/, r2_bucket: /^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$/ }

export function workerResourceBuildDraft(rows, resources, reserved) {
  const merged = rows.map(row => ({ ...row })), occupied = new Set(reserved), seen = new Set()
  if (!Array.isArray(resources) || resources.length > 100) throw new Error('源码资源绑定最多 100 项')
  for (const item of resources) {
    const jurisdiction = item.jurisdiction ?? ''
    if (!namePattern.test(item.name) || typeof item.resource !== 'string' || !patterns[item.type]?.test(item.resource) || seen.has(item.name) || (item.type === 'r2_bucket' ? !['', 'eu', 'us', 'fedramp', 'fedramp-high'].includes(jurisdiction) : jurisdiction !== '')) throw new Error('源码资源名称、标识或区域无效，名称不能重复')
    seen.add(item.name)
    if (occupied.has(item.name)) throw new Error(`资源绑定 ${item.name} 与其他绑定冲突`)
    const row = merged.find(row => row.name.trim() === item.name)
    if (row && (row.type !== item.type || row.existing && !row.editable)) throw new Error(`资源绑定 ${item.name} 类型不同或只读，不能载入源码配置`)
    if (row) {
      if (row.resource !== item.resource || row.jurisdiction !== jurisdiction || row.action === 'delete') Object.assign(row, { resource: item.resource, jurisdiction, action: 'set' })
    } else merged.push({ name: item.name, type: item.type, resource: item.resource, jurisdiction, action: 'set', existing: false, editable: true })
  }
  if (merged.length > 100) throw new Error('合并后的资源绑定超过 100 项')
  return merged
}
