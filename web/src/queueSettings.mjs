export function queueSettingsDraft(queue) {
  return { delay: queue?.settings.delivery_delay ?? '', retention: queue?.settings.message_retention_period ?? '', paused: 'keep' }
}

export function queueSettingsPatch(queue, draft) {
  const patch = {}
  for (const [key, field, min, max] of [['delivery_delay', 'delay', 0, 86400], ['message_retention_period', 'retention', 60, 1209600]]) {
    const raw = draft[field]
    if (raw === '') continue
    const value = Number(raw)
    if (!Number.isInteger(value) || value < min || value > max) throw new Error(field === 'delay' ? '投递延迟需为 0 至 86400 秒的整数' : '消息保留时间需为 60 至 1209600 秒的整数')
    if (!queue || value !== queue.settings[key]) patch[key] = value
  }
  if (!['keep', 'pause', 'resume'].includes(draft.paused)) throw new Error('投递状态无效')
  if (queue && draft.paused !== 'keep') {
    const value = draft.paused === 'pause'
    if (queue.settings.delivery_paused !== value) patch.delivery_paused = value
  }
  return patch
}

export function queueRetentionRisk(queue, patch) {
  return !!queue && patch.message_retention_period !== undefined && (queue.settings.message_retention_period === undefined || patch.message_retention_period < queue.settings.message_retention_period)
}

export function queueDeleteReady(preview) {
  return !!preview && preview.scanComplete === true && Array.isArray(preview.blockers) && preview.blockers.length === 0 && Array.isArray(preview.references) && preview.references.length === 0 && /^[a-f0-9]{64}$/.test(preview.fingerprint)
}
