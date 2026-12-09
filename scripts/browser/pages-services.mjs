export default async function pagesServices(page, { baseURL = 'http://127.0.0.1:19719', includeScreenshots = false } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1280, height: 900 } })
  const view = await context.newPage(), calls = [], reads = [], errors = [], sizes = [], screenshots = []
  view.setDefaultTimeout(8000)
  view.on('pageerror', error => errors.push(error.message))
  const name = 'fixture-pages', now = new Date().toISOString(), check = (ok, message) => { if (!ok) throw Error(message) }
  const env = (services, variables = []) => ({ services, variables, compatibilityFlags: [], bindingCounts: { services: services.length }, resources: [], bindingNames: [...services.map(item => item.name), ...variables.map(item => item.name)], wranglerManaged: false })
  const project = { id: 'project-1', name, productionBranch: 'main', source: 'direct_upload', domains: [], hasFunctions: true, functionsKnown: true, fingerprint: 'f'.repeat(64), environments: {
    preview: env([{ name: 'API', service: 'api', entrypoint: 'Api', environment: 'production', editable: true }, { name: 'OLD', service: 'legacy-api', environment: 'staging', editable: false }, { name: 'EXT', service: 'extended-api', editable: false }], [{ name: 'KEEP', type: 'plain_text', value: 'preview-original', editable: true }]),
    production: env([{ name: 'PROD', service: 'api-prod', editable: true }], [{ name: 'PROD_VAR', type: 'plain_text', value: 'production-original', editable: true }]),
  } }
  project.environments.preview.bindingNames.push('DO')
  let record = { profileId: 'legacy', accountId: 'a'.repeat(32), provider: 'pages', name, ownership: 'adopted', status: 'ready', revision: 1, pages: { kind: 'adopt', projectId: project.id, productionBranch: 'main' }, buildSource: {
    environment: 'preview', branch: 'preview', recordedAt: now, taskId: 'd'.repeat(24), receipt: { buildId: 'c'.repeat(24), params: { target: 'pages', config: 'wrangler.toml', root: '.', environment: 'preview', services: [{ name: 'API', service: 'api-next' }, { name: 'NEW', service: 'api-new', entrypoint: 'Api' }] }, review: [], createdAt: now },
  } }
  let sequence = 0, lost = false, reject = false
  await view.route('**/api/**', async route => {
    const request = route.request(), url = await view.evaluate(value => { const url = new URL(value); return { pathname: url.pathname, provider: url.searchParams.get('provider') } }, request.url()), path = url.pathname.split('/api/')[1]
    const send = (body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })
    if (request.method() === 'GET') {
      reads.push(path)
      if (path.endsWith('/worker-services')) { check(url.provider === 'pages', 'Target lookup borrowed Workers token'); return send({ items: ['api', 'api-next', 'api-new', 'api-prod'].map(name => ({ name, provider: 'workers' })) }) }
      if (path.endsWith('/config') || path.endsWith(`/${name}`)) return send({ project, record, checkedAt: now, cacheMiss: false, stale: false })
      throw Error(`Unexpected read ${path}`)
    }
    const body = request.postDataJSON(), action = path.endsWith('/config') ? 'save' : path.split('/').at(-1)
    calls.push({ action, body })
    let state = 'succeeded', result = { name }
    if (action === 'save') {
      check(body.confirmName === name && body.revision === record.revision && body.fingerprint === project.fingerprint, 'Identity confirmation missing')
      if (reject) { state = 'failed'; result = { name }; }
      else {
        const selected = project.environments[body.environment]
        for (const change of body.services || []) {
          selected.services = selected.services.filter(item => item.name !== change.name)
          if (change.action === 'set') selected.services.push({ name: change.name, service: change.service, entrypoint: change.entrypoint || '', environment: 'production', editable: true })
        }
        record = { ...record, revision: record.revision + 1 }
        if (lost) { state = 'partial'; result.verifyRequired = true; record.pagesConfigIntent = { environment: body.environment, serviceWrite: true, accepted: false, taskId: 'unknown' } }
        else { result.configSaved = true; result.requiresDeployment = true }
      }
    } else if (action === 'acknowledge') { delete record.pagesConfigIntent; record.revision++ }
    else if (action !== 'refresh') throw Error(`Unexpected cloud mutation ${path}`)
    return send({ taskId: String(++sequence).padStart(24, '0'), kind: action === 'refresh' ? 'apps.pages.refresh' : `apps.pages.config.${action}`, targetId: 'account:legacy', state, result, error: state === 'failed' ? 'fixture rejected' : undefined, startedAt: now }, 202)
  })
  await view.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }))
  try {
    await view.goto(`${baseURL}/`)
    await view.evaluate(async name => {
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
      const { default: Pane } = await import('/src/components/PagesDetailsDialog.vue')
      const { default: Toast } = await import('/src/components/ToastHost.vue')
      const state = reactive({ tasks: [] })
      createApp({ render: () => [h(Pane, { accountId: 'legacy', projectName: name, tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks] } }), h(Toast)] }).mount('#app')
    }, name)
    await view.getByRole('tab', { name: '配置', exact: true }).click()
    const rows = view.locator('.service-binding-row'), sourceButton = view.getByRole('button', { name: '载入源码服务草稿', exact: true })
    await rows.nth(0).getByLabel('服务绑定名称', { exact: true }).waitFor()
    check(calls.length === 0 && !reads.some(path => path.endsWith('/worker-services')), 'Source automatically applied or read target metadata')
    check(await rows.nth(1).getByLabel('服务绑定操作', { exact: true }).isDisabled() && await rows.nth(2).getByLabel('服务绑定操作', { exact: true }).isDisabled(), 'Legacy/extension service editable')
    await sourceButton.click()
    await view.getByText('源码服务草稿已载入，尚未保存。', { exact: true }).waitFor()
    await rows.nth(3).getByLabel('目标 Worker', { exact: true }).selectOption('api-new')
    check(calls.length === 0 && await rows.nth(0).getByLabel('目标 Worker', { exact: true }).inputValue() === 'api-next', 'Source merge wrote cloud or lost target')
    check(await rows.nth(0).getByLabel('命名入口', { exact: true }).inputValue() === '', 'Source did not clear old entrypoint')
    check(await view.locator('.toast').count() === 0, 'Draft selection produced toast noise')
    await view.getByRole('group', { name: '配置环境' }).getByRole('button', { name: '生产', exact: true }).click()
    check(await sourceButton.isDisabled() && await rows.count() === 1, 'Preview source leaked into production')
    await rows.nth(0).getByLabel('服务绑定操作', { exact: true }).selectOption('set')
    await rows.nth(0).getByLabel('目标 Worker', { exact: true }).selectOption('api-next')
    await view.getByRole('group', { name: '配置环境' }).getByRole('button', { name: '预览', exact: true }).click()
    check(await rows.nth(3).getByLabel('目标 Worker', { exact: true }).inputValue() === 'api-new', 'Switch erased preview service draft')
    check(await view.getByRole('button', { name: '保存预览配置', exact: true }).isDisabled(), 'Name confirmation not required')
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 900 })
      await rows.nth(3).scrollIntoViewIfNeeded()
      const size = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth }))
      check(size.scroll <= width, `Overflow at ${width}`); sizes.push(size)
      if (includeScreenshots) screenshots.push((await view.screenshot()).toString('base64'))
    }
    await view.getByLabel('输入完整项目名称确认保存', { exact: true }).fill(name)
    await view.getByRole('button', { name: '保存预览配置', exact: true }).click()
    await view.getByText('配置已保存，新部署后生效；现有部署未改变。', { exact: true }).waitFor()
    const first = calls[0].body
    check(first.environment === 'preview' && first.variables.length === 0 && !first.resources && first.services.length === 2 && !first.services.some(item => ['OLD', 'EXT', 'PROD'].includes(item.name)), 'Save resubmitted unrelated config')
    check(project.environments.production.services[0].service === 'api-prod', 'Preview save mutated production')
    record.buildSource.receipt.params.services[1].name = 'DO'
    await view.getByRole('button', { name: '重新读取 Pages 配置', exact: true }).click()
    const before = await rows.locator('input').evaluateAll(inputs => inputs.map(input => input.value))
    await sourceButton.click()
    await view.getByText(/服务绑定 DO .*冲突/).waitFor()
    check(JSON.stringify(before) === JSON.stringify(await rows.locator('input').evaluateAll(inputs => inputs.map(input => input.value))), 'Conflict partially overwrote draft')
    check(await view.getByRole('dialog').count() === 1, 'Nested service dialog created')
    const apiIndex = await rows.evaluateAll(rows => rows.findIndex(row => row.querySelector('input').value === 'API'))
    reject = true
    await rows.nth(apiIndex).getByLabel('服务绑定操作', { exact: true }).selectOption('set')
    await rows.nth(apiIndex).getByLabel('目标 Worker', { exact: true }).selectOption('api')
    await view.getByLabel('输入完整项目名称确认保存', { exact: true }).fill(name)
    await view.getByRole('button', { name: '保存预览配置', exact: true }).click()
    await view.getByText('配置暂未更新，草稿已保留；详情见日志。', { exact: true }).waitFor()
    check(await rows.nth(apiIndex).getByLabel('目标 Worker', { exact: true }).inputValue() === 'api', 'Failed save erased draft')
    reject = false; lost = true
    await view.getByLabel('输入完整项目名称确认保存', { exact: true }).fill(name)
    await view.getByRole('button', { name: '保存预览配置', exact: true }).click()
    await view.getByRole('button', { name: '核对并接受当前配置', exact: true }).waitFor()
    check(await view.getByRole('tab', { name: '部署', exact: true }).isDisabled(), 'Unknown service write did not protect deployment')
    const count = calls.filter(item => item.action === 'save').length
    await view.getByRole('button', { name: '重新读取 Pages 配置', exact: true }).click()
    await view.getByRole('button', { name: '核对并接受当前配置', exact: true }).click()
    await view.getByLabel('已核对远端配置，接受当前状态，不重新提交变更', { exact: true }).check()
    await view.getByLabel('输入 Pages 名称确认', { exact: true }).fill(name)
    await view.getByRole('button', { name: '确认当前配置', exact: true }).click()
    await view.getByRole('button', { name: '核对并接受当前配置', exact: true }).waitFor({ state: 'hidden' })
    check(calls.filter(item => item.action === 'save').length === count, 'Read-only recovery replayed write')
    check(errors.length === 0, errors.join('\n'))
    return { explicitSourceDraft: true, targetTokenProvider: 'pages', environmentIsolation: true, readOnlyExtensions: true, atomicConflict: true, minimalSave: true, failurePreservesDraft: true, unknownRecoveryNoReplay: true, calls: calls.map(item => item.action), targetReads: reads.filter(path => path.endsWith('/worker-services')).length, sizes, errors, screenshots }
  } finally { await context.close() }
}
