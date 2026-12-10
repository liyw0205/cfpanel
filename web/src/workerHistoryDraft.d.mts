import type { WorkerBinding, WorkerServiceRow, WorkerDurableObjectRow, WorkerQueueRow } from './appTypes'
import type { WorkerObservabilityChange } from './workerObservability.mjs'
export type WorkerCompatibility = { date: string; flags: string[] }
export type WorkerTailConsumer = { service: string; environment?: string; namespace?: string }
export type WorkerScriptSettingsChange = { logpush?: boolean; tags?: string[]; tailConsumers?: WorkerTailConsumer[]; streamingTailConsumers?: { service: string }[]; observability?: WorkerObservabilityChange | null }
export type WorkerBindingRow = { name: string; type: 'plain_text' | 'secret_text' | 'json'; action: 'keep' | 'set' | 'delete'; value: string; existing: boolean; editable?: boolean }
export function workerCompatibilityError(value: WorkerCompatibility): string
export function workerScriptSettingsError(value: WorkerScriptSettingsChange): string
export function createWorkerHistoryDraft(current: WorkerBinding[], settings: unknown): {
  bindings: WorkerBindingRow[]; services: WorkerServiceRow[]; durableObjects: WorkerDurableObjectRow[]; queues: WorkerQueueRow[]; compatibility: WorkerCompatibility; scriptSettings: WorkerScriptSettingsChange; skipped: string[]
}
