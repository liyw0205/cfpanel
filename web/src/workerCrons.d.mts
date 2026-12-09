import type { WorkerHistoryDetail } from './appTypes'
export function normalizeWorkerCrons(values: unknown): string[]
export function workerCronSourceDraft(source: unknown): string[]
export function workerCronHistoryDraft(detail: WorkerHistoryDetail, accountId: string | undefined, name: string): string[]
