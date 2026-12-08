import type { WorkerBinding, WorkerServiceRow } from './appTypes'
export function validWorkerService(service: string, entrypoint?: string): boolean
export function workerServiceRows(current: WorkerBinding[]): WorkerServiceRow[]
export function workerServiceChanges(rows: WorkerServiceRow[]): { name: string; action: string; service?: string; entrypoint?: string }[]
export function workerServiceHistoryDraft(current: WorkerBinding[], bindings: Record<string, unknown>[]): { rows: WorkerServiceRow[]; skipped: string[] }
