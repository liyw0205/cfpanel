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
export type RemoteTunnel = { id: string; name: string; createdAt: string; connections: number; remoteState: string }
export type IngressRule = { id: string; hostname?: string; path?: string; service: string }
export type IngressConfig = { rules: IngressRule[]; fallback: { service: string } }
export type TunnelView = RemoteTunnel & {
  displayName?: string; originUrl: string; configMode?: 'simple' | 'ingress'; ingress?: IngressConfig
  ingressRuleCount?: number; ingressHosts?: string[]; protocol: string; revision: number
  ownership: 'managed' | 'external' | 'remote_only'; localConfigState: string
  runtimeMode: string; localRuntimeState: string; autoStart: boolean
  credentialsPresent: boolean; restartRequired: boolean; updatedAt: string
  lastError?: string; dnsRoutes?: string[]
}
export type RemoteSnapshot = { items: TunnelView[]; checkedAt: string; stale: boolean; error?: string; dnsError?: string }
export type TunnelFilters = { query: string; remote: string; local: string }
