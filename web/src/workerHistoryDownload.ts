export async function downloadWorkerHistory(accountId: string, workerName: string, id: string, signal: AbortSignal) {
  const base = `apps/accounts/${encodeURIComponent(accountId)}/workers/${encodeURIComponent(workerName)}/history`
  const response = await fetch(`/api/${base}/${encodeURIComponent(id)}/download`, { credentials: 'same-origin', signal })
  if (!response.ok) {
    if (response.status === 401) window.dispatchEvent(new Event('cfpanel-unauthorized'))
    throw new Error('快照下载失败，请刷新历史后重试')
  }
  const blob = await response.blob()
  if (signal.aborted) return
  const url = URL.createObjectURL(blob), link = document.createElement('a')
  link.href = url; link.download = `${workerName}-${id}.zip`
  link.click(); setTimeout(() => URL.revokeObjectURL(url), 1000)
}
