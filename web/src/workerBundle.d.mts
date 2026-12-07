import type { WorkerBundle, WorkerModule } from './appTypes'
export const maxBundleSize: number
export const maxModules: number
export function encodeBytes(bytes: Uint8Array): string
export function decodeBytes(value: string): Uint8Array
export function moduleSize(value: string): number
export function textContent(module: WorkerModule): string
export function guessModuleType(name: string): string
export function validateBundle(bundle: WorkerBundle | undefined): string
