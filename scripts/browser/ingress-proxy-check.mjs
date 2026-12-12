export default async function ingressProxyCheck(page, { assetURL = 'http://127.0.0.1:19159' } = {}) {
  const origin = 'http://cfpanel-ingress.test:19119', now = new Date().toISOString(), errors = [], requests = [], tasks = [], clone = value => JSON.parse(JSON.stringify(value))
  const id = '11111111-2222-4333-8444-555555555555', remoteId = '22222222-2222-4333-8444-555555555555'
  const authorization = { state: 'authorized', certificatePresent: true, checkedAt: now, stale: false }
  const accounts = [{ ...authorization, id: 'legacy', name: 'Fixture', revision: 1 }]
  const original = { rules: [{ id: 'web', hostname: 'app.example.com', path: '^/api/(v1|v2)/.*', service: 'https://localhost:443', originRequest: { noTLSVerify: false } }], fallback: { service: 'http_status:404' } }
  const local = { id, accountId: 'legacy', name: 'local-rules', configMode: 'ingress', configSource: 'local', ingress: clone(original), originUrl: '', protocol: 'auto', revision: 3, ownership: 'managed', localConfigState: 'valid', localRuntimeState: 'stopped', runtimeMode: 'process', remoteState: 'connected', connections: 1, credentialsPresent: true, autoStart: false, dnsRoutes: ['app.example.com'] }
  const remote = { ...local, id: remoteId, name: 'remote-rules', configSource: 'cloudflare', configMode: 'remote' }
  const items = [local, remote]
  let cloud = clone(original), version = 1, failRemote = true
  const check = (value, message) => { if (!value) throw new Error(message) }
  await page.unroute(`${origin}/**`)
  page.removeAllListeners('dialog')
  page.setDefaultTimeout(5000)
  page.on('pageerror', error => errors.push(error.message))
  let acceptDialogs = true
  const confirmations = []
  page.on('dialog', dialog => { confirmations.push(dialog.message()); return acceptDialogs ? dialog.accept() : dialog.dismiss() })
  await page.addInitScript(() => { window.EventSource = class extends EventTarget { close() {} } })
  await page.route(`${origin}/**`, async route => {
    const req = route.request(), path = req.url().slice(origin.length).split('?')[0]
    if (!path.startsWith('/api/')) return route.fulfill({ response: await route.fetch({ url: `${assetURL}${req.url().slice(origin.length)}` }) })
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
    if (req.method() !== 'GET') {
      const body = req.postDataJSON(), remoteConfig = path === `/api/tunnels/${remoteId}/remote/configuration`
      const validation = path.endsWith('/ingress/validate')
      check(path === '/api/tunnels' || path === `/api/tunnels/${id}` || remoteConfig || validation, `Unexpected mutation ${path}`)
      requests.push({ path, method: req.method(), body })
      const kind = remoteConfig ? req.method() === 'PATCH' ? 'tunnel.remote.configure' : 'tunnel.remote.refresh' : validation ? 'tunnel.ingress.validate' : path === '/api/tunnels' ? 'tunnel.create' : 'tunnel.configure'
      const task = { taskId: (tasks.length + 1).toString(16).padStart(24, '0'), kind, targetId: remoteConfig ? remoteId : path === '/api/tunnels' || path === '/api/tunnels/ingress/validate' ? 'tunnel:create:ingress' : id, state: 'succeeded', phase: 'completed', canCancel: false, startedAt: now, changedAt: now, bytes: 0, total: 0, result: {} }
      if (kind === 'tunnel.remote.refresh') task.result = { revision: remote.revision, version, digest: 'a'.repeat(64), source: 'cloudflare', pending: false, editable: true, routing: { configMode: 'ingress', ingress: cloud }, config: { ingress: cloud, 'warp-routing': { enabled: true } } }
      if (kind === 'tunnel.remote.configure') {
        if (failRemote) { task.state = 'failed'; task.error = '模拟保存失败'; failRemote = false }
        else { cloud = clone(body.routing.ingress); version++; task.result = { remoteVerified: true } }
      }
      if (kind === 'tunnel.ingress.validate') task.result = { valid: true, match: { ruleId: body.ingress.rules[0]?.id, ruleIndex: 0, service: body.ingress.rules[0]?.service, fallback: !body.ingress.rules.length } }
      if (kind === 'tunnel.configure') { Object.assign(local, body, { revision: local.revision + 1 }); task.result = { id, revision: local.revision, restartRequired: false } }
      tasks.unshift(task)
      return send(task, 202)
    }
    if (path === '/api/auth/state') return send({ setupRequired: false })
    if (path === '/api/auth/session') return send({ csrf: 'fixture-csrf' })
    if (path === '/api/status') return send({ version: 'fixture', instanceId: 'fixture', port: 19119, startedAt: now })
    if (path === '/api/config') return send({ schemaVersion: 55, revision: 1, server: { bind: '0.0.0.0', port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto' } })
    if (path === '/api/cloudflared/status') return send({ installed: true, usable: true, currentVersion: 'fixture', platform: 'linux/amd64' })
    if (path === '/api/cloudflare/status') return send(authorization)
    if (path === '/api/cloudflare/accounts') return send({ items: accounts })
    if (path === '/api/tunnels') return send({ items, checkedAt: now, stale: false })
    if (path === '/api/tasks') return send({ items: tasks })
    if (path === '/api/update/sources') return send({ items: [] })
    if (path === '/api/panel-update') return send({ current: 'fixture', latest: 'fixture', available: false, installable: false, checkedAt: now, stale: false })
    throw new Error(`Unexpected read ${path}`)
  })
  await page.setViewportSize({ width: 1280, height: 960 })
  await page.goto(`${origin}/tunnels`)
  await page.getByRole('heading', { name: '隧道列表', exact: true }).waitFor()
  await page.getByRole('button', { name: '创建隧道', exact: true }).click()
  let dialog = page.getByRole('dialog')
  await dialog.getByLabel('远端名称', { exact: true }).fill('visual-rules')
  await dialog.getByLabel('路由模式', { exact: true }).selectOption('ingress')
  await dialog.getByLabel('Hostname', { exact: true }).fill('new.example.com')
  await dialog.getByLabel('匹配条件', { exact: true }).selectOption('both')
  await dialog.getByLabel('路径匹配', { exact: true }).selectOption('prefix')
  await dialog.getByLabel('路径', { exact: true }).fill('/api.v1')
  await dialog.getByLabel('服务类型', { exact: true }).first().selectOption('https')
  await dialog.getByLabel('源站主机', { exact: true }).fill('127.0.0.1')
  await dialog.getByLabel('源站端口', { exact: true }).fill('8443')
  await dialog.getByRole('button', { name: '复制规则', exact: true }).click()
  await dialog.locator('.ingress-rule').nth(1).locator(':scope > summary').click()
  await dialog.getByLabel('Hostname', { exact: true }).nth(1).fill('copy.example.com')
  await dialog.getByRole('button', { name: '上移', exact: true }).nth(1).click()
  await dialog.getByRole('button', { name: '手动', exact: true }).click()
  check(await dialog.getByLabel('Path 正则', { exact: true }).first().inputValue() === '^/api\\.v1(?:/.*)?$', 'path builder lost prefix or escaping')
  check(await dialog.getByLabel('服务地址', { exact: true }).first().inputValue() === 'https://127.0.0.1:8443', 'service fields not committed')
  await dialog.getByRole('button', { name: '可视化', exact: true }).click()
  await dialog.getByLabel('源站端口', { exact: true }).first().fill('70000')
  await dialog.getByLabel('源站主机', { exact: true }).first().fill('localhost')
  await dialog.getByLabel('源站端口', { exact: true }).first().fill('8443')
  await dialog.getByLabel('源站主机', { exact: true }).first().fill('127.0.0.1')
  check(await dialog.locator('form').evaluate(form => form.checkValidity()), 'correcting port left stale validity on host')
  await dialog.getByRole('button', { name: '验证规则', exact: true }).click()
  await dialog.getByText('规则校验通过 · 命中规则 1 · https://127.0.0.1:8443', { exact: true }).waitFor()
  const create = page.waitForResponse(r => r.url() === `${origin}/api/tunnels` && r.request().method() === 'POST')
  await dialog.getByRole('button', { name: '创建', exact: true }).click(); await create; await dialog.waitFor({ state: 'hidden' })
  const visual = requests.find(r => r.path === '/api/tunnels').body
  check(visual.ingress.rules.length === 2 && visual.ingress.rules[0].hostname === 'copy.example.com' && new Set(visual.ingress.rules.map(r => r.id)).size === 2, 'copy/reorder broke canonical payload')
  for (const type of ['socks5', 'http']) {
    await page.getByRole('button', { name: '创建隧道', exact: true }).click()
    dialog = page.getByRole('dialog')
    await dialog.getByLabel('远端名称', { exact: true }).fill(`proxy-${type}`)
    await dialog.getByLabel('路由模式', { exact: true }).selectOption('proxy')
    if (type === 'http') {
      await dialog.getByLabel('代理类型', { exact: true }).selectOption('http')
      check(await dialog.getByLabel('代理端口', { exact: true }).inputValue() === '', 'HTTP proxy guessed the source port')
      check(await dialog.getByRole('button', { name: '创建', exact: true }).isDisabled(), 'unapplied proxy could be saved')
      await dialog.getByLabel('代理端口', { exact: true }).fill('8888')
    }
    await dialog.getByRole('button', { name: '应用代理规则', exact: true }).click()
    const posted = page.waitForResponse(r => r.url() === `${origin}/api/tunnels` && r.request().method() === 'POST')
    await dialog.getByRole('button', { name: '创建', exact: true }).click(); await posted; await dialog.waitFor({ state: 'hidden' })
    const body = requests.at(-1).body
    check(body.configMode === 'ingress' && body.ingress.rules.length === 0 && body.ingress.fallback.service === `tcp://127.0.0.1:${type === 'http' ? '8888' : '10801'}`, `${type} proxy not TCP fallback`)
    check(!body.autoStart && !body.startAfterCreate, 'proxy changed startup policy')
  }
  await page.getByRole('row').filter({ hasText: 'local-rules' }).getByRole('button', { name: '查看隧道', exact: true }).click()
  dialog = page.getByRole('dialog')
  await dialog.getByLabel('路由模式', { exact: true }).selectOption('proxy')
  await dialog.getByLabel('代理域名', { exact: true }).fill('socks.example.com')
  acceptDialogs = false
  await dialog.getByRole('button', { name: '关闭', exact: true }).click()
  check(await dialog.isVisible(), 'closing discarded unapplied local proxy')
  await dialog.getByRole('button', { name: '访问', exact: true }).click()
  check(await dialog.getByLabel('代理域名', { exact: true }).inputValue() === 'socks.example.com', 'tab switch discarded unapplied proxy')
  await dialog.getByLabel('路由模式', { exact: true }).selectOption('ingress')
  check(await dialog.getByLabel('路由模式', { exact: true }).inputValue() === 'proxy' && await dialog.getByLabel('代理域名', { exact: true }).inputValue() === 'socks.example.com', 'rejected mode change left select or proxy draft inconsistent')
  acceptDialogs = true
  await dialog.getByRole('button', { name: '应用代理规则', exact: true }).click()
  const saved = page.waitForResponse(r => r.url() === `${origin}/api/tunnels/${id}` && r.request().method() === 'PATCH')
  await dialog.getByRole('button', { name: '保存', exact: true }).click(); await saved
  const localBody = requests.find(r => r.path === `/api/tunnels/${id}`).body
  check(JSON.stringify(localBody.ingress.rules[0]) === JSON.stringify(original.rules[0]), 'proxy overwrote existing custom rule or origin settings')
  check(localBody.ingress.rules[1].service === 'tcp://127.0.0.1:10801' && !('autoStart' in localBody), 'local proxy changed unrelated policy')
  await dialog.getByRole('button', { name: '访问', exact: true }).click()
  check(await dialog.getByLabel('客户端代理类型', { exact: true }).inputValue() === 'tcp', 'access guessed the saved TCP application protocol')
  await dialog.getByLabel('公网域名', { exact: true }).fill('socks.example.com')
  await dialog.getByText('cloudflared access tcp --hostname socks.example.com --url 127.0.0.1:10802', { exact: true }).waitFor()
  await dialog.getByRole('button', { name: '复制连接命令', exact: true }).click()
  await dialog.getByText('连接命令已复制', { exact: true }).waitFor()
  await dialog.getByRole('button', { name: '关闭', exact: true }).click()
  await page.getByRole('row').filter({ hasText: 'remote-rules' }).getByRole('button', { name: '查看隧道', exact: true }).click()
  dialog = page.getByRole('dialog')
  await dialog.getByLabel('路由模式', { exact: true }).selectOption('代理')
  await dialog.getByLabel('代理域名', { exact: true }).fill('remote-socks.example.com')
  await dialog.getByRole('button', { name: '应用代理规则', exact: true }).click()
  acceptDialogs = false
  await dialog.getByRole('button', { name: '关闭', exact: true }).click()
  check(await dialog.isVisible(), 'closing discarded remote draft')
  await dialog.getByRole('button', { name: '本机设置', exact: true }).click()
  check(await dialog.getByLabel('代理域名', { exact: true }).inputValue() === 'remote-socks.example.com', 'tab switch discarded remote draft')
  acceptDialogs = true
  await dialog.getByRole('button', { name: '保存云端配置', exact: true }).click()
  await dialog.getByText('模拟保存失败', { exact: true }).waitFor()
  check(await dialog.getByLabel('代理域名', { exact: true }).inputValue() === 'remote-socks.example.com', 'failed remote save discarded draft')
  await dialog.getByRole('button', { name: '保存云端配置', exact: true }).click()
  await dialog.getByText('云端版本 2 · 远程管理', { exact: true }).waitFor()
  check(cloud.rules.length === 2 && JSON.stringify(cloud.rules[0]) === JSON.stringify(original.rules[0]), 'cloud proxy lost old routing')
  check(requests.filter(r => r.path.endsWith('/remote/configuration') && r.method === 'PATCH').length === 2, 'cloud write was retried automatically')
  await dialog.getByRole('button', { name: '关闭', exact: true }).click()
  await page.getByRole('row').filter({ hasText: 'local-rules' }).getByRole('button', { name: '查看隧道', exact: true }).click()
  const dimensions = []
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 960 })
    dimensions.push(await page.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialog: document.querySelector('dialog').scrollWidth, body: document.querySelector('.editor-body').scrollWidth, client: document.querySelector('.editor-body').clientWidth })))
  }
  check(dimensions.every(v => v.scroll <= v.width && v.body <= v.client), `Overflow: ${JSON.stringify(dimensions)}`)
  check(!errors.length, errors.join('; '))
  return { visualRules: true, copyAndOrder: true, manualRoundTrip: true, fieldValidity: true, draftGuards: confirmations.length, socks5AndHTTP: true, originalRulesPreserved: true, accessCommand: true, cloudFailurePreservesDraft: true, writes: requests.length, dimensions, errors }
}
