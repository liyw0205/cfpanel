import { api } from './api'
import { createSourceUpdates } from './sourceUpdates'
import type { SourceUpdateCheck } from './sourceBuildTypes'

export const sourceUpdates = createSourceUpdates({ request: (origin, force, signal) => api<SourceUpdateCheck>('apps/source-build/updates', 'POST', { origin, force }, undefined, signal) })
