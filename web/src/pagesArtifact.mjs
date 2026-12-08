import { moduleSize } from './workerBundle.mjs'

export const maxPagesSize = 64 * 1024 * 1024
export const maxPagesFiles = 20000
export function validatePagesFiles(files) {
  if (!files.length || files.length > maxPagesFiles) return '请选择静态产物，最多 20,000 个文件'
  let total = 0
  const seen = new Set()
  for (const file of files) {
    const parts = file.name.split('/')
    if (!file.name || new TextEncoder().encode(file.name).length > 1024 || /[\\:\x00-\x1f\x7f]/.test(file.name) || parts.some(part => !part || part === '.' || part === '..' || new TextEncoder().encode(part).length > 255) || seen.has(file.name)) return '产物路径无效或重复'
    if (parts.some(part => ['functions', 'node_modules'].includes(part) || part.startsWith('.') && part !== '.well-known' || part.startsWith('_worker.')) || /(?:^|\/)(?:package\.json|package-lock\.json|pnpm-lock\.yaml|wrangler\.[^/]*|_routes\.json|functions-filepath-routing-config\.json)$/.test(file.name) || /\.(?:ts|tsx|vue)$/.test(file.name)) return '请选择构建后的静态产物，Functions 和 Worker 产物尚不支持'
    const size = moduleSize(file.content)
    if (!Number.isFinite(size) || size > 25 * 1024 * 1024) return '单文件不能超过 25 MiB'
    total += size
    if (total > maxPagesSize) return '产物总大小不能超过 64 MiB'
    seen.add(file.name)
  }
  for (const name of seen) {
    const parts = name.split('/')
    for (let i = 1; i < parts.length; i++) if (seen.has(parts.slice(0, i).join('/'))) return '文件与目录路径冲突'
  }
  return ''
}
