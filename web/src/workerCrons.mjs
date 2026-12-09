export function normalizeWorkerCrons(values) {
  const invalid = () => { throw new Error('Cron 必须是五字段表达式，不能重复，最多 1000 项；最终语义和账号配额由 Cloudflare 验证') }
  if (!Array.isArray(values) || values.length > 1000) invalid()
  const result = Array.from(values, value => {
    if (typeof value !== 'string' || value.length > 128 || /[\r\n]/.test(value) || !/^[0-9A-Za-z */,#?\t-]+$/.test(value) || value.trim().split(/\s+/).length !== 5) invalid()
    return value.trim().replace(/\s+/g, ' ').toUpperCase()
  })
  if (new Set(result).size !== result.length) invalid()
  return result.sort()
}

export function workerCronSourceDraft(source) {
  if (!source || typeof source !== 'object' || Array.isArray(source) || Object.keys(source).some(key => key !== 'crons')) throw new Error('源码 Cron 配置不完整或含未支持字段，未载入草稿')
  return normalizeWorkerCrons(source.crons)
}

export function workerCronHistoryDraft(detail, accountId, name) {
  if (typeof accountId !== 'string' || !accountId || typeof name !== 'string' || !name || !detail || detail.schema !== 3 || detail.entry?.purpose !== 'cron' || detail.entry.hasCronSnapshot !== true || detail.accountId !== accountId || detail.name !== name || !['modules', 'service_worker'].includes(detail.scriptType)) throw new Error('该历史没有完整的 Cron 快照，未载入草稿')
  const values = normalizeWorkerCrons(detail.crons)
  if (JSON.stringify(values) !== JSON.stringify(detail.crons)) throw new Error('历史 Cron 配置无效，未载入草稿')
  return values
}
