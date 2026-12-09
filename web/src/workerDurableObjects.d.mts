import type { WorkerBinding, WorkerDurableObjectRow } from './appTypes'
export function validWorkerDurableObject(id: string, className: string, script?: string): boolean
export function workerDurableObjectRows(current: WorkerBinding[]): WorkerDurableObjectRow[]
export function workerDurableObjectChanges(rows: WorkerDurableObjectRow[]): { name: string; action: string; namespaceId?: string; className?: string; scriptName?: string }[]
export function workerDurableObjectHistoryDraft(current: WorkerBinding[], bindings: Record<string, unknown>[]): { rows: WorkerDurableObjectRow[]; skipped: string[] }
