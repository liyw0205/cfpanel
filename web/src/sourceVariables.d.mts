import type { SourceBuildReceipt, SourceBuildResult, SourceBuildVariable } from './sourceBuildTypes'
export type SourceVariableRow = { name: string; type: 'plain_text' | 'secret_text' | 'json'; value: string; action?: 'keep' | 'set' | 'delete'; existing?: boolean; editable?: boolean }
export function validateSourceVariables(variables: SourceBuildVariable[]): void
export function sourceVariableBuildDraft<T extends SourceVariableRow>(rows: T[], variables: SourceBuildVariable[], reserved: string[]): (T | (SourceBuildVariable & { action: 'set'; existing: false; editable: true }))[]
export function sourceVariableResult(receipt: SourceBuildReceipt, result: SourceBuildResult): SourceBuildVariable[]
export function workerVariableDraftError(rows: SourceVariableRow[]): string
