import type { WorkerObservability } from './appTypes'
export type WorkerObservabilityChange = {
  enabled?: boolean; headSamplingRate?: number | null; redactQueryString?: boolean
  agents?: { enabled?: boolean; headSamplingRate?: number | null; persist?: boolean } | null
  issues?: { enabled?: boolean } | null
  logs?: { enabled?: boolean; invocationLogs?: boolean; headSamplingRate?: number | null; persist?: boolean; destinations?: string[] } | null
  traces?: { enabled?: boolean; headSamplingRate?: number | null; persist?: boolean; destinations?: string[]; propagationPolicy?: 'authenticated' | 'accept' | null } | null
}
export type WorkerObservabilityMode = 'keep' | 'set' | 'null'
export type WorkerObservabilityField = { key: string; name: string; label: string; kind: 'boolean' | 'rate' | 'destinations' | 'policy'; nullable?: boolean }
export type WorkerObservabilityFieldDraft = { mode: WorkerObservabilityMode; value: boolean | number | string; original: string }
export type WorkerObservabilityNodeDraft = { mode: WorkerObservabilityMode; fields: Record<string, WorkerObservabilityFieldDraft> }
export type WorkerObservabilityDraft = WorkerObservabilityNodeDraft & { groups: Record<string, WorkerObservabilityNodeDraft> }
export const workerObservabilityFields: WorkerObservabilityField[]
export const workerObservabilityGroups: { key: string; label: string; fields: WorkerObservabilityField[] }[]
export function workerObservabilityError(value: WorkerObservabilityChange | null): string
export function workerObservabilityHistory(value: unknown): { change?: WorkerObservabilityChange | null; skipped: boolean }
export function workerObservabilityDraft(current?: WorkerObservability | null, historical?: WorkerObservabilityChange | null): WorkerObservabilityDraft
export function workerObservabilityPatch(current: WorkerObservability | null | undefined, draft: WorkerObservabilityDraft): WorkerObservabilityChange | null | undefined
export function workerObservabilityDraftError(current: WorkerObservability | null | undefined, draft: WorkerObservabilityDraft): string
