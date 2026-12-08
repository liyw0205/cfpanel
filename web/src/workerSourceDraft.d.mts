import type { WorkerServiceRow } from './appTypes'
import type { SourceBuildResult } from './sourceBuildTypes'
export function workerSourceDraft(result: SourceBuildResult, includeServices: boolean, current: { services: WorkerServiceRow[]; bindings: { name: string; type: string }[]; assetsBinding?: string }): { bundle: NonNullable<SourceBuildResult['bundle']>; assets: SourceBuildResult['assets']; receipt: SourceBuildResult['receipt']; services: WorkerServiceRow[] }
