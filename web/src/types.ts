export type Config = {
  schemaVersion: number; revision: number
  server: { bind: string; port: number; publicBaseUrl: string }
  cloudflared: { binaryMode: string; checkIntervalHours: number }
  runtime: { mode: string; systemdScope: string; autoStartDefault: boolean }
  tunnelDefaults: { originUrl: string; protocol: string }
  update: { channel: string; checkIntervalHours: number }
}
export type BinaryStatus = { installed: boolean; usable: boolean; currentVersion: string; platform: string; binaryMode: string; installMethod?: 'pkg' | 'github' | 'external'; error?: string }
export type UpdateInfo = { current: string; latest: string; available: boolean; installable: boolean; reason?: string; error?: string; stale: boolean; checkedAt: string; url?: string; packageVersion?: string }
export type SourceTest = { id: string; ok: boolean; latencyMs: number; version?: string; asset?: string; bytes: number; error?: string }
export type Task = { taskId: string; kind: string; automatic?: boolean; targetId: string; phase: string; state: string; error?: string; canCancel: boolean; canResume?: boolean; startedAt: string; changedAt?: string; finishedAt?: string; deadlineAt?: string; bytes: number; total: number; result?: Record<string, unknown>; url?: string }
export type Status = { version: string; instanceId: string; port: number; configuredPort: number; restartRequired: boolean; dataDir: string; startedAt: string }
export type PanelServiceStatus = { supported: boolean; installed: boolean; available: boolean; enabled: boolean; bootReady: boolean; scope?: string; unit?: string; error?: string }
export type AuthorizationStatus = { state: string; certificatePresent: boolean; accountId?: string; checkedAt: string; stale: boolean; error?: string }
export type DNSTokenStatus = { configured: boolean; state: string; source?: 'global' | 'override' | 'missing'; override?: boolean; revision: number; checkedAt: string; writeState: 'unknown' | 'verified' | 'forbidden'; writeZoneId?: string; writeCheckedAt?: string; error?: string; saved: boolean; enabled: boolean; localRevision: number }
export type AccountProfile = { id: string; name: string; accountId?: string; revision: number; state: string; certificatePresent: boolean; checkedAt: string; stale: boolean; error?: string; dnsToken?: DNSTokenStatus }
export type DNSZone = { id: string; name: string; status: string; paused: boolean; accountId: string }
export type DNSZonePage = { items: DNSZone[]; page: number; perPage: number; totalPages: number; totalCount: number; search?: string; checkedAt: string; stale: boolean; cacheMiss?: boolean; truncated?: boolean }
export type DNSRecordData = Record<string, unknown>
export type DNSRecord = { id: string; type: string; name: string; content: string; data?: DNSRecordData; settings?: Record<string, unknown>; meta?: Record<string, unknown>; extra?: Record<string, unknown>; comment?: string | null; tags?: string[]; ttl: number; proxied: boolean; priority?: number; fingerprint?: string; modifiedOn?: string; readOnly?: boolean; readOnlyReason?: string }
export type DNSRecordPage = { items: DNSRecord[]; zoneId: string; zoneName: string; accountId: string; page: number; perPage: number; totalPages: number; totalCount: number; search?: string; type?: string; checkedAt: string; stale: boolean; cacheMiss?: boolean; truncated?: boolean }
export type TunnelDNSCandidate = { accountId: string; zoneId: string; zoneName: string; recordId: string; name: string; type: string; target: string; proxied: boolean; checkedAt: string }
export type DNSScanResult = { scope: 'current' | 'selected' | 'all'; complete: boolean; partial: boolean; reason?: string; cursor?: string; expiresAt: string; retryAt?: string; zones: { zone: DNSZone; nextPage: number; totalPages: number; totalCount: number; complete: boolean }[]; zoneCount: number; completedZones: number; pages: number; candidates: number; requests: number; zoneListingDone: boolean; items: TunnelDNSCandidate[] }
export type DNSBinding = { accountId: string; zoneId: string; recordId: string; name: string; type: string; target: string; proxied: boolean; source: 'panel' | 'discovered'; verificationState: string; checkedAt: string }
export type DNSPendingWrite = { id: string; operation: 'create' | 'update' | 'delete'; zoneId: string; recordId?: string; name: string; type: string; createdAt: string; state: 'needs_review' }
export type RemoteTunnel = { id: string; accountId?: string; name: string; createdAt: string; connections: number; remoteState: string }
export type IngressRule = { id: string; hostname?: string; path?: string; service: string }
export type IngressConfig = { rules: IngressRule[]; fallback: { service: string } }
export type TunnelView = RemoteTunnel & {
  displayName?: string; originUrl: string; configMode?: 'simple' | 'ingress'; ingress?: IngressConfig
  ingressRuleCount?: number; ingressHosts?: string[]; protocol: string; revision: number
  ownership: 'managed' | 'external' | 'remote_only'; localConfigState: string
  runtimeMode: string; localRuntimeState: string; autoStart: boolean
  credentialsPresent: boolean; restartRequired: boolean; updatedAt: string
  lastError?: string; dnsRoutes?: string[]; dnsBindings?: DNSBinding[]
}
export type RemoteSnapshot = { items: TunnelView[]; checkedAt: string; stale: boolean; error?: string; dnsError?: string }
export type TunnelFilters = { query: string; remote: string; local: string }
