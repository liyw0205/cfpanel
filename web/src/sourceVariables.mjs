const names = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/
const bytes = value => new TextEncoder().encode(value).length

export function validateSourceVariables(variables) {
  if (!Array.isArray(variables) || variables.length > 100) throw new Error('源码变量最多 100 项')
  const seen = new Set()
  let total = 0
  for (const item of variables) {
    if (!item || typeof item.name !== 'string' || !names.test(item.name) || seen.has(item.name) || !['plain_text', 'json'].includes(item.type) || typeof item.value !== 'string') throw new Error('源码变量名称、类型无效或重复')
    seen.add(item.name)
    if (bytes(item.value) > 16384) throw new Error('源码变量单值最多 16 KiB')
    total += bytes(item.value)
    if (item.type === 'json') {
      try { JSON.parse(item.value) } catch { throw new Error(`变量 ${item.name} 的 JSON 无效`) }
    }
  }
  if (total > 128 * 1024) throw new Error('源码变量总值最多 128 KiB')
}

export function sourceVariableBuildDraft(rows, variables, reserved) {
  validateSourceVariables(variables)
  const merged = rows.map(row => ({ ...row })), occupied = new Set(reserved)
  for (const item of variables) {
    if (occupied.has(item.name)) throw new Error(`变量 ${item.name} 与其他绑定冲突`)
    const row = merged.find(row => row.name.trim() === item.name)
    if (row && (row.type !== item.type || row.editable === false)) throw new Error(`变量 ${item.name} 类型不同或只读，不能覆盖 Secret 或其他配置`)
    if (row) {
      if (row.value !== item.value || row.action === 'delete') Object.assign(row, { value: item.value, action: 'set' })
    } else merged.push({ ...item, action: 'set', existing: false, editable: true })
  }
  if (merged.length > 100) throw new Error('合并后的变量超过 100 项')
  return merged
}

export function sourceVariableResult(receipt, result) {
  if (!receipt?.params || !result?.receipt?.params || receipt.buildId !== result.receipt.buildId || receipt.artifactSha256 !== result.receipt.artifactSha256 || ['sourceId', 'target', 'root', 'config', 'environment'].some(key => receipt.params[key] !== result.receipt.params[key]) || JSON.stringify(receipt.params.variables || []) !== JSON.stringify(result.receipt.params.variables || [])) throw new Error('源码变量与部署来源不一致，请重新构建')
  const variables = result.variables || [], infos = receipt.params.variables || []
  validateSourceVariables(variables)
  if (variables.length !== infos.length || variables.some((row, i) => row.name !== infos[i].name || row.type !== infos[i].type)) throw new Error('源码变量不完整，请重新构建')
  return variables
}

export function workerVariableDraftError(rows) {
  for (const row of rows.filter(row => !row.action || row.action === 'set')) {
    if (!['plain_text', 'secret_text', 'json'].includes(row.type) || typeof row.value !== 'string' || bytes(row.value) > 16384) return '变量值最多 16 KiB，类型必须为普通变量、Secret 或 JSON'
    if (row.type === 'json') { try { JSON.parse(row.value) } catch { return `变量 ${row.name || '未命名'} 的 JSON 无效` } }
  }
  return ''
}
