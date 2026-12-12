export default async function originSettingsCheck(browserPage, { baseURL = 'http://127.0.0.1:5175', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext({ viewport: { width: 1280, height: 900 } })
  const page = await context.newPage(), errors = [], unexpected = [], requests = [], tasks = []
  page.setDefaultTimeout(5000)
  const now = new Date().toISOString(), id = '11111111-2222-4333-8444-555555555555'
  const account = { id: 'legacy', name: '默认账号', state: 'authorized', certificatePresent: true, checkedAt: now, stale: false }
  const item = { id, accountId: 'legacy', name: 'origin-fixture', originUrl: '', configMode: 'ingress', protocol: 'auto', revision: 3, ownership: 'managed', localConfigState: 'valid', localRuntimeState: 'stopped', runtimeMode: 'process', credentialsPresent: true, remoteState: 'connected', connections: 2, autoStart: false, originRequest: { httpHostHeader: 'app.internal', noTLSVerify: true, connectTimeout: '30s' }, ingress: { rules: [{ id: 'api', hostname: 'app.example.com', service: 'https://localhost:8443', originRequest: { noTLSVerify: false } }], fallback: { service: 'http_status:404' } } }
  const snapshot = () => ({ items: [item], checkedAt: now, stale: false })
  const check = (v, message) => { if (!v) throw Error(message) }
  const emit = () => page.evaluate(data => window.__originStreams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare: account, accounts: [account], tunnels: snapshot(), update: {} })
  page.on('pageerror', e => errors.push(e.message))
  await page.addInitScript(() => { window.__originStreams = []; window.EventSource = class extends EventTarget { constructor() { super(); window.__originStreams.push(this) } close() {} } })
  await page.route('**/api/**', async route => {
    const req = route.request(), path = req.url().split('/api/')[1].split('?')[0]
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
    if (req.method() === 'POST' && path === 'tunnels/refresh/automatic') return send({ retryAfterSeconds: 60 })
    if (req.method() !== 'GET') {
      const body = req.postDataJSON(), kind = { tunnels: 'tunnel.create', [`tunnels/${id}`]: 'tunnel.configure', [`tunnels/${id}/ingress/validate`]: 'tunnel.ingress.validate', [`tunnels/${id}/diagnose`]: 'tunnel.diagnose' }[path]
      if (!kind) { unexpected.push(path); return send({}, 500) }
      requests.push({ path, method: req.method(), body })
      const task = { taskId: (tasks.length + 1).toString(16).padStart(24, '0'), kind, targetId: id, state: kind === 'tunnel.diagnose' ? 'queued' : 'succeeded', phase: 'queued', startedAt: now, canCancel: false, bytes: 0, total: 0, result: kind === 'tunnel.ingress.validate' ? { valid: true, match: { ruleId: 'api' } } : {} }
      if (kind === 'tunnel.configure') Object.assign(item, body, { revision: item.revision + 1 })
      tasks.unshift(task); return send(task, 202)
    }
    const responses = { 'auth/state': { setupRequired: false }, 'auth/session': { csrf: 'fixture' }, status: { version: 'v0.77.0', instanceId: 'fixture', port: 19119, startedAt: now }, config: { revision: 1, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'stable' } }, 'cloudflared/status': { usable: true, installed: true, platform: 'linux/amd64' }, 'cloudflare/status': account, 'cloudflare/accounts': { items: [account] }, tunnels: snapshot(), tasks: { items: tasks }, 'update/sources': { items: [] }, 'panel-update': { current: 'v0.77.0', latest: 'v0.77.0', channel: 'stable', target: 'linux-amd64', available: false, installable: false, stale: false, checkedAt: now }, 'panel-update/history': { items: [], checkedAt: now, stale: false } }
    if (path in responses) return send(responses[path])
    unexpected.push(path); return send({}, 500)
  })
  try {
    await page.goto(`${baseURL}/tunnels`)
    await page.getByRole('button', { name: '创建隧道', exact: true }).click()
    let dialog = page.getByRole('dialog')
    await dialog.getByText('高级源站设置', { exact: true }).click()
    await dialog.getByLabel('HTTP Host', { exact: true }).fill('new.internal')
    await dialog.getByLabel('TLS SNI', { exact: true }).fill('origin.internal')
    await dialog.getByLabel('源站证书校验').selectOption('skip')
    await dialog.getByLabel('连接超时（秒）').fill('5')
    await dialog.getByLabel('远端名称').fill('new-fixture')
    await dialog.getByRole('button', { name: '创建', exact: true }).click()
    check(requests[0]?.body.originRequest.httpHostHeader === 'new.internal' && requests[0].body.originRequest.connectTimeout === '5s', 'creation lost settings')
    await page.getByRole('button', { name: '查看隧道', exact: true }).click()
    dialog = page.getByRole('dialog')
    await dialog.getByText('高级源站设置', { exact: true }).click()
    check(await dialog.getByLabel('HTTP Host', { exact: true }).inputValue() === 'app.internal', 'saved defaults not loaded')
    const rule = dialog.locator('.ingress-rule').first()
    await rule.getByText('源站覆盖设置', { exact: true }).click()
    check(await rule.getByLabel('源站证书校验').inputValue() === 'verify', 'explicit false lost')
    await rule.getByLabel('HTTP Host 设置').selectOption('default')
    await rule.getByLabel('连接超时（秒）').fill('7')
    await emit()
    check(await rule.getByLabel('HTTP Host 设置').inputValue() === 'default', 'SSE discarded draft')
    await dialog.getByRole('button', { name: '验证规则', exact: true }).click()
    await dialog.getByText('规则校验通过 · 命中规则 1 ·', { exact: true }).waitFor()
    await dialog.getByRole('button', { name: '保存', exact: true }).click()
    await emit()
    const saved = requests.find(r => r.method === 'PATCH')?.body
    check(saved?.originRequest.noTLSVerify === true && saved.ingress.rules[0].originRequest.noTLSVerify === false && saved.ingress.rules[0].originRequest.httpHostHeader === '' && saved.ingress.rules[0].originRequest.connectTimeout === '7s', 'save lost inheritance/reset/timeout')
    await dialog.getByRole('button', { name: '诊断', exact: true }).click()
    check(!requests.some(r => r.path.endsWith('/diagnose')), 'opening tab probed automatically')
    await dialog.getByLabel('检测规则').selectOption('api')
    const before = await page.locator('.toast').allTextContents()
    await dialog.getByRole('button', { name: '开始诊断', exact: true }).click()
    await dialog.getByText('正在诊断', { exact: true }).waitFor()
    tasks[0].state = 'succeeded'; tasks[0].result = { readOnly: true, diagnostic: { id, revision: item.revision, ruleId: 'api', checkedAt: now, origin: 'https://localhost:8443', reachable: false, steps: [{ layer: 'configuration', state: 'passed', message: '本地配置及凭据就绪' }, { layer: 'tls', state: 'failed', message: '源站证书校验失败，请核对 SNI 和证书信任链', durationMs: 10 }] } }
    await emit()
    await dialog.getByText('源站证书校验失败，请核对 SNI 和证书信任链').waitFor()
    check(!(await page.locator('.toast').allTextContents()).some(t => !before.includes(t)), 'diagnostic produced toast')
    check(await dialog.locator('.task-result').count() === 0, 'raw JSON in tunnel view')
    const sizes = []
    for (const width of [1280, 390]) { await page.setViewportSize({ width, height: 900 }); sizes.push(await page.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialog: document.querySelector('dialog').getBoundingClientRect().width }))); if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/origin-diagnostic-${width}.png`, fullPage: true }) }
    await dialog.getByRole('button', { name: '关闭', exact: true }).click()
    await page.setViewportSize({ width: 1280, height: 900 })
    await page.getByRole('button', { name: '日志', exact: true }).click()
    const log = page.locator('.task-row').filter({ hasText: '隧道连通诊断' })
    await log.getByText('结果 JSON', { exact: true }).click()
    check((await log.locator('pre').innerText()).includes('"ruleId": "api"'), 'result absent from logs')
    check(!errors.length && !unexpected.length && sizes.every(s => s.scroll <= s.width && s.dialog <= s.width), JSON.stringify({ errors, unexpected, sizes }))
    return { createEditAndValidation: true, explicitFalseAndReset: true, SSEPreservedDraft: true, onDemandQuietDiagnostic: true, logs: true, sizes, errors, unexpected }
  } finally { await context.close() }
}
