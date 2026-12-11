export default async function tunnelMonitoringCheck(browserPage, { baseURL = 'http://127.0.0.1:5177', screenshotDir, capture = false } = {}) {
  const context = await browserPage.context().browser().newContext({ viewport: { width: 1280, height: 900 } })
  const page = await context.newPage(), errors = [], unexpected = [], requests = [], tasks = [], events = []
  page.setDefaultTimeout(6000)
  const now = new Date().toISOString(), id = '11111111-2222-4333-8444-555555555555'
  const account = { id: 'legacy', name: '默认账号', state: 'authorized', certificatePresent: true, checkedAt: now, stale: false }
  const item = { id, accountId: 'legacy', name: 'monitor-fixture', originUrl: '', configMode: 'remote', configSource: 'cloudflare', protocol: 'auto', revision: 1, ownership: 'managed', localConfigState: 'valid', localRuntimeState: 'running', runtimeMode: 'process', credentialsPresent: true, remoteState: 'connected', connections: 4, autoStart: false }
  const snapshot = () => ({ items: [item], checkedAt: now, stale: false, events })
  const check = (v, message) => { if (!v) throw Error(message) }
  const emit = () => page.evaluate(data => window.__monitorStreams.at(-1)?.dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare: account, accounts: [account], tunnels: snapshot(), update: {} })
  page.on('pageerror', e => errors.push(e.message))
  page.on('dialog', dialog => dialog.accept())
  await page.addInitScript(() => { window.__monitorStreams = []; window.EventSource = class extends EventTarget { constructor() { super(); window.__monitorStreams.push(this) } close() {} } })
  let monitoringReads = 0, failMonitoring = false
  await page.route('**/api/**', async route => {
    const req = route.request(), path = req.url().split('/api/')[1].split('?')[0]
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
    if (req.method() === 'POST' && path === 'tunnels/refresh/automatic') return send({ retryAfterSeconds: 60 })
    if (req.method() !== 'GET') {
      const body = req.postDataJSON(), kinds = { tunnels: 'tunnel.create', [`tunnels/${id}/local-settings`]: 'tunnel.local.configure', [`tunnels/${id}/autostart`]: 'tunnel.autostart', [`tunnels/${id}/remote/configuration`]: 'tunnel.remote.refresh' }
      const kind = kinds[path]; if (!kind) { unexpected.push(path); return send({}, 500) }
      requests.push({ path, method: req.method(), body })
      if (kind === 'tunnel.local.configure') Object.assign(item, { displayName: body.displayName, protocol: body.protocol, revision: item.revision + 1 })
      if (kind === 'tunnel.autostart') Object.assign(item, { autoStart: body.enabled, revision: item.revision + 1 })
      const result = kind === 'tunnel.remote.refresh' ? { revision: item.revision, version: 1, digest: 'a'.repeat(64), source: 'cloudflare', pending: false, editable: true, routing: { configMode: 'ingress', ingress: { rules: [], fallback: { service: 'http_status:404' } } }, config: {} } : { id, name: item.name }
      const task = { taskId: (tasks.length + 1).toString(16).padStart(24, '0'), kind, targetId: id, state: 'succeeded', phase: 'completed', startedAt: now, canCancel: false, result }
      tasks.unshift(task); return send(task, 202)
    }
    if (path === `tunnels/${id}/monitoring`) {
      monitoringReads++; if (failMonitoring) return send({ error: { code: 'temporary', message: 'fixture temporarily unavailable' } }, 502)
      return send({ connectors: [{ id, version: '2026.11.2', arch: 'arm64', run_at: now, conns: [{ id, colo_name: 'SJC', opened_at: now, origin_ip: '192.0.2.10', is_pending_reconnect: false }] }], checkedAt: now, stale: false, metricsAt: now, samples: Array.from({ length: 6 }, (_, i) => ({ at: new Date(Date.now() - (5 - i) * 30000).toISOString(), requestsPerSecond: i === 0 ? null : i * 0.75, errorsPerSecond: i === 0 ? null : 0, sentBytesPerSecond: i === 0 ? null : i * 1024, receivedBytesPerSecond: i === 0 ? null : i * 512, connections: 4 })) })
    }
    const responses = { 'auth/state': { setupRequired: false }, 'auth/session': { csrf: 'fixture' }, status: { version: 'v0.78.0', instanceId: 'fixture', port: 19119, startedAt: now }, config: { revision: 1, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'stable' } }, 'cloudflared/status': { usable: true, installed: true, platform: 'linux/amd64' }, 'cloudflare/status': account, 'cloudflare/accounts': { items: [account] }, tunnels: snapshot(), tasks: { items: tasks }, 'update/sources': { items: [] }, 'panel-update': { current: 'v0.78.0', latest: 'v0.78.0', channel: 'stable', target: 'linux-amd64', available: false, installable: false, stale: false, checkedAt: now }, 'panel-update/history': { items: [], checkedAt: now, stale: false } }
    if (path in responses) return send(responses[path]); unexpected.push(path); return send({}, 500)
  })
  try {
    await page.goto(`${baseURL}/tunnels`)
    await page.getByRole('button', { name: '创建隧道', exact: true }).click()
    let dialog = page.getByRole('dialog')
    await dialog.getByLabel('远端名称', { exact: true }).fill('new-cloud-tunnel')
    await dialog.getByLabel('配置来源', { exact: true }).selectOption('cloudflare')
    await dialog.getByRole('button', { name: '创建', exact: true }).click()
    await dialog.waitFor({ state: 'detached' }); await emit()
    check(requests[0].body.configSource === 'cloudflare' && requests[0].body.originUrl === 'http://localhost:80', 'cloud creation lost config source or routing')
    await page.getByRole('button', { name: '查看隧道', exact: true }).click()
    dialog = page.getByRole('dialog')
    await dialog.getByRole('button', { name: '本机设置', exact: true }).click()
    await dialog.getByLabel('本机显示名', { exact: true }).fill('本机云端连接器')
    await dialog.getByLabel('连接协议', { exact: true }).selectOption('http2')
    await dialog.getByRole('button', { name: '保存本机设置', exact: true }).click(); await emit()
    await dialog.getByRole('heading', { name: '本机云端连接器', exact: true }).waitFor()
    const local = requests.find(r => r.path.endsWith('/local-settings'))
    check(local.body.protocol === 'http2' && !('routing' in local.body), 'local settings wrote cloud routing')
    await page.setViewportSize({ width: 390, height: 900 })
    await dialog.getByLabel('随面板启动', { exact: true }).check(); await emit()
    check(requests.find(r => r.path.endsWith('/autostart')).body.enabled === true, 'mobile autostart missing')
    await dialog.getByRole('button', { name: '连接器与趋势', exact: true }).click()
    await dialog.getByText('SJC', { exact: true }).waitFor()
    check(await dialog.locator('svg[role="img"]').count() === 2 && monitoringReads === 1, 'charts or automatic loading missing')
    const sizes = [], screenshots = []
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      sizes.push(await page.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialog: document.querySelector('dialog').getBoundingClientRect().width })))
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/tunnel-monitor-${width}.png`, fullPage: true })
      if (capture) screenshots.push({ width, image: (await page.screenshot()).toString('base64') })
    }
    const toastCount = await page.locator('.toast').count()
    failMonitoring = true; await dialog.getByRole('button', { name: '刷新连接器与趋势', exact: true }).click()
    await dialog.getByText('连接器状态暂未更新，显示上次结果', { exact: true }).waitFor()
    check(await dialog.getByText('SJC', { exact: true }).count() === 1, 'failed refresh discarded connectors')
    failMonitoring = false; await dialog.getByRole('button', { name: '刷新连接器与趋势', exact: true }).click()
    await dialog.getByText('连接器状态暂未更新，显示上次结果', { exact: true }).waitFor({ state: 'detached' })
    check(await page.locator('.toast').count() <= toastCount, 'monitoring generated toast')
    await dialog.getByRole('button', { name: '关闭', exact: true }).click()
    events.unshift({ id: 'b'.repeat(24), tunnelId: id, accountId: 'legacy', name: item.name, kind: 'disconnected', at: now }); await emit()
    await page.getByRole('button', { name: '隧道通知', exact: true }).click()
    dialog = page.getByRole('dialog'); await dialog.getByText('远端连接中断', { exact: true }).waitFor()
    check(await page.locator('.notification-dot').count() === 0, 'notification not marked read')
    if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/tunnel-notifications-390.png`, fullPage: true })
    await dialog.getByRole('button', { name: '查看日志', exact: true }).click()
    await page.getByRole('tab', { name: /连接事件/ }).click()
    await page.getByText('远端连接中断', { exact: true }).waitFor()
    events.unshift({ id: 'c'.repeat(24), tunnelId: id, accountId: 'legacy', name: item.name, kind: 'reconnected', at: now }); await emit()
    await page.getByText('连接已恢复', { exact: true }).waitFor()
    check(!errors.length && !unexpected.length && sizes.every(s => s.scroll <= s.width && s.dialog <= s.width), JSON.stringify({ errors, unexpected, sizes }))
    return { cloudCreation: true, localSettings: true, mobileAutoStart: true, chartsAndAutoLoad: true, failedRefreshRetainsCache: true, quietMonitoring: true, notificationAndLog: true, sizes, errors, unexpected, screenshots }
  } finally { await context.close() }
}
