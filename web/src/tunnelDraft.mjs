function originKey(value = {}) {
  return Object.fromEntries(Object.entries(value || {}).filter(([key, value]) => value != null && !(['connectTimeout', 'tlsTimeout'].includes(key) && value === '')).sort(([a], [b]) => a.localeCompare(b)))
}

// Compare only fields that the save operation persists, not validation or inactive routing inputs.
export function tunnelDraftKey(value) {
  const configMode = value.configMode || 'simple'
  const ingress = configMode === 'ingress' && value.ingress ? {
    rules: value.ingress.rules.map(rule => ({ id: rule.id, hostname: rule.hostname || '', path: rule.path || '', service: rule.service, originRequest: originKey(rule.originRequest) })),
    fallback: { service: value.ingress.fallback.service, originRequest: value.ingress.fallback.service.startsWith('http_status:') ? {} : originKey(value.ingress.fallback.originRequest) },
  } : undefined
  return JSON.stringify({ configMode, originUrl: configMode === 'simple' ? value.originUrl || '' : '', ingress, originRequest: originKey(value.originRequest), protocol: value.protocol || 'auto', displayName: value.displayName || '' })
}
