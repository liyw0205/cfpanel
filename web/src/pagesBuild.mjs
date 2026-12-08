export function pagesBuildChange(draft, original) {
  const build = {}
  for (const key of ['command', 'root', 'output', 'caching']) {
    if (draft[key] !== original[key] && draft[key] !== undefined) build[key] = draft[key]
  }
  return { environment: 'production', build }
}

export function validatePagesBuildDraft(draft, original) {
  if (!Object.keys(pagesBuildChange(draft, original).build).length) return '未选择构建变更'
  if (new TextEncoder().encode(draft.command).length > 4096 || draft.command.includes('\0')) return '构建命令无效或超过 4 KiB'
  for (const key of ['root', 'output']) {
    const value = draft[key]
    if (new TextEncoder().encode(value).length > 1024 || value.trim() !== value || /[\\\0\r\n\t:]/.test(value) || value.split('/').includes('..')) return '构建目录必须位于仓库内'
  }
  return ''
}

export function pagesDeploymentActive(deployment) {
  const stage = deployment.latest_stage
  return !(stage?.name === 'deploy' && stage.status === 'success' || ['failure', 'canceled'].includes(stage?.status))
}
