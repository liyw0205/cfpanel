import { guessModuleType, moduleSize, textContent, validateBundle } from './workerBundle.mjs'

export const maxPagesSize = 64 * 1024 * 1024
export const maxPagesFiles = 20000
export function pagesHasFunctions(files) { return files.some(file => file.name === '_worker.js' || file.name.startsWith('_worker.js/')) }
export function pagesFileKind(name) {
  if (name === '_worker.js' || name.startsWith('_worker.js/')) return 'Functions'
  if (name === '_routes.json') return '函数路由'
  if (['_headers', '_redirects'].includes(name)) return '响应配置'
  return '静态资产'
}
export function validatePagesRoutes(value) {
  if (!value || typeof value !== 'object' || value.version !== 1 || !Array.isArray(value.include) || !Array.isArray(value.exclude) || !value.include.length || value.include.length + value.exclude.length > 100) return '函数路由须为 version 1，含 include/exclude，合计最多 100 条'
  for (const rules of [value.include, value.exclude]) {
    if (rules.some(rule => typeof rule !== 'string' || !rule.startsWith('/') || rule.length > 100)) return '函数路由须以 / 开头，每条最多 100 个字符'
    if (rules.some(rule => rule.endsWith('/*') && rules.some(other => other !== rule && other.startsWith(rule.slice(0, -1))))) return '同组函数路由不能包含重叠的通配规则'
  }
  return ''
}
export function validatePagesFiles(files) {
  if (!files.length || files.length > maxPagesFiles) return '请选择部署产物，最多 20,000 个文件'
  let total = 0
  const seen = new Set()
  for (const file of files) {
    const parts = file.name.split('/')
    if (!file.name || new TextEncoder().encode(file.name).length > 1024 || /[\\:\x00-\x1f\x7f]/.test(file.name) || parts.some(part => !part || part === '.' || part === '..' || new TextEncoder().encode(part).length > 255) || seen.has(file.name)) return '产物路径无效或重复'
    if (parts.some((part, index) => ['functions', 'node_modules'].includes(part) || part.startsWith('.') && part !== '.well-known' || part.startsWith('_worker.') && (index !== 0 || part !== '_worker.js')) || /(?:^|\/)(?:package\.json|package-lock\.json|pnpm-lock\.yaml|wrangler\.[^/]*|functions-filepath-routing-config\.json)$/.test(file.name) || file.name.endsWith('/_routes.json') || /\.(?:ts|tsx|vue)$/.test(file.name)) return '产物包含源码、依赖或无效的服务端入口，请先构建'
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
  const worker = files.filter(file => file.name === '_worker.js' || file.name.startsWith('_worker.js/'))
  if (worker.length) {
    const bundle = { mainModule: seen.has('_worker.js') ? '_worker.js' : 'index.js', modules: worker.map(file => ({ ...file, name: file.name.replace(/^_worker\.js\//, ''), type: guessModuleType(file.name) })) }
    const invalid = validateBundle(bundle)
    if (invalid) return invalid
  }
  for (const file of files) {
    if (file.name === '_routes.json') {
      if (!worker.length) return '函数路由缺少对应的 _worker.js 产物'
      if (moduleSize(file.content) > 64 * 1024) return '函数路由文件不能超过 64 KiB'
      try {
        const invalid = validatePagesRoutes(JSON.parse(textContent(file)))
        if (invalid) return invalid
      } catch { return '函数路由必须是有效的 UTF-8 JSON' }
    }
    if (['_headers', '_redirects'].includes(file.name)) {
      try { textContent(file) } catch { return '响应配置必须使用 UTF-8 编码' }
    }
  }
  return ''
}
