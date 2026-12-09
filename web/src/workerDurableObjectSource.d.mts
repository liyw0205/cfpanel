import type { WorkerDurableObjectClass, WorkerDurableObjectRow, WorkerNamespace } from './appTypes'
import type { SourceBuildDurableObject } from './sourceBuildTypes'
export function workerDurableObjectBuildDraft(rows: WorkerDurableObjectRow[], bindings: SourceBuildDurableObject[], reserved: string[], namespaces: WorkerNamespace[], workerName: string, classes?: WorkerDurableObjectClass[]): WorkerDurableObjectRow[]
