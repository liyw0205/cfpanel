export function pagesDomainDNSRequest(preview, action, options) {
  if (!preview || preview.action !== action || preview.hostname !== options.hostname || preview.revision !== options.revision || preview.projectFingerprint !== options.projectFingerprint || options.confirmation !== preview.hostname || !preview.dns.zone || preview.dns.pending.length) return;
  const operation = action === 'attach' ? preview.createAllowed ? 'create' : preview.keepAllowed ? 'keep' : '' : action === 'detach' ? 'delete' : options.operation;
  const recordId = operation === 'delete' ? options.recordId || '' : '';
  if (operation === 'create' && !preview.createAllowed || operation === 'keep' && !preview.keepAllowed || operation === 'delete' && !preview.deletable.includes(recordId) || !['create', 'keep', 'delete'].includes(operation)) return;
  return { operation, zoneId: preview.dns.zone.id, recordId, fingerprint: preview.fingerprint, proxied: !!options.proxied };
}
