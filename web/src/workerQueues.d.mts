import type { WorkerBinding, WorkerQueueRow } from './appTypes'
export function validWorkerQueueName(name: string): boolean
export function workerQueueRows(current: WorkerBinding[]): WorkerQueueRow[]
export function workerQueueChanges(rows: WorkerQueueRow[]): { name: string; action: string; queueName?: string; queueId?: string }[]
export function workerQueueBuildDraft(rows: WorkerQueueRow[], queues: { name: string; queueName: string }[], reserved: string[]): WorkerQueueRow[]
export function workerQueueHistoryDraft(current: WorkerBinding[], bindings: Record<string, unknown>[]): { rows: WorkerQueueRow[]; skipped: string[] }
