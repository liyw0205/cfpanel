import type { PagesConfigDraft, PagesProject } from './appTypes'
import type { AppBuildSource, SourceBuildResult } from './sourceBuildTypes'
export function createPagesConfigDraft(env: PagesProject['environments'][string]): PagesConfigDraft
export function pagesConfigChange(draft: PagesConfigDraft, environment: string): {
  environment: string
  variables: { name: string; action: string; type?: string; value?: string }[]
  resources?: { name: string; action: string; type: string; resource?: string; jurisdiction?: string }[]
  services?: { name: string; action: string; service?: string; entrypoint?: string }[]
  compatibilityDate?: string; compatibilityFlags?: string[]; alwaysUseLatest?: boolean
}
export function validatePagesConfigDraft(draft: PagesConfigDraft): string
export function pagesServiceSourceDraft(draft: PagesConfigDraft, env: PagesProject['environments'][string], source: AppBuildSource, environment: string): PagesConfigDraft
export function pagesResourceSourceDraft(draft: PagesConfigDraft, env: PagesProject['environments'][string], source: AppBuildSource, environment: string): PagesConfigDraft
export function pagesVariableSourceDraft(draft: PagesConfigDraft, env: PagesProject['environments'][string], source: AppBuildSource, environment: string, result: SourceBuildResult): PagesConfigDraft
