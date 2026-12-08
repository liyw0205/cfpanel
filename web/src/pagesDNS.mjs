export function pagesDNSRequest(preview, action, { confirmation, recordId = '', proxied = true } = {}) {
  if (!preview?.dns?.zone || !/^[a-f0-9]{64}$/.test(preview.fingerprint) || !Number.isSafeInteger(preview.revision) || preview.revision < 1 || confirmation !== preview.hostname || preview.dns.zone.status !== 'active' || preview.dns.zone.paused || preview.dns.pending.length) return
  if (action === 'create') {
    if (!preview.createAllowed || preview.dns.records.length || recordId) return
  } else if (action === 'delete') {
    if (!preview.deletable.includes(recordId) || !preview.dns.records.some(item => item.id === recordId && item.type === 'CNAME' && !item.readOnly && item.content.toLowerCase().replace(/\.$/, '') === preview.target)) return
  } else return
  return { hostname: preview.hostname, zoneId: preview.dns.zone.id, fingerprint: preview.fingerprint, revision: preview.revision, confirmHostname: confirmation, recordId, proxied }
}
