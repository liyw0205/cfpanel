import type { WorkerBinding } from './appTypes'
export type WorkerCompatibility = { date: string; flags: string[] }
export type WorkerBindingRow = { name: string; type: 'plain_text' | 'secret_text'; action: 'keep' | 'set' | 'delete'; value: string; existing: boolean }
export function workerCompatibilityError(value: WorkerCompatibility): string
export function createWorkerHistoryDraft(current: WorkerBinding[], settings: unknown): {
  bindings: WorkerBindingRow[]; compatibility: WorkerCompatibility; skipped: string[]
}
