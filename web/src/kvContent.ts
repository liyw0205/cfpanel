export { downloadResourceContent as downloadKVContent } from './resourceContent'

export type KVKey = { name: string; expiration?: number; metadata?: unknown }
export type KVKeysPage = { items: KVKey[]; cursor: string }
export type KVValuePreview = { size: number; encoding: 'utf8' | 'base64'; data: string; truncated: boolean; sha256: string; expiration?: number }
export type KVKeyState = { key: string; exists: boolean; size: number; sha256?: string; metadataSha256?: string; expiration?: number }
export type KVMutationPreview = { fingerprint: string; requestSha256: string; current: KVKeyState[]; targets: KVKeyState[]; skipped: string[]; overwrite: number; bytes: number }
export type KVInputValue = { key: string; encoding: 'utf8' | 'base64'; data: string; metadataJSON: string; expiration?: number | null }
