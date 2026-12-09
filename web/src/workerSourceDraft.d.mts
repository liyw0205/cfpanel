import type { WorkerServiceRow, WorkerQueueRow } from './appTypes'
import type { SourceBuildResult } from './sourceBuildTypes'
export function workerSourceDraft(result: SourceBuildResult, includeServices: boolean, current: { services: WorkerServiceRow[]; queues?: WorkerQueueRow[]; bindings: { name: string; type: string }[]; assetsBinding?: string }, includeQueues?: boolean): { bundle: NonNullable<SourceBuildResult['bundle']>; assets: SourceBuildResult['assets']; receipt: SourceBuildResult['receipt']; services: WorkerServiceRow[]; queues: WorkerQueueRow[] }
