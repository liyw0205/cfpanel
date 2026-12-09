import type { PagesArtifact, WorkerBundle, WorkerAssets } from './appTypes'
import type { QueueConsumerSettings } from './queueTypes'

export type SourceBuildAssets = { directory: string; binding: string; config: WorkerAssets['config'] }
export type SourceBuildService = { name: string; service: string; entrypoint?: string }
export type SourceBuildResource = { name: string; type: 'kv_namespace' | 'd1' | 'r2_bucket'; resource: string; jurisdiction?: string }
export type SourceBuildDurableObject = { name: string; className: string; scriptName?: string; environment?: string }
export type SourceBuildQueue = { name: string; queueName: string; deliveryDelay?: number }
export type SourceBuildQueueConsumer = { queueName: string; deadLetterQueue?: string; settings: QueueConsumerSettings }
export type SourceBuildCronTriggers = { crons: string[] }
export type SourceBuildVariableInfo = { name: string; type: 'plain_text' | 'json'; valueSha256: string }
export type SourceBuildVariable = { name: string; type: 'plain_text' | 'json'; value: string }
export type SourceBuildParams = { sourceId: string; target: 'workers' | 'pages'; root: string; config: string; environment: string; command: string; install: boolean; entry: string; output: string; compatibilityDate: string; compatibilityFlags: string[]; assets?: SourceBuildAssets; services?: SourceBuildService[]; queues?: SourceBuildQueue[]; queueConsumers?: SourceBuildQueueConsumer[]; cronTriggers?: SourceBuildCronTriggers; resources?: SourceBuildResource[]; variables?: SourceBuildVariableInfo[]; durableObjects?: SourceBuildDurableObject[] }
export type SourceBuildSecret = { name: string; value: string }
export type SourceOrigin = { type: 'zip' | 'github'; repository?: string; ref?: string; commit?: string }
export type GitHubSource = { type: 'github'; repository: string; ref: string; commit: string }
export type GitHubSelection = { repository: string; ref: string }
export type SourceUpdateCandidate = { kind: 'ref' | 'release'; ref: string; commit?: string; comparison?: 'ahead' | 'behind' | 'identical' | 'diverged'; aheadBy: number; behindBy: number; defaultBranch?: boolean; name?: string; body?: string; bodyTruncated?: boolean; publishedAt?: string; error?: string }
export type SourceUpdateCheck = { origin: GitHubSource; checkedAt?: string; attemptedAt: string; nextCheckAt: string; retryAfter: string; candidates: SourceUpdateCandidate[]; noRelease: boolean; error?: string }
export type SourceImport = { sourceId: string; files: number; bytes: number; roots: string[]; configs: string[]; origin?: SourceOrigin }
export type SourceInspection = { params: SourceBuildParams; name: string; environments: string[]; review: string[]; blocked: string[] }
export type SourceBuildReceipt = { buildId: string; params: SourceBuildParams; image: string; wrangler: string; artifactSha256: string; createdAt: string; review: string[]; origin?: SourceOrigin }
export type AppBuildSource = { receipt: SourceBuildReceipt; taskId: string; environment: string; branch?: string; recordedAt: string }
export type SourceBuildResult = { receipt: SourceBuildReceipt; bundle?: WorkerBundle; artifact?: PagesArtifact; assets?: WorkerAssets; variables?: SourceBuildVariable[] }
export type SourceBuildStatus = { ready: boolean; message: string; image: string; wrangler: string }
