function originKey(value = {}) {
  return Object.fromEntries(Object.entries(value || {}).filter(([key, value]) => value != null && !(['connectTimeout', 'tlsTimeout'].includes(key) && value === '')).sort(([a], [b]) => a.localeCompare(b)))
}

// Build the create request with only fields the server accepts. Validation-only
// form fields such as sampleUrl must not leak into the tunnel create payload.
export function tunnelCreatePayload(value) {
  const configMode = value.configMode === 'ingress' ? 'ingress' : 'simple'
  return {
    accountId: value.accountId || '',
    configSource: value.configSource || '',
    name: value.name || '',
    originUrl: configMode === 'simple' ? value.originUrl || '' : '',
    configMode,
    ...(configMode === 'ingress' ? { ingress: value.ingress } : {}),
    originRequest: value.originRequest || {},
    protocol: value.protocol || 'auto',
    autoStart: !!value.autoStart,
    startAfterCreate: !!value.startAfterCreate,
    domain: value.domain || '',
    overwriteDNS: !!value.overwriteDNS,
    confirmOverwriteDNS: !!value.confirmOverwriteDNS,
  }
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
