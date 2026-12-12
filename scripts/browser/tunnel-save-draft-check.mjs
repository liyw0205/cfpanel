export default async function tunnelSaveDraftCheck(page, { assetURL = 'http://127.0.0.1:19159' } = {}) {
  const origin = 'http://cfpanel-save.test:19119', now = new Date().toISOString()
  const id = '11111111-2222-4333-8444-555555555555', confirmations = [], errors = [], writes = []
  const clone = value => JSON.parse(JSON.stringify(value))
  const base = { id, accountId: 'legacy', name: 'save-fixture', configMode: 'simple', configSource: 'local', originUrl: 'http://localhost:80', protocol: 'auto', revision: 1, ownership: 'managed', localConfigState: 'valid', localRuntimeState: 'stopped', runtimeMode: 'process', remoteState: 'connected', connections: 1, credentialsPresent: true, autoStart: false }
  const authorization = { state: 'authorized', certificatePresent: true, checkedAt: now, stale: false }
  let local = clone(base), tasks = [], accepted, showSaved = true, immediate = false
  const check = (value, message) => { if (!value) throw new Error(message) }
  await page.unroute(`${origin}/**`)
  page.removeAllListeners('dialog')
  page.setDefaultTimeout(6000)
  page.on('pageerror', error => errors.push(error.message))
  page.on('dialog', dialog => { confirmations.push(dialog.message()); return dialog.dismiss() })
  await page.addInitScript(() => { window.EventSource = class extends EventTarget { close() {} } })
  await page.route(`${origin}/**`, async route => {
    const req = route.request(), path = req.url().slice(origin.length).split('?')[0]
    if (!path.startsWith('/api/')) return route.fulfill({ response: await route.fetch({ url: `${assetURL}${req.url().slice(origin.length)}` }) })
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
    if (req.method() !== 'GET') {
      check(path === `/api/tunnels/${id}` && req.method() === 'PATCH', `Unexpected write ${path}`)
      accepted = clone(req.postDataJSON()); writes.push(accepted)
      const task = { taskId: writes.length.toString(16).padStart(24, '0'), kind: 'tunnel.configure', targetId: id, state: 'queued', phase: 'queued', canCancel: false, startedAt: now, changedAt: now, bytes: 0, total: 0 }
      tasks.unshift(task)
      if (immediate) finish()
      return send(task, 202)
    }
    if (path === '/api/auth/state') return send({ setupRequired: false })
    if (path === '/api/auth/session') return send({ csrf: 'fixture-csrf' })
    if (path === '/api/status') return send({ version: 'fixture', instanceId: 'fixture', port: 19119, startedAt: now })
    if (path === '/api/config') return send({ schemaVersion: 55, revision: 1, server: { bind: '0.0.0.0', port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto' } })
    if (path === '/api/cloudflared/status') return send({ installed: true, usable: true, currentVersion: 'fixture', platform: 'linux/amd64' })
    if (path === '/api/cloudflare/status') return send(authorization)
    if (path === '/api/cloudflare/accounts') return send({ items: [{ ...authorization, id: 'legacy', name: 'Fixture', revision: 1 }] })
    if (path === '/api/tunnels') return send({ items: [showSaved ? local : base], checkedAt: now, stale: false })
    if (path === '/api/tasks') return send({ items: tasks })
    if (path === '/api/update/sources') return send({ items: [] })
    if (path === '/api/panel-update') return send({ current: 'fixture', latest: 'fixture', available: false, installable: false, checkedAt: now, stale: false })
    throw new Error(`Unexpected read ${path}`)
  })
  function finish(state = 'succeeded') {
    const task = tasks[0]
    task.state = state; task.phase = 'completed'
    if (state !== 'succeeded') { task.error = 'fixture save failed'; return }
    local = { ...clone(base), configMode: accepted.configMode, protocol: accepted.protocol, revision: accepted.revision + 1 }
    if (accepted.displayName) local.displayName = accepted.displayName
    if (accepted.configMode === 'simple') local.originUrl = accepted.originUrl
    else {
      delete local.originUrl
      local.ingress = clone(accepted.ingress)
      for (const rule of local.ingress.rules) {
        rule.hostname = rule.hostname.toLowerCase()
        if (!rule.path) delete rule.path
        if (!Object.keys(rule.originRequest || {}).length) delete rule.originRequest
      }
    }
    if (Object.keys(accepted.originRequest || {}).length) local.originRequest = clone(accepted.originRequest)
    task.result = { id, revision: local.revision, restartRequired: false }
  }
  async function open() {
    local = clone(base); tasks = []; showSaved = true
    await page.goto(`${origin}/tunnels`)
    await page.getByRole('button', { name: '查看隧道', exact: true }).click()
    return page.getByRole('dialog')
  }
  async function proxy(dialog, domain = 'socks.example.com') {
    await dialog.getByLabel('路由模式', { exact: true }).selectOption('proxy')
    await dialog.getByLabel('代理路由', { exact: true }).selectOption(domain ? 'domain' : 'fallback')
    if (domain) await dialog.getByLabel('代理域名', { exact: true }).fill(domain)
    await dialog.getByRole('button', { name: '应用代理规则', exact: true }).click()
    await dialog.getByLabel('确认切换路由模式并按当前配置保存', { exact: true }).check()
  }
  async function save(dialog) {
    const response = page.waitForResponse(r => r.url() === `${origin}/api/tunnels/${id}` && r.request().method() === 'PATCH')
    await dialog.getByRole('button', { name: '保存', exact: true }).click(); await response
  }
  async function guard(dialog, message) {
    const before = confirmations.length
    await dialog.getByRole('button', { name: '关闭', exact: true }).click()
    check(confirmations.length === before + 1 && await dialog.isVisible(), message)
  }
  async function cleanClose(dialog, message) {
    const before = confirmations.length
    await dialog.getByRole('button', { name: '关闭', exact: true }).click()
    check(confirmations.length === before, message)
    await dialog.waitFor({ state: 'hidden' })
  }
  await page.setViewportSize({ width: 1280, height: 960 })
  let dialog = await open()
  await proxy(dialog); await save(dialog)
  await guard(dialog, 'queued save discarded the draft')
  tasks[0].state = 'running'
  await page.getByText('保存隧道配置已提交', { exact: true }).waitFor({ state: 'hidden' })
  await guard(dialog, 'running save discarded the draft')
  showSaved = false; finish()
  await page.getByText('隧道配置保存成功', { exact: true }).waitFor()
  await guard(dialog, 'task success without persisted snapshot discarded the draft')
  showSaved = true
  await dialog.getByLabel('确认切换路由模式并按当前配置保存', { exact: true }).waitFor({ state: 'hidden' })
  await cleanClose(dialog, 'successful simple-to-proxy save still warned about unsaved configuration')
  dialog = await open()
  await proxy(dialog); await save(dialog); finish('failed')
  await page.getByText(/保存隧道配置失败/).first().waitFor()
  await guard(dialog, 'failed save discarded the draft')
  check(await dialog.getByLabel('代理域名', { exact: true }).inputValue() === 'socks.example.com', 'failed save lost proxy inputs')
  dialog = await open()
  await proxy(dialog); await save(dialog)
  await dialog.getByLabel('显示名称', { exact: true }).fill('edited after submit')
  finish()
  await dialog.getByLabel('确认切换路由模式并按当前配置保存', { exact: true }).waitFor({ state: 'hidden' })
  await guard(dialog, 'save completion discarded newer edits')
  check(await dialog.getByLabel('显示名称', { exact: true }).inputValue() === 'edited after submit', 'save completion overwrote newer edits')
  check(await dialog.getByRole('button', { name: '保存', exact: true }).isEnabled(), 'own save completion caused a revision conflict for newer edits')
  await save(dialog); finish()
  await dialog.getByRole('heading', { name: 'edited after submit', exact: true }).waitFor()
  await cleanClose(dialog, 'saving newer edits did not clear the dirty state')
  dialog = await open()
  await proxy(dialog, 'SOCKS.Example.com'); await save(dialog); finish()
  await dialog.getByLabel('确认切换路由模式并按当前配置保存', { exact: true }).waitFor({ state: 'hidden' })
  await cleanClose(dialog, 'backend hostname normalization left an unapplied proxy draft')
  immediate = true
  dialog = await open()
  await proxy(dialog); await save(dialog)
  await dialog.getByLabel('确认切换路由模式并按当前配置保存', { exact: true }).waitFor({ state: 'hidden' })
  await cleanClose(dialog, 'already completed response failed to synchronize the save baseline')
  immediate = false
  await page.setViewportSize({ width: 390, height: 844 })
  dialog = await open()
  await proxy(dialog, ''); await save(dialog); finish()
  await dialog.getByLabel('确认切换路由模式并按当前配置保存', { exact: true }).waitFor({ state: 'hidden' })
  await cleanClose(dialog, 'successful fallback proxy save still warned about unsaved configuration')
  dialog = await open()
  await dialog.getByLabel('路由模式', { exact: true }).selectOption('ingress')
  await dialog.getByLabel('路由模式', { exact: true }).selectOption('simple')
  await cleanClose(dialog, 'inactive ingress or confirmation fields caused a false dirty state')
  check(!errors.length, errors.join('; '))
  return { queuedAndRunningProtected: true, snapshotRequired: true, proxySaveClosesCleanly: true, failurePreservesDraft: true, newerEditsPreserved: true, normalizedHostname: true, immediateCompletion: true, mobileFallback: true, inactiveFieldsIgnored: true, writes: writes.length, confirmations: confirmations.length, errors }
}
