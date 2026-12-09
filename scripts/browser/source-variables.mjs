export default async function sourceVariables(browserPage, { baseURL = 'http://127.0.0.1:19779', includeScreenshots = false } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], checks = [], submissions = [], screenshots = [], reads = [], now = new Date().toISOString()
  const check = (ok, message) => { if (!ok) throw Error(message) }
  const json = '{"number":9007199254740993,"enabled":false}'
  const bundle = { mainModule: 'built.js', modules: [{ name: 'built.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] }
  let sequence = 0, scenario = 'normal', built, project, record
  const variables = (target, environment = '') => [{ name: 'TEXT', type: 'plain_text', value: environment ? 'staging-value' : 'source-value' }, target === 'workers' ? { name: 'CONFIG', type: 'json', value: json } : { name: 'NEW', type: 'plain_text', value: 'new-value' }]
  const params = (target, environment, values = variables(target, environment)) => ({ sourceId: 'a'.repeat(64), target, root: '.', config: 'wrangler.jsonc', environment, command: '', install: false, entry: 'src/index.ts', output: 'dist', compatibilityDate: '2026-01-01', compatibilityFlags: [], variables: values.map(({ name, type }) => ({ name, type, valueSha256: 'd'.repeat(64) })) })
  const receipt = params => ({ buildId: String(++sequence).padStart(24, '0'), params, image: 'sha256:' + 'a'.repeat(64), wrangler: '4.171.1', artifactSha256: 'b'.repeat(64), createdAt: now, review: [] })
  const task = (kind, result) => ({ taskId: String(++sequence).padStart(24, '0'), kind, state: 'succeeded', startedAt: now, result })
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  const rows = mode => page.locator(mode === 'create' ? '.worker-binding-editor' : mode === 'pages' ? '.pages-variable-row' : '.worker-update-binding')
  const rowState = mode => rows(mode).evaluateAll((nodes, mode) => nodes.map(node => ({ name: node.querySelector('input').value, type: node.querySelectorAll('select')[mode === 'update' ? 1 : 0].value, action: mode === 'create' ? 'set' : node.querySelectorAll('select')[mode === 'update' ? 0 : 1].value, value: node.querySelector('textarea')?.value ?? [...node.querySelectorAll('input')].at(1)?.value ?? '' })), mode)
  async function fits() {
    check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().left >= 0 && node.getBoundingClientRect().right <= innerWidth && node.scrollWidth <= node.clientWidth)), 'Variable UI overflow')
  }
  await page.route('**/api/**', async route => {
    const request = route.request(), path = await page.evaluate(value => new URL(value).pathname.split('/api/')[1], request.url())
    let value, status = 200
    if (path === 'apps/source-build/status') value = { ready: true, image: 'sha256:' + 'a'.repeat(64), wrangler: '4.171.1' }
    else if (path === 'apps/source-build/import') value = { sourceId: 'a'.repeat(64), roots: ['.'], configs: ['wrangler.jsonc'], files: 2, bytes: 100 }
    else if (path === 'apps/source-build/inspect') {
      const body = request.postDataJSON()
      value = { params: params(body.target, body.environment), variables: variables(body.target, body.environment), name: 'source-fixture', environments: ['staging'], review: [], blocked: [] }
    } else if (path === 'apps/source-build/build') {
      const body = request.postDataJSON()
      built = { receipt: receipt(params(body.target, body.environment)), bundle, variables: variables(body.target, body.environment) }
      value = { ...task('apps.source.build', { artifactReady: true, deployed: false }), taskId: built.receipt.buildId }; status = 202
    } else if (path.startsWith('apps/source-build/results/')) {
      reads.push(path)
      value = JSON.parse(JSON.stringify(built))
      if (scenario === 'missing') { status = 404; value = { error: { code: 'request_failed', message: '源码构建缓存不存在，请重新构建' } } }
      else if (scenario === 'wrong-source') value.receipt.params.sourceId = 'c'.repeat(64)
      else if (scenario === 'wrong-environment') value.receipt.params.environment = 'other'
    } else if (request.method() === 'GET' && path.endsWith('/workers/caller/edit')) {
      value = { worker: { name: 'caller', fingerprint: 'f'.repeat(64), compatibilityDate: '2026-01-01', bindings: [{ name: 'TEXT', type: scenario === 'secret-conflict' ? 'secret_text' : 'plain_text', text: 'old-value' }, { name: 'CONFIG', type: 'json', sensitive: true, variableEditable: scenario !== 'json-readonly' }, { name: 'SECRET', type: 'secret_text', sensitive: true }] }, source: 'export default {}', moduleName: 'index.js', versionId: 'version', deploymentId: 'deployment', fingerprint: 'f'.repeat(64), revision: 1, bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: bundle.modules[0].content }] } }
    } else if (request.method() === 'GET' && path.endsWith('/pages/site/config')) value = { project, record, cacheMiss: false, stale: false, checkedAt: now }
    else if (request.method() === 'POST' && (path.endsWith('/workers') || path.endsWith('/workers/caller/update'))) {
      const body = request.postDataJSON(); submissions.push({ path, body })
      check(body.sourceBuildId === built.receipt.buildId && body.bundle.mainModule === 'built.js', 'Worker lost source association or code')
      check(body.bindings.some(item => item.name === 'TEXT' && item.value === 'staging-value') && body.bindings.some(item => item.name === 'CONFIG' && item.type === 'json' && item.value === json), 'Worker source values or JSON precision lost')
      check(!body.bindings.some(item => item.name === 'SECRET'), 'Worker overwrote existing Secret')
      if (path.endsWith('/update')) check(body.confirmName === 'caller' && body.revision === 1 && body.fingerprint === 'f'.repeat(64), 'Worker update confirmation lost')
      else check(body.name === 'fixture' && body.confirmName === 'fixture', 'Worker creation confirmation lost')
      value = task('apps.worker.update', { deployed: true }); status = 202
    } else if (request.method() === 'POST' && path.endsWith('/pages/site/config')) {
      const body = request.postDataJSON(); submissions.push({ path, body })
      check(body.environment === 'preview' && body.confirmName === 'site' && body.revision === record.revision && body.fingerprint === project.fingerprint, 'Pages config confirmation lost')
      check(body.variables.length === 2 && body.variables.every(item => ['TEXT', 'NEW'].includes(item.name) && item.type === 'plain_text'), 'Pages changed unrelated variables or Secrets')
      check(!body.services && !body.resources, 'Pages variable save changed other bindings')
      for (const item of body.variables) {
        project.environments.preview.variables = project.environments.preview.variables.filter(row => row.name !== item.name)
        project.environments.preview.variables.push({ ...item, editable: true })
      }
      record.revision++
      value = task('apps.pages.config.save', { configSaved: true, requiresDeployment: true }); status = 202
    } else throw Error(`Unexpected variable API ${request.method()} ${path}`)
    await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) })
  })
  await page.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }))
  async function mount(mode) {
    await page.evaluate(async mode => {
      document.getElementById('app').__vue_app__?.unmount()
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
      const { default: Create } = await import('/src/components/WorkerCreateDialog.vue')
      const { default: Update } = await import('/src/components/WorkerUpdatePane.vue')
      const { default: Pages } = await import('/src/components/PagesConfigPane.vue')
      const { default: Toast } = await import('/src/components/ToastHost.vue')
      const { toast } = await import('/src/feedback.ts'); toast.value = undefined
      const state = reactive({ tasks: [] })
      createApp({ render: () => [h(mode === 'create' ? Create : mode === 'update' ? Update : Pages, { accountId: 'legacy', workerName: 'caller', projectName: 'site', tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks] } }), h(Toast)] }).mount('#app')
    }, mode)
    if (mode === 'create') await page.getByRole('tab', { name: '多模块产物', exact: true }).click()
    if (mode === 'update') await page.getByRole('button', { name: '管理模块文件', exact: true }).click()
    if (mode === 'pages') await page.getByRole('button', { name: '载入源码变量草稿', exact: true }).waitFor()
  }
  async function build(environment = '') {
    await page.getByRole('button', { name: '源码构建', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: '源码导入与构建', exact: true })
    await dialog.locator('input[type=file]').evaluate(input => { const data = new DataTransfer(); data.items.add(new File(['fixture'], 'source.zip', { type: 'application/zip' })); input.files = data.files; input.dispatchEvent(new Event('change', { bubbles: true })) })
    if (environment) await dialog.getByRole('combobox', { name: /^配置环境/ }).selectOption(environment)
    await dialog.getByRole('button', { name: '开始独立构建', exact: true }).click()
    await dialog.getByLabel('同时载入源码变量草稿', { exact: true }).waitFor()
    check(!await dialog.getByLabel('同时载入源码变量草稿', { exact: true }).isChecked(), 'Variables were implicitly selected')
    await fits()
    return dialog
  }
  async function accept(dialog, includeVariables) {
    if (includeVariables) await dialog.getByLabel('同时载入源码变量草稿', { exact: true }).check()
    await dialog.getByRole('button', { name: '载入产物与兼容配置', exact: true }).click()
    await dialog.waitFor({ state: 'detached' })
  }
  function pagesFixture(kind = 'normal') {
    scenario = kind
    const values = kind === 'unsupported-json' ? variables('workers', 'staging') : variables('pages', 'staging')
    built = { receipt: receipt(params('pages', 'staging', values)), variables: values }
    const env = items => ({ variables: items, resources: [], services: [], compatibilityFlags: [], bindingCounts: {}, bindingNames: items.map(item => item.name), wranglerManaged: kind === 'wrangler-managed' })
    const textType = kind === 'secret-conflict' ? 'secret_text' : kind === 'json-readonly' ? 'json' : 'plain_text'
    project = { name: 'site', fingerprint: 'f'.repeat(64), environments: { preview: env([{ name: 'TEXT', type: textType, value: textType === 'plain_text' ? 'old-value' : '', editable: textType !== 'json' }, { name: 'SECRET', type: 'secret_text', editable: true }]), production: env([{ name: 'PRODUCTION', type: 'plain_text', value: 'production-only', editable: true }]) } }
    record = { name: 'site', status: 'ready', revision: 1, buildSource: { environment: 'preview', receipt: built.receipt } }
  }
  try {
    await page.goto(`${baseURL}/`)
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      for (const mode of ['create', 'update']) {
        scenario = 'normal'; await mount(mode)
        const before = await rowState(mode), submitted = submissions.length
        await accept(await build(), false)
        check(JSON.stringify(before) === JSON.stringify(await rowState(mode)), 'Unchecked Worker build changed variables')
        await accept(await build('staging'), true)
        if (mode === 'update') await page.getByRole('tab', { name: '环境变量与 Secret', exact: true }).click()
        const current = await rowState(mode)
        check(current.some(row => row.name === 'TEXT' && row.value === 'staging-value' && row.action === 'set') && current.some(row => row.name === 'CONFIG' && row.value === json && row.type === 'json' && row.action === 'set'), 'Explicit Worker variables were not loaded')
        check(mode !== 'update' || current.some(row => row.name === 'SECRET' && row.action === 'keep' && row.value === ''), 'Worker changed or exposed Secret')
        check(await page.locator('.toast').count() === 0 && submissions.length === submitted, 'Loading Worker draft caused a toast or write')
        if (mode === 'create') {
          await page.getByLabel('Worker 名称', { exact: true }).fill('fixture')
          await page.getByLabel('再次输入名称确认', { exact: true }).fill('fixture')
        } else await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('caller')
        const deploy = page.getByRole('button', { name: mode === 'create' ? '创建并部署' : '更新并部署', exact: true })
        check(await deploy.isEnabled(), 'Valid JSON draft could not be submitted')
        const jsonInput = rows(mode).filter({ has: page.getByLabel('JSON 值', { exact: true }) }).getByLabel('JSON 值', { exact: true })
        await jsonInput.fill('{')
        check(await deploy.isDisabled(), 'Invalid JSON did not disable deployment')
        await page.getByText('变量 CONFIG 的 JSON 无效', { exact: true }).waitFor()
        await jsonInput.fill(json)
        await fits()
        if (includeScreenshots) { await jsonInput.scrollIntoViewIfNeeded(); screenshots.push({ mode, width, image: (await page.screenshot()).toString('base64') }) }
        check(await deploy.isEnabled(), 'Corrected JSON did not permit deployment')
        const response = page.waitForResponse(response => response.request().method() === 'POST' && (mode === 'create' ? response.url().endsWith('/workers') : response.url().endsWith('/workers/caller/update')))
        await page.getByRole('button', { name: mode === 'create' ? '创建并部署' : '更新并部署', exact: true }).click(); await response
        check(submissions.length === submitted + 1, 'Worker draft did not submit once')
        checks.push({ mode, width, defaultUnchecked: true, explicitDraft: true, environmentIsolation: true, jsonPrecision: true, invalidJSONBlocked: true, secretPreserved: true, simulatedSave: true, fits: true })
      }
      for (const kind of ['secret-conflict', 'json-readonly']) {
        scenario = kind; await mount('update')
        const before = JSON.stringify(await rowState('update')), entry = await page.getByRole('combobox', { name: /^入口模块/ }).inputValue(), submitted = submissions.length
        await accept(await build(), true)
        await page.getByText(/类型不同或只读，不能覆盖 Secret 或其他配置/).waitFor()
        check(before === JSON.stringify(await rowState('update')) && entry === await page.getByRole('combobox', { name: /^入口模块/ }).inputValue(), 'Conflict partially applied variables or code')
        check(submissions.length === submitted && await page.getByRole('button', { name: '移除构建来源关联', exact: true }).count() === 0, 'Conflict retained source or wrote remotely')
        checks.push({ mode: kind, width, atomicProtection: true })
      }
      const readBefore = reads.length
      pagesFixture(); await mount('pages')
      const load = page.getByRole('button', { name: '载入源码变量草稿', exact: true }), submitted = submissions.length
      check(await rows('pages').count() === 2 && reads.length === readBefore, 'Pages source values loaded automatically')
      await load.click(); await page.getByText('源码变量草稿已载入，尚未保存。', { exact: true }).waitFor()
      check((await rowState('pages')).some(row => row.name === 'NEW' && row.action === 'set') && submissions.length === submitted && await page.locator('.toast').count() === 0, 'Pages draft was not explicitly loaded without saving')
      await page.getByRole('group', { name: '配置环境' }).getByRole('button', { name: '生产', exact: true }).click()
      check(await load.isDisabled() && (await rowState('pages')).every(row => row.name === 'PRODUCTION' && row.action === 'keep'), 'Pages source crossed production environment')
      await page.getByRole('group', { name: '配置环境' }).getByRole('button', { name: '预览', exact: true }).click()
      check(await rows('pages').count() === 3 && await page.getByText('源码变量草稿已载入，尚未保存。', { exact: true }).count() === 0, 'Environment switch lost draft or retained stale feedback')
      check(await page.getByRole('button', { name: '保存预览配置', exact: true }).isDisabled(), 'Pages save did not require confirmation')
      await fits()
      if (includeScreenshots) screenshots.push({ mode: 'pages', width, image: (await page.screenshot()).toString('base64') })
      await page.getByLabel('输入完整项目名称确认保存', { exact: true }).fill('site')
      await page.getByRole('button', { name: '保存预览配置', exact: true }).click()
      await page.getByText('配置已保存，新部署后生效；现有部署未改变。', { exact: true }).waitFor()
      check(submissions.length === submitted + 1 && project.environments.production.variables.length === 1 && project.environments.production.variables[0].value === 'production-only', 'Pages save changed production')
      checks.push({ mode: 'pages', width, explicitSave: true, matchingEnvironment: true, secretPreserved: true, fits: true })
      for (const kind of ['missing', 'wrong-source', 'wrong-environment', 'secret-conflict', 'json-readonly', 'unsupported-json', 'wrangler-managed']) {
        pagesFixture(kind); await mount('pages')
        const before = JSON.stringify(await rowState('pages')), submitted = submissions.length, readBefore = reads.length
        if (kind === 'wrangler-managed') check(await load.isDisabled(), 'Wrangler-managed Pages allowed plain variable override')
        else {
          await load.click()
          await page.getByText(kind === 'missing' ? '源码构建缓存不存在，请重新构建' : kind.startsWith('wrong-') ? '源码变量与部署来源不一致，请重新构建' : kind === 'unsupported-json' ? 'Pages 配置接口不支持 JSON 变量，未载入任何变量；不会转为普通文本' : /类型不同或只读，不能覆盖 Secret 或其他配置/).waitFor()
        }
        check(before === JSON.stringify(await rowState('pages')) && submissions.length === submitted, 'Pages invalid source partially loaded or saved')
        check(!['unsupported-json', 'wrangler-managed'].includes(kind) || reads.length === readBefore, 'Unsupported Pages source read private cached values')
        checks.push({ mode: 'pages-' + kind, width, atomicProtection: true })
      }
    }
    check(errors.length === 0, JSON.stringify(errors))
    return { checks, simulatedSubmissions: submissions.length, cloudWrites: 0, pageErrors: errors, screenshots }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}\n${JSON.stringify({ checks, errors })}`) }
  finally { await context.close() }
}
