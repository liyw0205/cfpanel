export const maxBundleSize = 16 * 1024 * 1024
export const maxModules = 128

export function encodeBytes(bytes) {
  let value = ''
  for (let start = 0; start < bytes.length; start += 8192) value += String.fromCharCode(...bytes.subarray(start, start + 8192))
  return btoa(value)
}
export function decodeBytes(value) { return Uint8Array.from(atob(value), char => char.charCodeAt(0)) }
export function moduleSize(value) { return value.length * 3 / 4 - (value.endsWith('==') ? 2 : value.endsWith('=') ? 1 : 0) }
export function textContent(module) { return new TextDecoder('utf-8', { fatal: true }).decode(decodeBytes(module.content)) }
export function guessModuleType(name) {
  const extension = name.toLowerCase().split('.').pop()
  if (['js', 'mjs'].includes(extension)) return 'esm'
  if (extension === 'cjs') return 'commonjs'
  if (extension === 'wasm') return 'wasm'
  if (['txt', 'html', 'css', 'json', 'svg'].includes(extension)) return 'text'
  if (extension === 'bin') return 'data'
  return ''
}
export function validateBundle(bundle) {
  if (!bundle || !bundle.modules.length || bundle.modules.length > maxModules) return '请选择 1–128 个模块文件'
  const names = new Set()
  let size = 0, entry = false
  for (const module of bundle.modules) {
    const parts = module.name.split('/')
    if (!module.name || new TextEncoder().encode(module.name).length > 240 || module.name === 'metadata' || /[\x00-\x1f\x7f\\":]/.test(module.name) || parts.some(part => !part || part === '.' || part === '..') || names.has(module.name)) return '文件路径无效或重复'
    names.add(module.name)
    if (!['esm', 'commonjs', 'wasm', 'text', 'data'].includes(module.type)) return '请为每个文件选择模块类型'
    size += moduleSize(module.content)
    if (size > maxBundleSize) return '产物总大小不能超过 16 MiB'
    if (['esm', 'commonjs', 'text'].includes(module.type)) {
      try { textContent(module) } catch { return '代码和文本模块必须使用 UTF-8 编码' }
    }
    if (module.name === bundle.mainModule) entry = module.type === 'esm' && textContent(module).trim().length > 0
  }
  for (const name of names) {
    const parts = name.split('/')
    for (let i = 1; i < parts.length; i++) if (names.has(parts.slice(0, i).join('/'))) return '文件和目录路径冲突'
  }
  return entry ? '' : '请选择非空 ES Module 作为入口'
}
