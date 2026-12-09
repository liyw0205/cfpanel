import { validWorkerService, workerServiceBuildDraft, workerServiceChanges } from './workerServices.mjs'
import { workerResourceBuildDraft } from './workerResourceSource.mjs'
import { sourceVariableBuildDraft, sourceVariableResult } from './sourceVariables.mjs'

export function createPagesConfigDraft(env) {
  return {
    variables: env.variables.map(item => ({ name: item.name, type: item.type, value: item.value ?? '', action: 'keep', existing: true, editable: item.editable })),
    resources: (env.resources || []).map(item => ({ name: item.name, type: item.type, resource: item.resource || '', jurisdiction: item.jurisdiction || '', action: 'keep', existing: true, editable: !!item.resourceEditable })),
    services: (env.services || []).map(item => ({ name: item.name, service: item.service || '', entrypoint: item.entrypoint || '', environment: item.environment || '', action: 'keep', existing: true, editable: !!item.editable })),
    editCompatibility: false, compatibilityDate: env.compatibilityDate || '',
    compatibilityFlags: (env.compatibilityFlags || []).join(', '), alwaysUseLatest: !!env.alwaysUseLatest,
  }
}

export function pagesConfigChange(draft, environment) {
  const services = workerServiceChanges(draft.services || [])
  const resources = draft.resources.filter(row => row.action !== 'keep').map(row => row.action === 'delete'
    ? { name: row.name.trim(), action: 'delete', type: row.type }
    : { name: row.name.trim(), action: 'set', type: row.type, resource: row.resource, ...(row.jurisdiction ? { jurisdiction: row.jurisdiction } : {}) })
  return {
    environment,
    variables: draft.variables.filter(row => row.action !== 'keep').map(row => row.action === 'delete'
      ? { name: row.name.trim(), action: 'delete' }
      : { name: row.name.trim(), action: 'set', type: row.type, value: row.value }),
    ...(resources.length ? { resources } : {}),
    ...(services.length ? { services } : {}),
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
  for (const row of draft.services || []) {
    const name = row.name.trim()
    if (names.has(name) || row.action !== 'keep' && (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(name) || !row.editable)) return '服务绑定名称无效、重复或不可编辑'
    names.add(name)
    if (row.action === 'set' && !validWorkerService(row.service, row.entrypoint)) return '服务目标或命名入口无效'
  }
  if (changes.variables.length + (changes.resources?.length || 0) + (changes.services?.length || 0) > 100 || changes.variables.reduce((total, row) => total + new TextEncoder().encode(row.value || '').length, 0) > 128 * 1024) return '单次最多修改 100 个变量和绑定，总值最多 128 KiB'
  if (draft.editCompatibility) {
    const date = new Date(`${draft.compatibilityDate}T00:00:00Z`)
    if (!draft.alwaysUseLatest && (!/^20\d{2}-\d{2}-\d{2}$/.test(draft.compatibilityDate) || !Number.isFinite(date.getTime()) || date.toISOString().slice(0, 10) !== draft.compatibilityDate)) return '兼容日期无效'
    const flags = changes.compatibilityFlags
    if (flags.length > 32 || new Set(flags).size !== flags.length || flags.some(flag => !/^[A-Za-z0-9_]{1,64}$/.test(flag))) return '兼容标记无效或重复'
  }
  return changes.variables.length || changes.resources?.length || changes.services?.length || draft.editCompatibility ? '' : '未选择配置变更'
}

export function pagesServiceSourceDraft(draft, env, source, environment) {
  if (env.wranglerManaged) throw new Error('Wrangler 管理的环境不能从面板覆盖服务绑定')
  if (source?.receipt?.params?.target !== 'pages' || source.environment !== environment) throw new Error('源码部署尝试与当前配置环境不一致')
  const services = source.receipt.params.services || []
  if (!services.length) throw new Error('此源码来源没有服务配置')
  const serviceNames = new Set((env.services || []).map(item => item.name))
  const reserved = [...draft.variables, ...draft.resources].map(row => row.name.trim()).concat((env.bindingNames || []).filter(name => !serviceNames.has(name)))
  return { ...draft, services: workerServiceBuildDraft(draft.services || [], services, reserved) }
}

export function pagesResourceSourceDraft(draft, env, source, environment) {
  if (env.wranglerManaged) throw new Error('Wrangler 管理的环境不能从面板覆盖资源绑定')
  if (source?.receipt?.params?.target !== 'pages' || source.environment !== environment) throw new Error('源码部署尝试与当前配置环境不一致')
  const resources = source.receipt.params.resources || []
  if (!resources.length) throw new Error('此源码来源没有资源配置')
  const resourceNames = new Set((env.resources || []).map(item => item.name))
  const reserved = [...draft.variables, ...(draft.services || [])].map(row => row.name.trim()).concat((env.bindingNames || []).filter(name => !resourceNames.has(name)))
  return { ...draft, resources: workerResourceBuildDraft(draft.resources, resources, reserved) }
}

export function pagesVariableSourceDraft(draft, env, source, environment, result) {
  if (env.wranglerManaged) throw new Error('Wrangler 管理的环境不能从面板覆盖普通变量')
  if (source?.receipt?.params?.target !== 'pages' || source.environment !== environment) throw new Error('源码部署尝试与当前配置环境不一致')
  const variables = sourceVariableResult(source.receipt, result)
  if (!variables.length) throw new Error('此源码来源没有变量配置')
  if (variables.some(item => item.type !== 'plain_text')) throw new Error('Pages 配置接口不支持 JSON 变量，未载入任何变量；不会转为普通文本')
  const variableNames = new Set(env.variables.map(item => item.name))
  const reserved = [...draft.resources, ...(draft.services || [])].map(row => row.name.trim()).concat((env.bindingNames || []).filter(name => !variableNames.has(name)))
  const merged = sourceVariableBuildDraft(draft.variables, variables, reserved)
  const total = merged.filter(row => row.action === 'set').reduce((sum, row) => sum + new TextEncoder().encode(row.value).length, 0)
  if (total > 128 * 1024) throw new Error('合并后的变量总值超过 128 KiB')
  return { ...draft, variables: merged }
}
