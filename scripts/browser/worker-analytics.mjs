export default async function workerAnalytics(browserPage, { baseURL = 'http://127.0.0.1:19469', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], checks = [], pending = []
  let mode = 'ok', calls = 0, writes = 0, sequence = 0
  let delayedReady
  const stamp = () => new Date().toISOString()
  const worker = { name: 'metrics-example', tag: 'tag', etag: 'etag', hasModules: true, hasAssets: false, compatibilityDate: '2026-01-01', compatibilityFlags: [], bindings: [], fingerprint: 'fp' }
  const record = { name: worker.name, profileId: 'legacy', accountId: 'a'.repeat(32), provider: 'workers', status: 'ready', ownership: 'created', revision: 1, fingerprint: 'fp' }
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  const button = name => page.getByRole('button', { name, exact: true })
  function metrics(range) {
    const bucket = range === '1h' ? 60 : range === '7d' ? 21600 : 3600
    const duration = range === '1h' ? 3600 : range === '7d' ? 604800 : 86400
    const end = Math.floor(Date.now() / 60000) * 60000, start = end - duration * 1000, series = []
    for (let time = Math.floor(start / (bucket * 1000)) * bucket * 1000, i = 0; time < end; time += bucket * 1000, i++) {
      if (i === 2) continue
      series.push({ time: new Date(time).toISOString(), requests: 100 + (i * 13) % 70, errors: i % 4 })
    }
    return { name: worker.name, range, start: new Date(start).toISOString(), end: new Date(end).toISOString(), bucketSeconds: bucket, checkedAt: stamp(), cached: false, totals: { requests: 12345, errors: 123, subrequests: 22001, cpuTimeP50Ms: 0.25, cpuTimeP99Ms: 4.5 }, series, statuses: [{ status: 'success', requests: 12222, errors: 0 }, { status: 'scriptThrewException', requests: 123, errors: 123 }] }
  }
  try {
    await page.route('**/api/**', async route => {
      const request = route.request(), path = request.url().split('/api/')[1], endpoint = path.split('?')[0]
      let value = {}, status = 200
      if (endpoint === 'auth/state') value = { setupRequired: true }
      else if (endpoint.endsWith('/analytics')) {
        calls++
        if (request.method() !== 'GET') throw Error('analytics method is not read-only')
        const range = path.match(/range=([^&]+)/)?.[1] || '24h'
        if (mode === 'delay') { pending.push({ route, range }); if (range === '7d') delayedReady?.(); return }
        if (mode === 'denied') { status = 502; value = { error: { code: 'worker_analytics_unavailable', message: '请检查当前 Workers Token 的 Account Analytics Read 权限' } } }
        else { value = metrics(range); if (mode === 'empty') { value.totals = null; value.series = []; value.statuses = [] } }
      } else if (endpoint.endsWith('/workers/' + worker.name)) value = { worker, record, checkedAt: stamp(), stale: false, cacheMiss: false }
      else if (endpoint.endsWith('/refresh')) value = { taskId: `refresh-${++sequence}`, kind: 'apps.worker.refresh', targetId: 'account:legacy', state: 'succeeded', startedAt: stamp() }
      else if (request.method() !== 'GET') { writes++; throw Error('unexpected write ' + endpoint) }
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) })
    })
    async function mount() {
      await page.evaluate(async () => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, ref } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Worker } = await import('/src/components/WorkerDetailsDialog.vue')
        const { default: Toast } = await import('/src/components/ToastHost.vue')
        const tasks = ref([])
        createApp({ render: () => [h(Worker, { accountId: 'legacy', workerName: 'metrics-example', tasks: tasks.value, onChanged: task => { if (task) tasks.value = [task] } }), h(Toast)] }).mount('#app')
      })
    }
    await page.goto(baseURL)
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 }); mode = 'ok'; await mount()
      await page.getByRole('tab', { name: '监控', exact: true }).click()
      await page.getByText('0.25 ms', { exact: true }).waitFor()
      const pane = page.locator('.worker-analytics')
      if (await pane.locator('.analytics-request-bar').count() < 20) throw Error('blank trend chart')
      await pane.locator('.analytics-bar').first().focus()
      if (!(await pane.locator('.analytics-inspection').textContent()).includes('运行时错误')) throw Error('keyboard inspection missing')
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.scrollWidth <= node.clientWidth && node.getBoundingClientRect().right <= innerWidth))
      if (!fits) throw Error('metrics overflow at ' + width)
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v051-analytics-${width}.png`, fullPage: true })
      const checkedText = await pane.locator('.analytics-stamp').textContent()
      mode = 'denied'; await button('刷新 Worker 监控').click()
      await page.getByRole('alert').getByText('请检查当前 Workers Token 的 Account Analytics Read 权限', { exact: true }).waitFor()
      if (await pane.locator('[role="alert"]').count() || await pane.locator('.analytics-stamp').textContent() !== checkedText) throw Error('failed refresh replaced data or added permanent error')
      mode = 'ok'; await button('刷新 Worker 监控').click(); await page.getByText('Worker 监控已刷新', { exact: true }).waitFor()
      if (await page.getByRole('alert').count()) throw Error('success did not clear error toast')
      await page.getByLabel('监控时间范围', { exact: true }).selectOption('7d')
      await page.getByText(/每 360 分钟/).waitFor()
      mode = 'empty'; await page.getByLabel('监控时间范围', { exact: true }).selectOption('1h')
      await page.getByText('所选时段没有可用监控数据', { exact: true }).waitFor()
      if (await pane.locator('.analytics-totals').count()) throw Error('no-data presented as zero traffic')
      checks.push({ width, trend: true, cachedDataOnError: true, rangeSwitch: true, noData: true })
    }
    mode = 'delay'; await mount(); await page.getByRole('tab', { name: '监控', exact: true }).click()
    await page.getByText('正在读取 Worker 监控', { exact: true }).waitFor()
    const intercepted = new Promise(resolve => { delayedReady = resolve })
    await page.getByLabel('监控时间范围', { exact: true }).selectOption('7d')
    await intercepted
    // Both requests have been intercepted before completing them out of order.
    const current = pending.find(item => item.range === '7d')
    if (!current) throw Error('new window request missing')
    await current.route.fulfill({ contentType: 'application/json', body: JSON.stringify(metrics('7d')) })
    await page.getByText(/每 360 分钟/).waitFor()
    for (const item of pending.filter(item => item !== current)) await item.route.fulfill({ contentType: 'application/json', body: JSON.stringify(metrics(item.range)) }).catch(() => {})
    if (await page.getByLabel('监控时间范围', { exact: true }).inputValue() !== '7d') throw Error('late result changed selected range')
    if (errors.length || writes) throw Error(JSON.stringify({ errors, writes }))
    return { checks, calls, lateResponseIgnored: true, writes, pageErrors: errors }
  } finally { await context.close() }
}
