import type { PagesBuildSettings, PagesDeployment } from './appTypes'
export function pagesBuildChange(draft: PagesBuildSettings, original: PagesBuildSettings): { environment: string; build: Partial<Pick<PagesBuildSettings, 'command' | 'root' | 'output' | 'caching'>> }
export function validatePagesBuildDraft(draft: PagesBuildSettings, original: PagesBuildSettings): string
export function pagesDeploymentActive(deployment: PagesDeployment): boolean
