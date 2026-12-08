export function createPagesConfigDraft(env) {
  return {
    variables: env.variables.map(item => ({ name: item.name, type: item.type, value: item.value ?? '', action: 'keep', existing: true, editable: item.editable })),
    resources: (env.resources || []).map(item => ({ name: item.name, type: item.type, resource: item.resource || '', jurisdiction: item.jurisdiction || '', action: 'keep', existing: true, editable: !!item.resourceEditable })),
    editCompatibility: false, compatibilityDate: env.compatibilityDate || '',
    compatibilityFlags: (env.compatibilityFlags || []).join(', '), alwaysUseLatest: !!env.alwaysUseLatest,
  }
}

export function pagesConfigChange(draft, environment) {
  const resources = draft.resources.filter(row => row.action !== 'keep').map(row => row.action === 'delete'
    ? { name: row.name.trim(), action: 'delete', type: row.type }
    : { name: row.name.trim(), action: 'set', type: row.type, resource: row.resource, ...(row.jurisdiction ? { jurisdiction: row.jurisdiction } : {}) })
  return {
    environment,
    variables: draft.variables.filter(row => row.action !== 'keep').map(row => row.action === 'delete'
      ? { name: row.name.trim(), action: 'delete' }
      : { name: row.name.trim(), action: 'set', type: row.type, value: row.value }),
    ...(resources.length ? { resources } : {}),
    ...(draft.editCompatibility ? {
      ...(!draft.alwaysUseLatest ? { compatibilityDate: draft.compatibilityDate } : {}),
      compatibilityFlags: draft.compatibilityFlags.split(/[,\s]+/).filter(Boolean),
      alwaysUseLatest: draft.alwaysUseLatest,
    } : {}),
  }
}

export function validatePagesConfigDraft(draft) {
  const changes = pagesConfigChange(draft, 'preview'), names = new Set()
  for (const row of draft.variables) {
    const name = row.name.trim()
    if (names.has(name) || row.action !== 'keep' && (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(name) || !row.editable)) return '变量名称无效、重复或不可编辑'
    names.add(name)
    if (row.action === 'set' && (!['plain_text', 'secret_text'].includes(row.type) || new TextEncoder().encode(row.value).length > 16384)) return '变量值最多 16 KiB UTF-8'
  }
  for (const row of draft.resources) {
    const name = row.name.trim()
    if (names.has(name) || row.action !== 'keep' && (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(name) || !row.editable)) return '绑定名称无效、与变量重复或不可编辑'
    names.add(name)
    if (row.action === 'set' && (!['kv_namespace', 'd1', 'r2_bucket'].includes(row.type) || !row.resource || row.type !== 'r2_bucket' && row.jurisdiction || row.type === 'r2_bucket' && !['', 'eu', 'us', 'fedramp', 'fedramp-high'].includes(row.jurisdiction))) return '请重新选择有效资源和管辖区域'
  }
  if (changes.variables.length + (changes.resources?.length || 0) > 100 || changes.variables.reduce((total, row) => total + new TextEncoder().encode(row.value || '').length, 0) > 128 * 1024) return '单次最多修改 100 个变量和资源绑定，总值最多 128 KiB'
  if (draft.editCompatibility) {
    const date = new Date(`${draft.compatibilityDate}T00:00:00Z`)
    if (!draft.alwaysUseLatest && (!/^20\d{2}-\d{2}-\d{2}$/.test(draft.compatibilityDate) || !Number.isFinite(date.getTime()) || date.toISOString().slice(0, 10) !== draft.compatibilityDate)) return '兼容日期无效'
    const flags = changes.compatibilityFlags
    if (flags.length > 32 || new Set(flags).size !== flags.length || flags.some(flag => !/^[A-Za-z0-9_]{1,64}$/.test(flag))) return '兼容标记无效或重复'
  }
  return changes.variables.length || changes.resources?.length || draft.editCompatibility ? '' : '未选择配置变更'
}
