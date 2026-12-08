import type { PagesArtifact, WorkerBundle, WorkerAssets } from './appTypes'

export type SourceBuildAssets = { directory: string; binding: string; config: WorkerAssets['config'] }
export type SourceBuildParams = { sourceId: string; target: 'workers' | 'pages'; root: string; config: string; environment: string; command: string; install: boolean; entry: string; output: string; compatibilityDate: string; compatibilityFlags: string[]; assets?: SourceBuildAssets }
export type SourceBuildSecret = { name: string; value: string }
export type SourceOrigin = { type: 'zip' | 'github'; repository?: string; ref?: string; commit?: string }
export type SourceImport = { sourceId: string; files: number; bytes: number; roots: string[]; configs: string[]; origin?: SourceOrigin }
export type SourceInspection = { params: SourceBuildParams; name: string; environments: string[]; review: string[]; blocked: string[] }
export type SourceBuildReceipt = { buildId: string; params: SourceBuildParams; image: string; wrangler: string; artifactSha256: string; createdAt: string; review: string[]; origin?: SourceOrigin }
export type AppBuildSource = { receipt: SourceBuildReceipt; taskId: string; environment: string; branch?: string; recordedAt: string }
export type SourceBuildResult = { receipt: SourceBuildReceipt; bundle?: WorkerBundle; artifact?: PagesArtifact; assets?: WorkerAssets }
export type SourceBuildStatus = { ready: boolean; message: string; image: string; wrangler: string }
