export type RestartProbe = { state: 'waiting' | 'ready' | 'failed'; message?: string }

export function pollRestart(options: {
  probe: (signal: AbortSignal) => Promise<RestartProbe>
  onReady: () => void
  onTimeout: () => void
  onFailed: (message: string) => void
}) {
  let stopped = false
  let retry: ReturnType<typeof setTimeout> | undefined
  let attempt: ReturnType<typeof setTimeout> | undefined
  let controller: AbortController | undefined
  const expiry = setTimeout(() => { stop(); options.onTimeout() }, 10000)
  function stop() {
    stopped = true
    clearTimeout(expiry); clearTimeout(retry); clearTimeout(attempt); controller?.abort()
  }
  async function probe() {
    controller = new AbortController()
    attempt = setTimeout(() => controller?.abort(), 1500)
    try {
      const result = await options.probe(controller.signal)
      if (stopped) return
      if (result.state === 'ready') { stop(); options.onReady(); return }
      if (result.state === 'failed') { stop(); options.onFailed(result.message || 'CFPanel 更新未完成'); return }
    } catch { /* A restarting service can refuse connections briefly. */ }
    finally { clearTimeout(attempt) }
    if (!stopped) retry = setTimeout(probe, 500)
  }
  probe()
  return stop
}
