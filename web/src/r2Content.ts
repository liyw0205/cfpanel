import type { KVValuePreview } from './kvContent'

export type R2Object = { key: string; size: number; etag: string; last_modified: string; storage_class?: string; ssec?: boolean; http_metadata?: Record<string, unknown>; custom_metadata?: Record<string, unknown> }
export type R2ObjectsPage = { items: R2Object[]; cursor: string }
export type R2ObjectPreview = { object: R2Object; value: KVValuePreview }

export function r2Readable(object: R2Object) { return !object.ssec && object.size <= 64 * 1024 * 1024 }
export function r2ReadLabel(object: R2Object) { return object.ssec ? '暂不支持客户密钥加密对象' : object.size > 64 * 1024 * 1024 ? '对象超过 64 MiB 读取限制' : '查看对象内容' }
