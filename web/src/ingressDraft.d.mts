import type { IngressConfig, IngressRule } from './types'
export type ServiceKind = 'http' | 'https' | 'tcp' | 'ssh' | 'unix' | 'unix+tls' | 'status' | 'custom'
export type ServiceDraft = { kind: ServiceKind; host: string; port: string; socket: string; status: string; raw: string }
export type ProxyDraft = { host: string; port: string; domain: string; target: 'domain' | 'fallback' }
export function newIngressRule(): IngressRule
export function cloneIngress(value: IngressConfig): IngressConfig
export function copyIngressRule(rule: IngressRule): IngressRule
export function readService(raw: string, fallback?: boolean): ServiceDraft
export function serviceValue(draft: ServiceDraft): string
export function serviceError(draft: ServiceDraft): string
export function pathValue(mode: string, value: string): string
export function readPath(raw?: string): { mode: string; value: string }
export function validProxyHostname(value: string): boolean
export function proxyEndpoint(ingress: IngressConfig): (ServiceDraft & ProxyDraft & { ruleId: string }) | undefined
export function applyProxy(ingress: IngressConfig, draft: ProxyDraft, options?: { fresh?: boolean; ruleId?: string }): IngressConfig
export function accessTCPCommand(hostname: string, port: string | number): string
