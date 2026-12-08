export default async function pagesDNS(page, { baseURL = 'http://127.0.0.1:19179', viewportWidth = 1280 } = {}) {
  const errors = [], calls = [], check = (ok, reason) => { if (!ok) throw Error(reason) }
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  const name = 'fixture-pages', hostname = 'site.example.com', zone = { id: 'b'.repeat(32), name: 'example.com', status: 'active', paused: false, accountId: 'a'.repeat(32) }
  const nestedZone = { ...zone, id: 'e'.repeat(32), name: hostname }, zones = [zone, nestedZone]
  let selectedZone = zone
  const project = { id: 'project-1', name, subdomain: 'fixture-unique.pages.dev', productionBranch: 'main', domains: [hostname], source: 'direct_upload', hasFunctions: false, functionsKnown: true, fingerprint: 'f'.repeat(64), environments: { production: { variables: [], bindingCounts: {} }, preview: { variables: [], bindingCounts: {} } } }
  const record = { profileId: 'legacy', accountId: 'a'.repeat(32), name, provider: 'pages', ownership: 'adopted', status: 'ready', revision: 1, fingerprint: project.fingerprint, pages: { kind: 'adopt', projectId: project.id, productionBranch: 'main' } }
  let sequence = 0, records = [], pending = [], failPreview = false, queued = false, lost = false, external = false
  const preview = () => ({ hostname, target: project.subdomain, projectId: project.id, projectFingerprint: project.fingerprint, domainFingerprint: 'd'.repeat(64), revision: 1, fingerprint: 'e'.repeat(64), checkedAt: new Date().toISOString(), createAllowed: !external && !records.length && !pending.length, deletable: external || pending.length ? [] : records.filter(item => item.type === 'CNAME' && item.content === project.subdomain).map(item => item.id), dns: { zones: external ? [] : zones, zone: external ? undefined : selectedZone, records, pending, fingerprint: 'c'.repeat(64) } })
  await page.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0]
    const send = (value, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) })
    if (request.method() === 'GET') {
      if (path.endsWith('/domains')) return send({ items: [{ id: 'binding-1', domainId: 'domain-1', name: hostname, fingerprint: 'd'.repeat(64), status: 'pending', createdAt: new Date().toISOString() }], record, checkedAt: new Date().toISOString(), stale: false, cacheMiss: false })
      if (path.endsWith(`/${name}`)) return send({ project, record, checkedAt: new Date().toISOString(), stale: false, cacheMiss: false })
      throw Error(`Unexpected GET ${path}`)
    }
    const body = request.postDataJSON(), action = path.split('/').at(-1)
    if (path.endsWith('/domains/refresh')) return send({ taskId: String(++sequence).padStart(24, '0'), kind: 'apps.pages.domains.refresh', state: 'succeeded', targetId: 'account:legacy', startedAt: new Date().toISOString(), result: { name } }, 202)
    calls.push({ action, body })
    if (action === 'preview' && failPreview) return send({ error: { code: 'dns_forbidden', message: 'fixture permission failure' } }, 403)
    let result = { name, hostname }, state = 'succeeded'
    if (action === 'preview') {
      selectedZone = zones.find(item => item.id === body.zoneId) || zone
      result.preview = preview()
    }
    else if (action === 'create' || action === 'delete') {
      check(body.hostname === hostname && body.confirmHostname === hostname && body.zoneId === zone.id && body.fingerprint === 'e'.repeat(64) && body.revision === 1, 'DNS write missing preview or confirmation')
      check(!('content' in body) && !('token' in body), 'Browser selected DNS target/token')
      if (action === 'create') {
        check(!records.length && !pending.length, 'Conflicting DNS create was submitted')
        records = [{ id: 'c'.repeat(32), type: 'CNAME', name: hostname, content: project.subdomain, proxied: body.proxied, ttl: 1, fingerprint: 'a'.repeat(64) }]
        if (lost) { pending = [{ id: '9'.repeat(24), operation: 'create', zoneId: zone.id, name: hostname, type: 'CNAME', state: 'needs_review', createdAt: new Date().toISOString() }]; state = 'partial'; result.needsReview = true }
      } else {
        check(body.recordId === records[0].id, 'Deletion did not select exact DNS ID')
        records = []
      }
    } else if (action === 'verify') { check(body.intentId === pending[0].id, 'Wrong pending intent'); result.needsReview = true; result.verified = false }
    else if (action === 'dismiss') { check(body.confirmHostname === hostname && body.intentId === pending[0].id, 'Unconfirmed pending dismissal'); pending = [] }
    else throw Error(`Unexpected POST ${path}`)
    const task = { taskId: String(++sequence).padStart(24, '0'), kind: `apps.pages.domains.dns.${action}`, state: queued && action === 'create' ? 'queued' : state, targetId: 'account:legacy', startedAt: new Date().toISOString(), changedAt: new Date().toISOString(), result }
    return send(task, 202)
  })
  await page.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }))
  await page.setViewportSize({ width: viewportWidth, height: 900 })
  await page.goto(`${baseURL}/`)
  await page.evaluate(async name => {
    const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
    const { default: Pane } = await import('/src/components/PagesDetailsDialog.vue')
    const { default: Toast } = await import('/src/components/ToastHost.vue')
    const state = reactive({ tasks: [], open: true }); window.__pagesDNS = state
    createApp({ render: () => [state.open ? h(Pane, { accountId: 'legacy', projectName: name, tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks] }, onClose: () => { state.open = false } }) : null, h(Toast)] }).mount('#app')
  }, name)
  await page.getByRole('tab', { name: '域名', exact: true }).click()
  await page.getByRole('button', { name: `管理 ${hostname} DNS`, exact: true }).click()
  const dialog = page.getByRole('dialog', { name: `DNS：${hostname}`, exact: true })
  await dialog.getByRole('button', { name: '创建 CNAME', exact: true }).waitFor()
  check(calls.filter(item => item.action === 'preview').length === 1, 'DNS preview did not load once on open')
  await dialog.getByLabel('Cloudflare 区域', { exact: true }).selectOption(nestedZone.id)
  await dialog.getByRole('button', { name: '刷新 Pages DNS 预览', exact: true }).waitFor()
  await page.waitForFunction(id => [...document.querySelectorAll('dialog[open]')].at(-1)?.querySelector('select')?.value === id && ![...document.querySelectorAll('dialog[open]')].at(-1)?.querySelector('select')?.disabled, nestedZone.id)
  check(calls.at(-1).body.zoneId === nestedZone.id, 'Zone choice did not fetch a new preview')
  await dialog.getByLabel('Cloudflare 区域', { exact: true }).selectOption(zone.id)
  await page.waitForFunction(() => ![...document.querySelectorAll('dialog[open]')].at(-1)?.querySelector('select')?.disabled)
  const initialPreviews = calls.filter(item => item.action === 'preview').length
  await dialog.getByRole('button', { name: '创建 CNAME', exact: true }).click()
  check(await dialog.getByRole('button', { name: '确认创建 CNAME', exact: true }).isDisabled(), 'Create enabled without hostname confirmation')
  await dialog.getByLabel('Cloudflare 代理', { exact: true }).uncheck()
  await dialog.getByLabel('输入完整域名确认', { exact: true }).fill(hostname)
  queued = true
  await dialog.getByRole('button', { name: '确认创建 CNAME', exact: true }).click()
  await page.waitForFunction(() => window.__pagesDNS.tasks[0]?.kind === 'apps.pages.domains.dns.create' && window.__pagesDNS.tasks[0]?.state === 'queued')
  check(await dialog.getByRole('button', { name: '刷新 Pages DNS 预览', exact: true }).isDisabled(), 'Queued task did not lock DNS controls')
  await page.evaluate(() => { window.__pagesDNS.tasks[0] = { ...window.__pagesDNS.tasks[0], state: 'succeeded' } })
  await dialog.getByRole('button', { name: `删除 CNAME ${'c'.repeat(32)}`, exact: true }).waitFor()
  check(calls.filter(item => item.action === 'preview').length === initialPreviews + 1, 'Completed create did not refresh once')
  check(calls.find(item => item.action === 'create').body.proxied === false, 'Proxy choice ignored')
  queued = false
  await dialog.getByRole('button', { name: `删除 CNAME ${'c'.repeat(32)}`, exact: true }).click()
  check(await dialog.getByRole('button', { name: '确认删除 CNAME', exact: true }).isDisabled(), 'Delete enabled without confirmation')
  await dialog.getByLabel('输入完整域名确认', { exact: true }).fill(hostname)
  failPreview = true
  await dialog.getByRole('button', { name: '刷新 Pages DNS 预览', exact: true }).click()
  await dialog.getByText('本次 DNS 核对未完成，可重新刷新；详情见日志。', { exact: true }).waitFor()
  check(await dialog.getByRole('button', { name: '确认删除 CNAME', exact: true }).isDisabled(), 'Failed refresh allowed stale deletion')
  check(await dialog.getByRole('cell', { name: project.subdomain, exact: true }).count() === 1, 'Failure erased prior records')
  failPreview = false
  await dialog.getByRole('button', { name: '刷新 Pages DNS 预览', exact: true }).click()
  await dialog.getByText('本次 DNS 核对未完成，可重新刷新；详情见日志。', { exact: true }).waitFor({ state: 'hidden' })
  await dialog.getByLabel('输入完整域名确认', { exact: true }).fill(hostname)
  await dialog.getByRole('button', { name: '确认删除 CNAME', exact: true }).click()
  await dialog.getByRole('button', { name: '创建 CNAME', exact: true }).waitFor()
  check(calls.filter(item => item.action === 'delete').length === 1, 'Deletion replayed')
  lost = true
  await dialog.getByRole('button', { name: '创建 CNAME', exact: true }).click()
  await dialog.getByLabel('输入完整域名确认', { exact: true }).fill(hostname)
  await dialog.getByRole('button', { name: '确认创建 CNAME', exact: true }).click()
  await dialog.getByRole('button', { name: '只读核验', exact: true }).waitFor()
  check(await dialog.getByRole('button', { name: '创建 CNAME', exact: true }).count() === 0, 'Unknown write allowed create replay')
  await dialog.getByRole('button', { name: '只读核验', exact: true }).click()
  await dialog.getByRole('button', { name: '解除核验锁', exact: true }).waitFor()
  await dialog.getByRole('button', { name: '解除核验锁', exact: true }).click()
  check(await dialog.getByRole('button', { name: '确认解除核验锁', exact: true }).isDisabled(), 'Dismissal lacked confirmation')
  await dialog.getByLabel('输入完整域名确认', { exact: true }).fill(hostname)
  await dialog.getByRole('button', { name: '确认解除核验锁', exact: true }).click()
  await dialog.getByRole('button', { name: `删除 CNAME ${'c'.repeat(32)}`, exact: true }).waitFor()
  external = true
  await dialog.getByRole('button', { name: '刷新 Pages DNS 预览', exact: true }).click()
  await dialog.getByText('未找到可访问的 Cloudflare 区域。外部 DNS 需自行配置上述 CNAME，面板未修改记录。', { exact: true }).waitFor()
  check(await dialog.getByRole('button', { name: '创建 CNAME', exact: true }).count() === 0, 'External DNS became writable')
  external = false
  records[0].content = `${'long-domain-'.repeat(8)}example.net`
  await dialog.getByRole('button', { name: '刷新 Pages DNS 预览', exact: true }).click()
  await dialog.getByText('已有同名记录，不能自动覆盖。', { exact: true }).waitFor()
  const sizes = []
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 900 })
    sizes.push(await page.evaluate(() => {
      const active = [...document.querySelectorAll('dialog[open]')].at(-1), rect = active.getBoundingClientRect()
      return { width: innerWidth, right: rect.right, left: rect.left, overflow: active.scrollWidth > active.clientWidth + 2 }
    }))
  }
  check(sizes.every(item => item.left >= 0 && item.right <= item.width + 1 && !item.overflow), 'DNS dialog overflowed viewport')
  check(errors.length === 0, `Page errors: ${errors.join('; ')}`)
  return { sizes, errors, calls: calls.map(item => item.action), state: 'conflict preview' }
}
