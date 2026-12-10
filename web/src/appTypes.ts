import type { DNSPendingWrite, DNSRecord, DNSZone } from './types'
import type { AppBuildSource } from './sourceBuildTypes'

export type ServiceTokenStatus = { configured: boolean; saved: boolean; enabled: boolean; source: 'global' | 'override' | 'missing'; revision: number; effectiveRevision: number }
export type AppAccount = {
  id: string
  name: string
  accountId?: string
  configured: boolean
  revision: number
  source: 'global' | 'override' | 'missing'
  override: boolean
  verifiedService?: string
  checkedAt: string
  services?: string[]
  tokens?: Record<string, ServiceTokenStatus>
}
export type AppAccounts = { items: AppAccount[]; global: AppAccount }
export type CloudApplication = { name: string; provider: string; modifiedAt?: string; createdAt?: string; domains?: string[]; url?: string; deployment?: string; source?: string; etag?: string; tag?: string; hasModules?: boolean; hasAssets?: boolean }
export type AppSnapshot = { items: CloudApplication[]; records?: WorkerRecord[]; checkedAt: string; stale: boolean; cacheMiss: boolean; discoverySource?: string; discoveryLimited?: boolean }
export type WorkerBinding = { name: string; type: string; text?: string; value?: unknown; variableEditable?: boolean; resource?: string; jurisdiction?: string; resourceEditable?: boolean; service?: string; entrypoint?: string; serviceEditable?: boolean; queueName?: string; deliveryDelay?: number; queueEditable?: boolean; namespaceId?: string; className?: string; scriptName?: string; durableObjectEditable?: boolean; sensitive: boolean }
export type WorkerNamespace = { id: string; name: string; class: string; script: string }
export type WorkerDurableObjectRow = { name: string; namespaceId: string; className: string; scriptName: string; action: 'keep' | 'set' | 'delete'; existing: boolean; editable: boolean }
export type WorkerDurableObjectClass = { name: string; className: string }
export type WorkerServiceRow = { name: string; service: string; entrypoint: string; environment?: string; action: 'keep' | 'set' | 'delete'; existing: boolean; editable: boolean }
export type WorkerQueueRow = { name: string; queueName: string; queueId: string; deliveryDelay?: number; action: 'keep' | 'set' | 'delete'; existing: boolean; editable: boolean }
export type WorkerTailConsumer = { service: string; environment?: string; namespace?: string }
export type WorkerStreamingTailConsumer = { service: string }
export type WorkerObservability = {
  enabled?: boolean; head_sampling_rate?: number | null; redact_query_string?: boolean
  agents?: { enabled?: boolean; head_sampling_rate?: number | null; persist?: boolean } | null
  issues?: { enabled?: boolean } | null
  logs?: { enabled?: boolean; invocation_logs?: boolean; head_sampling_rate?: number | null; persist?: boolean; destinations?: string[] } | null
  traces?: { enabled?: boolean; head_sampling_rate?: number | null; persist?: boolean; destinations?: string[]; propagation_policy?: 'authenticated' | 'accept' | null } | null
}
export type WorkerScriptSettings = {
  logpush?: boolean
  tags?: string[]
  tail_consumers?: WorkerTailConsumer[]
  tailConsumersEditable?: boolean
  streaming_tail_consumers?: WorkerStreamingTailConsumer[]
  streamingTailConsumersEditable?: boolean
  observability?: WorkerObservability | null
  observabilityEditable?: boolean
}
export type WorkerResource = { id: string; name: string; type: string; jurisdiction?: string; createdAt?: string }
export type ManagedResource = { id: string; provider: 'workers' | 'pages'; ownership: 'created' | 'referenced'; resource: WorkerResource; revision: number; createdAt: string; deleteIntent?: { taskId: string; fingerprint: string; createdAt: string }; kvIntent?: { taskId: string; mode: 'write' | 'delete' | 'import'; requestSha256: string; targets: import('./kvContent').KVKeyState[]; createdAt: string }; d1Intent?: import('./d1Mutation').D1MutationIntent; d1History?: import('./d1Mutation').D1Execution[]; r2Intent?: import('./r2Content').R2MutationIntent }
export type ResourceDeletePreview = { record: ManagedResource; remote?: WorkerResource; references: { provider: string; application: string; environment: string; versionId?: string; binding: string }[]; blockers: string[]; scanComplete: boolean; fingerprint: string; checkedAt: string }
export type ResourceCreateIntent = { taskId: string; provider: 'workers' | 'pages'; type: string; name: string; jurisdiction?: string; resourceId?: string; createdAt: string }
export type WorkerResourceRow = { name: string; type: string; resource: string; jurisdiction: string; action: 'keep' | 'set' | 'delete'; existing: boolean; editable: boolean }
export type WorkerDetails = { name: string; etag: string; tag: string; modifiedAt: string; hasModules: boolean; hasAssets: boolean; compatibilityDate: string; compatibilityFlags: string[]; bindings: WorkerBinding[]; scriptSettings: WorkerScriptSettings; fingerprint: string }
export type WorkerRecord = { profileId: string; accountId: string; provider: string; name: string; ownership: string; status?: 'ready' | 'deploying' | 'unknown' | 'failed'; taskId?: string; revision: number; fingerprint: string; buildSource?: AppBuildSource; rollback?: WorkerRollbackState; cronIntent?: { fingerprint: string; taskId: string; createdAt: string }; domainIntent?: { action: 'attach' | 'detach'; hostname: string; taskId: string }; pagesDomainIntent?: { action: 'attach' | 'detach' | 'retry'; hostname: string; taskId: string; accepted?: boolean; dns?: PagesDomainDNSIntent }; pagesConfigIntent?: { environment: string; secretWrite: boolean; accepted: boolean; taskId: string; buildWrite?: boolean; resourceWrite?: boolean; serviceWrite?: boolean }; pagesDeleteIntent?: { projectId: string; fingerprint: string; taskId: string; startedAt: string }; accessIntent?: { scope: string; action: string; pattern?: string; routeId?: string; enabled?: boolean; previews?: boolean; taskId: string }; deleteIntent?: { tag: string; etag: string; fingerprint: string; taskId: string; createdAt: string; plan?: WorkerDeletionPlan }; pages?: { kind: string; action?: string; targetDeploymentId?: string; commitHash?: string; projectId?: string; deploymentId?: string; environment?: string; branch?: string; productionBranch: string; artifactSha256?: string }; createdAt: string; updatedAt: string }
export type WorkerSnapshot = { worker?: WorkerDetails; record?: WorkerRecord; checkedAt: string; cacheMiss: boolean; stale: boolean }
export type WorkerRollbackState = { status: 'unknown' | 'rejected' | 'verified' | 'acknowledged'; taskId: string; workerTag: string; beforeDeploymentId: string; targetVersionId: string; requiresSecrets: boolean; resultDeploymentId?: string }
export type WorkerDeploymentsSnapshot = { items: { id: string; created_on: string; versions: { version_id: string; percentage: number }[] }[]; record?: WorkerRecord; workerTag: string; fingerprint: string; latestVersionId: string; checkedAt: string }
export type WorkerModule = { name: string; type: string; content: string }
export type WorkerBundle = { mainModule: string; modules: WorkerModule[] }
export type WorkerLiveExport = { type: 'worker' | 'durable-object'; state?: 'created'; storage?: 'sqlite' | 'legacy-kv'; cache?: { enabled: boolean } }
export type WorkerEditor = { worker: WorkerDetails; source: string; moduleName: string; versionId: string; deploymentId: string; fingerprint: string; revision: number; bundle: WorkerBundle; bundleSha256: string; liveExports?: Record<string, WorkerLiveExport>; versioned?: boolean; versionNumber?: number; sourceMaps?: WorkerModule[] }
export type WorkerDomain = { id: string; hostname: string; service: string; environment: string; zone_id: string; zone_name: string; cert_id?: string; enabled?: boolean; previews_enabled?: boolean; fingerprint: string }
export type WorkerDomainsSnapshot = { items: WorkerDomain[]; record?: WorkerRecord; checkedAt: string; cacheMiss: boolean; stale: boolean }
export type WorkerZonesSnapshot = { items: { id: string; name: string; status: string; paused: boolean }[]; checkedAt: string; cacheMiss: boolean; stale: boolean }
export type WorkerRoute = { id: string; pattern: string; script: string; fingerprint: string; editable: boolean }
export type WorkerDev = { enabled: boolean; previews_enabled: boolean; hostname?: string; addressError?: string; fingerprint: string }
export type WorkerAccessSnapshot = { scope: string; items: WorkerRoute[]; zone?: WorkerZonesSnapshot['items'][number]; dev?: WorkerDev; record?: WorkerRecord; fingerprint: string; checkedAt: string; cacheMiss: boolean; stale: boolean }
export type WorkerCron = { cron: string; created_on?: string; modified_on?: string; editable: boolean }
export type WorkerCronsSnapshot = { items: WorkerCron[]; record?: WorkerRecord; fingerprint: string; checkedAt: string; cacheMiss: boolean; stale: boolean; editable: boolean }
export type WorkerDeletionPlan = { detach: boolean; snapshotId: string; identityFingerprint: string; credentialFingerprint: string; stage: 'ready' | 'submitted'; steps: { kind: 'domain' | 'route'; id: string; zoneId: string; name: string; fingerprint: string; state: 'ready' | 'submitted' | 'verified' }[] }
export type WorkerDeletePreview = { name: string; tag: string; etag: string; modifiedAt: string; hasAssets: boolean; fingerprint: string; domains: WorkerDomain[]; routes: WorkerRoute[]; namespaces: { id: string; name: string; class: string; script: string }[]; preserved: WorkerResource[]; dev?: WorkerDev; blockers: string[]; cleanup: boolean; detachRoutes: (WorkerRoute & { zoneId: string })[]; identityFingerprint: string }
export type WorkerDeleteSnapshot = { preview?: WorkerDeletePreview; record?: WorkerRecord; outcome?: 'absent' | 'present' | 'replaced'; checkedAt: string; cacheMiss: boolean; stale: boolean }
export type WorkerHistoryEntry = {
  purpose?: 'delete' | 'cron' | 'version' | 'configuration'
  id: string; accountId: string; name: string; createdAt: string
  versionId: string; deploymentId: string; fingerprint: string
  bundleSha256: string; settingsSha256: string; moduleCount: number
  hasAssets: boolean; hasCronSnapshot?: boolean; size: number; sha256: string
  versionNumber?: number; sourceMapCount?: number; artifactSha256?: string; combinedSettingsSha256?: string
  domainCount?: number; routeCount?: number; cronCount?: number
}
export type WorkerHistoryConfiguration = {
  workerFingerprint: string; contentFingerprint: string
  routing: { accountId: string; name: string; tag: string; domains: (WorkerDomain & { editable: boolean })[]; routes: (WorkerRoute & { zoneId: string; zoneName: string })[]; dev: WorkerDev; sourceFingerprint: string; digest: string }
  crons: { items: WorkerCron[]; sourceFingerprint: string; editable: boolean; digest: string }
}
export type WorkerHistoryDetail = {
  schema: number; id: string; accountId: string; name: string
  entry: WorkerHistoryEntry; bundle: WorkerBundle; settings: Record<string, unknown>
  scriptType?: 'modules' | 'service_worker'; deletion?: WorkerDeletePreview; crons?: string[]
  version?: { number: number; createdAt: string; sourceMaps: WorkerModule[] }
  configuration?: WorkerHistoryConfiguration
}
export type WorkerConfigurationChange = { section: string; key: string; action: 'same' | 'change' | 'add' | 'remove'; current: string; snapshot: string; readOnly: boolean }
export type WorkerConfigurationPreview = {
  accountId: string; name: string; snapshotId: string; revision: number; fingerprint: string; checkedAt: string
  changes: WorkerConfigurationChange[]; issues: { code: string; key?: string; message: string }[]
}

