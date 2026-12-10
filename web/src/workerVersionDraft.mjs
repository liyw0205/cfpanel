import { maxModules, textContent, validateBundle } from './workerBundle.mjs'

export function workerVersionDraft(editor, bundle, mode, maps, codeChanged) {
  if (!editor.versioned) {
    if (mode !== 'keep') throw new Error('源码映射只能用于固定版本编辑')
    return {}
  }
  if (!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(editor.versionId) || !Number.isInteger(editor.versionNumber) || editor.versionNumber < 1) throw new Error('固定版本信息无效，请重新读取')
  if (!['keep', 'replace', 'remove'].includes(mode)) throw new Error('请选择源码映射操作')
  if (mode === 'keep' && codeChanged && editor.sourceMaps?.length) throw new Error('代码已修改，请替换或移除原源码映射')
  if (mode === 'replace' && !maps.length) throw new Error('请选择替换的源码映射文件')
  const selected = mode === 'keep' ? editor.sourceMaps || [] : mode === 'remove' ? [] : maps
  const bundleError = validateBundle(bundle)
  if (bundleError) throw new Error(bundleError)
  if (bundle.modules.length + selected.length > maxModules) throw new Error('模块与源码映射合计不能超过 128 个文件')
  // Reuse module path and size checks while validating maps as JSON, not runtime modules.
  const paths = { ...bundle, modules: [...bundle.modules, ...selected.map(map => ({ ...map, type: 'text' }))] }
  const pathError = validateBundle(paths)
  if (pathError) throw new Error(pathError)
  for (const map of selected) {
    if (map.type !== 'sourcemap') throw new Error('源码映射类型无效')
    let value
    try { value = JSON.parse(textContent(map)) } catch { throw new Error('源码映射必须是 UTF-8 JSON 文件') }
    if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('源码映射必须是 JSON 对象')
  }
  return { baseVersionId: editor.versionId, ...(mode === 'keep' ? {} : { sourceMaps: selected.map(({ name, type, content }) => ({ name, type, content })) }) }
}
