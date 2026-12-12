import type { IngressConfig, OriginRequest } from './types'
export function tunnelDraftKey(value: { configMode?: string; originUrl?: string; ingress?: IngressConfig; originRequest?: OriginRequest; protocol?: string; displayName?: string }): string
