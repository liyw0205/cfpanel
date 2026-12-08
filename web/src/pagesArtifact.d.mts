import type { PagesArtifact } from './appTypes'
export const maxPagesSize: number
export const maxPagesFiles: number
export function validatePagesFiles(files: PagesArtifact['files']): string
export function pagesHasFunctions(files: PagesArtifact['files']): boolean
export function pagesFileKind(name: string): string
export function validatePagesRoutes(value: unknown): string