export type PagesArtifact = { files: { name: string; content: string }[] }
export type WorkerAssets = { artifact: PagesArtifact; binding: string; config: { html_handling: string; not_found_handling: string; run_worker_first: boolean } }
export type PagesDeployment = { id: string; environment: string; url: string; created_on: string; uses_functions?: boolean; latest_stage: { name: string; status: string }; deployment_trigger?: { type?: string; metadata?: { branch?: string; commit_hash?: string; commit_message?: string } } }
export type PagesBuildSettings = { command: string; root: string; output: string; caching?: boolean; editable: boolean; repository?: string }
export type PagesProject = {
  id: string; name: string; productionBranch: string; createdAt: string; domains: string[]; subdomain?: string; source: string; fingerprint: string; deployment?: PagesDeployment
  hasFunctions: boolean; functionsKnown: boolean
  build?: PagesBuildSettings
  environments: Record<string, { compatibilityDate?: string; compatibilityFlags: string[]; alwaysUseLatest?: boolean; wranglerManaged?: boolean; variables: { name: string; type: string; value?: string; editable?: boolean }[]; resources?: WorkerBinding[]; services?: { name: string; service: string; entrypoint?: string; environment?: string; editable: boolean }[]; bindingNames?: string[]; bindingCounts: Record<string, number> }>
}
export type PagesConfigDraft = {
  resources: WorkerResourceRow[]
  services: WorkerServiceRow[]
  variables: { name: string; type: string; value: string; action: 'keep' | 'set' | 'delete'; existing: boolean; editable?: boolean }[]
  editCompatibility: boolean; compatibilityDate: string; compatibilityFlags: string; alwaysUseLatest: boolean
}
export type PagesSnapshot = { project?: PagesProject; record?: WorkerRecord; deployment?: PagesDeployment; checkedAt: string; cacheMiss: boolean; stale: boolean }
export type PagesDomain = { id: string; domainId: string; name: string; status: string; zoneId?: string; createdAt: string; certificateAuthority?: string; validationStatus?: string; validationMethod?: string; verificationStatus?: string; txtName?: string; txtValue?: string; fingerprint: string }
export type PagesDomainsSnapshot = { items: PagesDomain[]; record?: WorkerRecord; checkedAt: string; cacheMiss: boolean; stale: boolean }
export type PagesDomainDNSIntent = { operation: 'create' | 'keep' | 'delete'; stage: 'domain' | 'dns_ready' | 'dns_submitted' | 'dns_verified'; zoneId: string; target: string; recordId?: string; taskId?: string }
export type PagesDomainDNSPreview = { action: string; hostname: string; target: string; projectFingerprint: string; domainFingerprint: string; revision: number; dns: PagesDNSPreview['dns']; createAllowed: boolean; keepAllowed: boolean; deletable: string[]; fingerprint: string; checkedAt: string }
export type PagesDNSPreview = { hostname: string; target: string; projectId: string; projectFingerprint: string; domainFingerprint: string; revision: number; dns: { zones: DNSZone[]; zone?: DNSZone; records: DNSRecord[]; pending: DNSPendingWrite[]; fingerprint: string }; createAllowed: boolean; deletable: string[]; fingerprint: string; checkedAt: string }
export type PagesDeleteSnapshot = { preview?: { project: PagesProject; domains: PagesDomain[]; fingerprint: string }; record?: WorkerRecord; outcome?: 'absent' | 'present' | 'replaced'; checkedAt: string; cacheMiss: boolean; stale: boolean }
export type PagesHistorySnapshot = { items: PagesDeployment[]; page: number; environment: string; hasNext: boolean; checkedAt: string; cacheMiss: boolean; stale: boolean }
export type PagesLogsSnapshot = { data: { ts: string; line: string }[]; total: number; deploymentId: string; deployment?: PagesDeployment; includes_container_logs: boolean; truncated: boolean; checkedAt: string; cacheMiss: boolean; stale: boolean }
