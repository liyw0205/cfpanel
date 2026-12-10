import type { WorkerBundle, WorkerEditor, WorkerModule } from './appTypes'

export type WorkerSourceMapMode = 'keep' | 'replace' | 'remove'
export function workerVersionDraft(editor: Pick<WorkerEditor, 'versioned' | 'versionId' | 'versionNumber' | 'sourceMaps'>, bundle: WorkerBundle, mode: WorkerSourceMapMode, maps: WorkerModule[], codeChanged: boolean): { baseVersionId?: string; sourceMaps?: WorkerModule[] }
