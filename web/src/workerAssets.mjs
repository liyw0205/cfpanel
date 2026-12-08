import { validatePagesFiles } from './pagesArtifact.mjs'

export function validateWorkerAssetFiles(files) {
  const invalid = validatePagesFiles(files)
  if (invalid) return invalid
  if (files.some(file => file.name === '_worker.js' || file.name.startsWith('_worker.js/') || ['_routes.json', '_headers', '_redirects'].includes(file.name))) return '静态资源不能包含 Worker 代码或 Pages 响应配置'
  return ''
}

export function validateWorkerAssets(assets) {
  if (!assets) return ''
  const invalid = validateWorkerAssetFiles(assets.artifact.files)
  if (invalid) return invalid
  if (assets.binding && !/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(assets.binding)) return '资源绑定名称无效'
  if (!['auto-trailing-slash', 'force-trailing-slash', 'drop-trailing-slash', 'none'].includes(assets.config.html_handling) || !['none', '404-page', 'single-page-application'].includes(assets.config.not_found_handling) || typeof assets.config.run_worker_first !== 'boolean') return '静态资源路由配置无效'
  return ''
}
