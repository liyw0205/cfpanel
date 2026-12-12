export default async function tunnelMaintenanceCheck(browserPage, { baseURL = 'http://127.0.0.1:5176', screenshotDir, capture = false } = {}) {
  const context = await browserPage.context().browser().newContext({ viewport: { width: 1280, height: 900 } })
  const page = await context.newPage(), errors = [], unexpected = [], requests = [], tasks = []
  page.setDefaultTimeout(6000)
  const now = new Date().toISOString(), id = '11111111-2222-4333-8444-555555555555'
  const account = { id: 'legacy', name: '默认账号', state: 'authorized', certificatePresent: true, checkedAt: now, stale: false }
  const item = { id, accountId: 'legacy', name: 'maintenance-fixture', originUrl: 'http://localhost:80', configMode: 'simple', protocol: 'auto', revision: 5, ownership: 'managed', localConfigState: 'valid', localRuntimeState: 'stopped', runtimeMode: 'process', credentialsPresent: true, remoteState: 'connected', connections: 1, autoStart: false }
  const history = [{ id: 'a'.repeat(24), revision: 4, createdAt: now, reason: 'configuration', configuration: { configMode: 'simple', originUrl: 'http://localhost:8080', protocol: 'auto', displayName: '' } }]
  const changes = [{ field: 'originUrl', before: 'http://localhost:80', after: 'http://localhost:8080' }]
  const cloud = { version: 1, pending: false, ingress: { rules: [{ id: 'remote-0', hostname: 'app.example.com', service: 'http://localhost:80' }], fallback: { service: 'http_status:404' } } }
  const snapshot = () => ({ items: [item], checkedAt: now, stale: false })
  const check = (v, message) => { if (!v) throw Error(message) }
  const emit = () => page.evaluate(data => window.__maintenanceStreams.at(-1)?.dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare: account, accounts: [account], tunnels: snapshot(), update: {} })
  page.on('pageerror', e => errors.push(e.message))
  page.on('dialog', dialog => dialog.accept())
  await page.addInitScript(() => { window.__maintenanceStreams = []; window.EventSource = class extends EventTarget { constructor() { super(); window.__maintenanceStreams.push(this) } close() {} } })
  await page.route('**/api/**', async route => {
    const req = route.request(), suffix = req.url().split('/api/')[1], path = suffix.split('?')[0]
    const query = Object.fromEntries((suffix.split('?')[1] || '').split('&').filter(Boolean).map(pair => pair.split('=').map(decodeURIComponent)))
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
    if (req.method() === 'POST' && path === 'tunnels/refresh/automatic') return send({ retryAfterSeconds: 60 })
    if (req.method() !== 'GET') {
      const body = req.headers()['content-type']?.includes('multipart') ? {} : req.postDataJSON()
      const kinds = { [`tunnels/${id}`]: 'tunnel.configure', [`tunnels/${id}/history`]: 'tunnel.history.save', [`tunnels/${id}/archive/preview`]: 'tunnel.archive.preview', [`tunnels/${id}/archive/restore`]: 'tunnel.archive.restore', [`tunnels/${id}/token/import`]: 'tunnel.token.import', [`tunnels/${id}/remote/configuration`]: req.method() === 'PATCH' ? 'tunnel.remote.configure' : 'tunnel.remote.refresh', [`tunnels/${id}/remote/configuration/verify`]: 'tunnel.remote.verify' }
      const kind = kinds[path]; if (!kind) { unexpected.push(path); return send({}, 500) }
      requests.push({ path, method: req.method(), body, query })
      let result = {}
      if (kind === 'tunnel.configure') Object.assign(item, body, { revision: item.revision + 1 })
      if (kind === 'tunnel.history.save') history.unshift({ ...history[0], id: 'b'.repeat(24), revision: item.revision })
      if (kind === 'tunnel.archive.preview') result = { revision: item.revision, archiveHash: 'c'.repeat(64), changes, hasCredentials: true }
      if (kind === 'tunnel.archive.restore') { item.revision++; result = { cloudResourcesUnchanged: true } }
      if (kind === 'tunnel.token.import') { Object.assign(item, { configSource: 'cloudflare', configMode: 'remote', originUrl: '', revision: item.revision + 1 }); result = { credentialsPresent: true } }
      if (kind === 'tunnel.remote.configure') { cloud.ingress = body.routing.ingress; cloud.version++; result = { remoteVerified: true } }
      if (kind === 'tunnel.remote.verify') { cloud.pending = false; result = { remoteVerified: true } }
      if (kind === 'tunnel.remote.refresh') result = { revision: item.revision, version: cloud.version, digest: 'd'.repeat(64), source: 'cloudflare', pending: cloud.pending, editable: true, routing: { configMode: 'ingress', ingress: cloud.ingress }, config: { ingress: cloud.ingress, 'warp-routing': { enabled: true } } }
      const task = { taskId: (tasks.length + 1).toString(16).padStart(24, '0'), kind, targetId: id, state: 'succeeded', phase: 'completed', startedAt: now, canCancel: false, result }
      tasks.unshift(task); return send(task, 202)
    }
    if (path === `tunnels/${id}/history`) return send({ items: history })
    if (path.startsWith(`tunnels/${id}/history/`)) return send({ revision: item.revision, changes })
    const responses = { 'auth/state': { setupRequired: false }, 'auth/session': { csrf: 'fixture' }, status: { version: 'v0.78.0', instanceId: 'fixture', port: 19119, startedAt: now }, config: { revision: 1, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'stable' } }, 'cloudflared/status': { usable: true, installed: true, platform: 'linux/amd64' }, 'cloudflare/status': account, 'cloudflare/accounts': { items: [account] }, tunnels: snapshot(), tasks: { items: tasks }, 'update/sources': { items: [] }, 'panel-update': { current: 'v0.78.0', latest: 'v0.78.0', channel: 'stable', target: 'linux-amd64', available: false, installable: false, stale: false, checkedAt: now }, 'panel-update/history': { items: [], checkedAt: now, stale: false } }
    if (path in responses) return send(responses[path]); unexpected.push(path); return send({}, 500)
  })
  try {
    await page.goto(`${baseURL}/tunnels`)
    await page.getByRole('button', { name: '查看隧道', exact: true }).click()
    const dialog = page.getByRole('dialog')
    await dialog.getByRole('button', { name: '历史与导出', exact: true }).click()
    await dialog.getByRole('button', { name: '比较', exact: true }).click()
    await dialog.getByText('originUrl', { exact: true }).click()
    await dialog.getByRole('button', { name: '回滚到此配置', exact: true }).waitFor()
    check((await dialog.getByRole('link', { name: '导出隧道 ZIP' }).getAttribute('href')).endsWith('includeCredentials=false'), 'credentials exported by default')
    await dialog.getByLabel('导出包含隧道凭据').check()
    check((await dialog.getByRole('link', { name: '导出隧道 ZIP' }).getAttribute('href')).endsWith('includeCredentials=true'), 'credential consent ignored')
    const sizes = [], screenshots = []
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      sizes.push(await page.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialog: document.querySelector('dialog').getBoundingClientRect().width })))
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/tunnel-history-${width}.png`, fullPage: true })
      if (capture && width === 390) screenshots.push((await page.screenshot()).toString('base64'))
    }
    item.revision++; await emit()
    await dialog.getByRole('button', { name: '回滚到此配置', exact: true }).waitFor({ state: 'detached' })
    await dialog.getByRole('button', { name: '保存快照', exact: true }).click()
    await dialog.getByRole('button', { name: '比较', exact: true }).nth(1).waitFor()
    await dialog.getByLabel('隧道 ZIP', { exact: true }).evaluate(input => { const files = new DataTransfer(); files.items.add(new File(['simulated ZIP'], 'fixture.zip', { type: 'application/zip' })); input.files = files.files; input.dispatchEvent(new Event('change', { bubbles: true })) })
    const beforeQuiet = await page.locator('.toast').allTextContents()
    await dialog.getByRole('button', { name: '预览恢复', exact: true }).click()
    await dialog.getByLabel('恢复凭据（需停止隧道）').check()
    check(!(await page.locator('.toast').allTextContents()).some(text => !beforeQuiet.includes(text) && text.includes('预览')), 'preview generated a toast')
    await dialog.getByRole('button', { name: '恢复所选内容', exact: true }).click()
    await emit()
    check(requests.find(r => r.path.endsWith('/archive/restore'))?.query.credentials === 'true', 'selective credential restore missing')
    await dialog.getByRole('button', { name: '配置', exact: true }).click()
    await dialog.getByText('高级源站设置', { exact: true }).click()
    await dialog.getByLabel('上传 CA', { exact: true }).evaluate(input => { const files = new DataTransfer(); files.items.add(new File(['-----BEGIN CERTIFICATE-----\nfixture\n-----END CERTIFICATE-----\n'], 'ca.pem', { type: 'application/x-pem-file' })); input.files = files.files; input.dispatchEvent(new Event('change', { bubbles: true })) })
    await dialog.getByText(/已载入 \d+ 字符/).waitFor()
    await dialog.getByRole('button', { name: '保存', exact: true }).click()
    await emit()
    check(requests.find(r => r.method === 'PATCH')?.body.originRequest.caPem.includes('CERTIFICATE'), 'CA upload missing from draft')
    await dialog.getByRole('button', { name: '凭据', exact: true }).click()
    await dialog.getByLabel('隧道运行 Token', { exact: true }).fill('fixture-runtime-token')
    await dialog.getByLabel('确认接管本机连接器，使用 Cloudflare 云端配置').check()
    await dialog.getByRole('button', { name: '导入运行 Token', exact: true }).click()
    await emit()
    check(await dialog.getByLabel('隧道运行 Token', { exact: true }).inputValue() === '', 'run token retained after submit')
    await page.setViewportSize({ width: 1280, height: 900 })
    await dialog.getByRole('button', { name: '云端配置', exact: true }).click()
    await dialog.getByText('云端版本 1 · 远程管理', { exact: true }).waitFor()
    await dialog.getByRole('button', { name: '手动', exact: true }).click()
    await dialog.getByLabel('服务地址', { exact: true }).fill('ssh://localhost:22')
    await dialog.getByRole('button', { name: '保存云端配置', exact: true }).click()
    await dialog.getByText('云端版本 2 · 远程管理', { exact: true }).waitFor()
    check(requests.filter(r => r.path.endsWith('/remote/configuration') && r.method === 'POST').length === 2, 'cloud config did not auto-refresh exactly once after save')
    cloud.pending = true
    await dialog.getByRole('button', { name: '重新读取', exact: true }).click()
    await dialog.getByRole('button', { name: '核验结果', exact: true }).click()
    await dialog.getByRole('button', { name: '核验结果', exact: true }).waitFor({ state: 'detached' })
    check(requests.filter(r => r.path.endsWith('/remote/configuration') && r.method === 'PATCH').length === 1, 'verification resubmitted mutation')
    for (const width of [1280, 390]) { await page.setViewportSize({ width, height: 900 }); if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/tunnel-remote-${width}.png`, fullPage: true }); if (capture && width === 1280) screenshots.push((await page.screenshot()).toString('base64')) }
    check(!errors.length && !unexpected.length && sizes.every(s => s.scroll <= s.width && s.dialog <= s.width), JSON.stringify({ errors, unexpected, sizes }))
    return { historyAutoLoadAndConflict: true, exportConsent: true, archiveSelection: true, CAUpload: true, tokenCleared: true, cloudAutoLoadAndRefresh: true, verifyWithoutReplay: true, sizes, errors, unexpected, screenshots }
  } finally { await context.close() }
}
