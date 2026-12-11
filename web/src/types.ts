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
export type AuthorizationStatus = { state: string; certificatePresent: boolean; accountId?: string; zoneId?: string; authMethod?: string; checkedAt: string; stale: boolean; error?: string }
export type DNSTokenStatus = { configured: boolean; state: string; source?: 'global' | 'override' | 'missing'; override?: boolean; revision: number; checkedAt: string; writeState: 'unknown' | 'verified' | 'forbidden'; writeZoneId?: string; writeCheckedAt?: string; error?: string; saved: boolean; enabled: boolean; localRevision: number }
export type AccountProfile = { id: string; name: string; accountId?: string; zoneId?: string; authMethod?: string; revision: number; state: string; certificatePresent: boolean; checkedAt: string; stale: boolean; error?: string; dnsToken?: DNSTokenStatus }
export type DNSZone = { id: string; name: string; status: string; paused: boolean; accountId: string }
export type DNSZonePage = { items: DNSZone[]; page: number; perPage: number; totalPages: number; totalCount: number; search?: string; checkedAt: string; stale: boolean; cacheMiss?: boolean; truncated?: boolean }
export type DNSRecordData = Record<string, unknown>
export type DNSRecord = { id: string; type: string; name: string; content: string; data?: DNSRecordData; settings?: Record<string, unknown>; meta?: Record<string, unknown>; extra?: Record<string, unknown>; comment?: string | null; tags?: string[]; ttl: number; proxied: boolean; priority?: number; fingerprint?: string; modifiedOn?: string; readOnly?: boolean; readOnlyReason?: string }
export type DNSRecordPage = { items: DNSRecord[]; zoneId: string; zoneName: string; accountId: string; page: number; perPage: number; totalPages: number; totalCount: number; search?: string; type?: string; checkedAt: string; stale: boolean; cacheMiss?: boolean; truncated?: boolean }
export type DNSPendingWrite = { id: string; operation: 'create' | 'update' | 'delete'; zoneId: string; recordId?: string; name: string; type: string; createdAt: string; state: 'needs_review' }
export type RemoteTunnel = { id: string; accountId?: string; name: string; createdAt: string; connections: number; remoteState: string }
export type OriginRequest = { httpHostHeader?: string; originServerName?: string; noTLSVerify?: boolean; connectTimeout?: string; tlsTimeout?: string; caPem?: string }
export type IngressRule = { id: string; hostname?: string; path?: string; service: string; originRequest?: OriginRequest }
export type IngressConfig = { rules: IngressRule[]; fallback: { service: string; originRequest?: OriginRequest } }
export type TunnelDiagnostic = { id: string; revision: number; ruleId?: string; checkedAt: string; origin?: string; reachable: boolean; steps: { layer: string; state: string; message: string; durationMs?: number; statusCode?: number }[] }
export type TunnelView = RemoteTunnel & {
  displayName?: string; originUrl: string; configMode?: 'simple' | 'ingress' | 'remote'; configSource?: 'local' | 'cloudflare'; ingress?: IngressConfig; originRequest?: OriginRequest
  ingressRuleCount?: number; ingressHosts?: string[]; protocol: string; revision: number
  ownership: 'managed' | 'external' | 'remote_only'; localConfigState: string
  runtimeMode: string; localRuntimeState: string; autoStart: boolean
  credentialsPresent: boolean; restartRequired: boolean; updatedAt: string
  lastError?: string; dnsRoutes?: string[]
}
export type TunnelEvent = { id: string; tunnelId: string; accountId: string; name: string; kind: 'disconnected' | 'reconnected'; at: string }
export type TunnelConnector = { id: string; version: string; arch: string; run_at: string; conns: { id: string; colo_name: string; opened_at: string; origin_ip: string; is_pending_reconnect: boolean }[] }
export type TrafficSample = { at: string; requestsPerSecond: number | null; errorsPerSecond: number | null; sentBytesPerSecond: number | null; receivedBytesPerSecond: number | null; connections: number | null }
export type TunnelMonitoring = { connectors: TunnelConnector[]; checkedAt: string; stale: boolean; error?: string; samples: TrafficSample[]; metricsAt: string; metricsError?: string }
export type RemoteSnapshot = { items: TunnelView[]; checkedAt: string; stale: boolean; error?: string; events?: TunnelEvent[] }
export type TunnelFilters = { query: string; remote: string; local: string }
