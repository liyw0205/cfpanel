export default async function tunnelRefreshCheck(browserPage, { baseURL = 'http://127.0.0.1:5175', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext({ viewport: { width: 1280, height: 900 } })
  const page = await context.newPage(), errors = [], unexpected = []
  page.setDefaultTimeout(5000)
  const now = new Date().toISOString(), old = new Date(Date.now() - 3600000).toISOString()
  const accountID = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', tunnelID = '11111111-2222-4333-8444-555555555555'
  const cloudflare = { state: 'missing', certificatePresent: false, checkedAt: old, stale: true }
  const accounts = [{ id: 'legacy', name: '默认账号', ...cloudflare }, { id: accountID, name: '独立账号', state: 'authorized', certificatePresent: true, checkedAt: old, stale: true }]
  const tunnels = { items: [{ id: tunnelID, accountId: accountID, name: 'refresh-fixture', ownership: 'remote_only', remoteState: 'connected', connections: 2, localRuntimeState: 'stopped' }], checkedAt: old, stale: true }
  let requests = 0, tasks = []
  const check = (value, message) => { if (!value) throw Error(message) }
  const waitRequests = async expected => {
    for (let i = 0; i < 100; i++) { if (requests === expected) return; await page.waitForTimeout(20) }
    throw Error(`automatic requests ${requests}, expected ${expected}`)
  }
  const emit = () => page.evaluate(data => window.__tunnelRefreshStreams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare, accounts, tunnels, update: {} })
  const tick = milliseconds => page.evaluate(milliseconds => { window.__tunnelRefreshNow += milliseconds; document.dispatchEvent(new Event('visibilitychange')) }, milliseconds)
  page.on('pageerror', error => errors.push(error.message))
  await page.addInitScript(() => {
    window.__tunnelRefreshNow = Date.now(); Date.now = () => window.__tunnelRefreshNow
    window.__tunnelRefreshStreams = []
    window.EventSource = class extends EventTarget { constructor() { super(); window.__tunnelRefreshStreams.push(this) } close() {} }
  })
  await page.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0]
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
    if (path === 'tunnels/refresh/automatic' && request.method() === 'POST') {
      requests++
      const task = { taskId: requests.toString(16).padStart(24, '0'), kind: 'cloudflare.refresh', automatic: true, targetId: `account:${accountID}`, state: 'queued', phase: 'queued', startedAt: now, canCancel: true, bytes: 0, total: 0 }
      tasks = [task, ...tasks]
      return send({ task, retryAfterSeconds: requests === 1 ? 2 : 120 }, 202)
    }
    if (request.method() !== 'GET') { unexpected.push(`${request.method()} ${path}`); return send({}, 500) }
    if (path === 'auth/state') return send({ setupRequired: false })
    if (path === 'auth/session') return send({ csrf: 'fixture' })
    if (path === 'status') return send({ version: 'v0.76.1', instanceId: 'refresh-fixture', port: 19119, startedAt: now })
    if (path === 'config') return send({ revision: 1, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'stable' } })
    if (path === 'cloudflared/status') return send({ usable: true, installed: true, binaryMode: 'managed', currentVersion: '2026.12.0', platform: 'linux/amd64' })
    if (path === 'cloudflare/status') return send(cloudflare)
    if (path === 'cloudflare/accounts') return send({ items: accounts })
    if (path === 'tunnels') return send(tunnels)
    if (path === 'tasks') return send({ items: tasks })
    if (path === 'update/sources') return send({ items: [] })
    if (path === 'panel-update') return send({ current: 'v0.76.1', latest: 'v0.76.1', channel: 'stable', target: 'linux-amd64', available: false, installable: false, stale: false, checkedAt: now })
    if (path === 'panel-update/history') return send({ items: [], checkedAt: now, stale: false })
    unexpected.push(`${request.method()} ${path}`)
    return send({}, 500)
  })
  try {
    await page.goto(`${baseURL}/overview`)
    await waitRequests(1); await emit()
    for (let i = 0; i < 5; i++) await emit()
    check(requests === 1 && await page.locator('.toast').count() === 0, 'SSE duplicated refresh or produced toast')
    tasks[0] = { ...tasks[0], state: 'succeeded', canCancel: false, result: { accountId: accountID, count: 1, readOnly: true } }
    await emit(); await tick(3000); await waitRequests(2); await emit()
    check(await page.locator('.toast').count() === 0, 'automatic success produced toast')
    tasks[0] = { ...tasks[0], state: 'failed', canCancel: false, error: 'cloudflared command failed; verify account permissions and CLI compatibility (permission)\nAPI error [10000]: Authentication error', result: { accountId: accountID, readOnly: true } }
    tunnels.error = '独立账号: API error [10000]: Authentication error'
    await emit()
    await page.getByText('远端状态暂未更新，显示上次结果', { exact: true }).waitFor()
    check(await page.getByText('API error [10000]: Authentication error', { exact: true }).count() === 0 && await page.locator('.toast').count() === 0, 'raw failure became persistent page error/toast')
    await tick(3000); check(requests === 2, 'failure ignored backend cooldown')
    await page.getByRole('button', { name: '日志', exact: true }).click()
    await tick(121000); await emit(); check(requests === 2, 'logs page started remote refresh')
    await page.getByText('Cloudflare 拒绝此操作，请检查 Token 权限和账号范围；详情见日志。', { exact: true }).waitFor()
    const failure = page.locator('.task-row').filter({ hasText: 'Cloudflare 拒绝此操作' })
    await failure.getByText('诊断详情', { exact: true }).click()
    check((await failure.locator('pre').first().innerText()).includes('[10000]'), 'task diagnostics were not inspectable')
    accounts[1].state = 'invalid'; await emit()
    await page.getByRole('button', { name: '隧道管理', exact: true }).click()
    await tick(3000); check(requests === 2, 'invalid-only accounts triggered refresh')
    accounts[1].state = 'authorized'
    await page.evaluate(() => Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' }))
    await emit(); await tick(3000); check(requests === 2, 'hidden page refreshed')
    await page.evaluate(() => Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' }))
    await tick(1000); await waitRequests(3); await emit()
    tasks[0] = { ...tasks[0], state: 'succeeded', canCancel: false, result: { accountId: accountID, count: 1, readOnly: true } }
    tunnels.stale = false; delete tunnels.error; tunnels.checkedAt = now; accounts[1].checkedAt = now
    await emit()
    const sizes = []
    await page.getByRole('button', { name: '日志', exact: true }).click()
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      sizes.push(await page.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })))
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/tunnel-refresh-${width}.png`, fullPage: true })
    }
    check(errors.length === 0 && unexpected.length === 0 && sizes.every(item => item.scroll <= item.width), JSON.stringify({ errors, unexpected, sizes }))
    return { requests, secondaryAccountOnly: true, followupNotDelayed: true, SSESingleFlight: true, failuresSilent: true, diagnosticsInLogs: true, hiddenAndInvalidGates: true, sizes, errors, unexpected }
  } finally { await context.close() }
}
