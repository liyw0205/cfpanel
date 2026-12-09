import { validWorkerDurableObject } from './workerDurableObjects.mjs'

const namePattern = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/
const keys = ['name', 'className', 'scriptName', 'environment']

export function workerDurableObjectBuildDraft(rows, bindings, reserved, namespaces, workerName, classes = []) {
  if (!Array.isArray(bindings) || bindings.length > 100 || !Array.isArray(namespaces)) throw new Error('源码 DO 绑定或命名空间列表无效')
  const merged = rows.map(row => ({ ...row })), occupied = new Set(reserved), seen = new Set()
  for (const item of bindings) {
    if (!item || Object.keys(item).some(key => !keys.includes(key)) || typeof item.name !== 'string' || !namePattern.test(item.name) || seen.has(item.name) || !validWorkerDurableObject('a'.repeat(32), item.className, item.scriptName ?? '') || 'scriptName' in item && typeof item.scriptName !== 'string' || 'environment' in item && typeof item.environment !== 'string') throw new Error('源码 DO 绑定名称、类或脚本无效，名称不能重复')
    seen.add(item.name)
    if (item.environment) throw new Error(`DO 绑定 ${item.name} 指定旧式目标环境 ${item.environment}，不能忽略环境载入`)
    if (occupied.has(item.name)) throw new Error(`DO 绑定 ${item.name} 与其他绑定冲突`)
    const script = item.scriptName || workerName
    if (!validWorkerDurableObject('a'.repeat(32), item.className, script) || !script) throw new Error(`DO 绑定 ${item.name} 需要先填写当前 Worker 名称`)
    const proposed = classes.find(row => row.name.trim() === item.name)
    if (proposed) {
      if (script !== workerName || proposed.className !== item.className || merged.some(row => row.name.trim() === item.name)) throw new Error(`DO 绑定 ${item.name} 与新建类配置冲突`)
      continue
    }
    const matches = namespaces.filter(namespace => namespace.class === item.className && namespace.script === script)
    if (matches.length !== 1 || !validWorkerDurableObject(matches[0]?.id, item.className, script)) throw new Error(`DO 绑定 ${item.name} 未找到唯一命名空间 ${script} / ${item.className}；请先明确配置已有命名空间或新 SQLite 类`)
    const target = { namespaceId: matches[0].id, className: item.className, scriptName: script === workerName ? '' : script }
    const row = merged.find(row => row.name.trim() === item.name)
    if (row?.existing && !row.editable) throw new Error(`DO 绑定 ${item.name} 只读，不能载入源码配置`)
    if (row) {
      if (row.namespaceId !== target.namespaceId || row.className !== target.className || (row.scriptName || workerName) !== script || row.action === 'delete') Object.assign(row, target, { action: 'set' })
    } else merged.push({ name: item.name, ...target, action: 'set', existing: false, editable: true })
  }
  if (merged.length + classes.length > 100) throw new Error('合并后的 DO 绑定超过 100 项')
  return merged
}
