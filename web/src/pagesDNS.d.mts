import type { PagesDNSPreview } from './appTypes'
export function pagesDNSRequest(preview: PagesDNSPreview | undefined, action: string, options: { confirmation: string; recordId?: string; proxied?: boolean }): { hostname: string; zoneId: string; fingerprint: string; revision: number; confirmHostname: string; recordId: string; proxied: boolean } | undefined
