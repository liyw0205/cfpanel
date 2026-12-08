import type { PagesConfigDraft, PagesProject } from './appTypes'
export function createPagesConfigDraft(env: PagesProject['environments'][string]): PagesConfigDraft
export function pagesConfigChange(draft: PagesConfigDraft, environment: string): {
  environment: string
  variables: { name: string; action: string; type?: string; value?: string }[]
  resources?: { name: string; action: string; type: string; resource?: string; jurisdiction?: string }[]
  compatibilityDate?: string; compatibilityFlags?: string[]; alwaysUseLatest?: boolean
}
export function validatePagesConfigDraft(draft: PagesConfigDraft): string
