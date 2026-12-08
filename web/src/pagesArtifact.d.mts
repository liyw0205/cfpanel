import type { PagesArtifact } from './appTypes'
export const maxPagesSize: number
export const maxPagesFiles: number
export function validatePagesFiles(files: PagesArtifact['files']): string
