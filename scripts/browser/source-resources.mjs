export default async function sourceResources(browserPage, { baseURL = 'http://127.0.0.1:19759', includeScreenshots = false } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], checks = [], reads = [], submissions = [], screenshots = [], now = new Date().toISOString()
  const check = (ok, message) => { if (!ok) throw Error(message) }
  const resources = [{ name: 'CACHE', type: 'kv_namespace', resource: 'b'.repeat(32) }, { name: 'DB', type: 'd1', resource: '11111111-2222-4333-8444-555555555555' }, { name: 'FILES', type: 'r2_bucket', resource: 'source-files', jurisdiction: 'eu' }]
  const params = target => ({ sourceId: 'a'.repeat(64), target, root: '.', config: 'wrangler.jsonc', environment: '', command: '', install: false, entry: 'src/index.ts', output: 'dist', compatibilityDate: '2026-01-01', compatibilityFlags: [], resources })
  const bundle = { mainModule: 'built.js', modules: [{ name: 'built.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] }
  let target = 'workers', readonly = false, sequence = 0, buildResult, project, record
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  const rows = page.locator('.resource-binding-row')
  const rowState = () => rows.evaluateAll(rows => rows.map(row => ({ name: row.querySelector('input').value, action: row.querySelector('[aria-label="操作"]').value, resource: row.querySelector('[aria-label="选择资源"]')?.value })))
  async function fits() {
    check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().left >= 0 && node.getBoundingClientRect().right <= innerWidth && node.scrollWidth <= node.clientWidth)), 'Source resource UI overflow')
  }
  await page.route('**/api/**', async route => {
    const request = route.request(), url = await page.evaluate(value => { const url = new URL(value); return { path: url.pathname.split('/api/')[1], type: url.searchParams.get('type'), jurisdiction: url.searchParams.get('jurisdiction') || '', provider: url.searchParams.get('provider') } }, request.url()), path = url.path
    let value, status = 200
    if (path === 'apps/source-build/status') value = { ready: true, image: 'sha256:' + 'a'.repeat(64), wrangler: '4.171.1' }
    else if (path === 'apps/source-build/import') value = { sourceId: 'a'.repeat(64), roots: ['.'], configs: ['wrangler.jsonc'], files: 2, bytes: 100 }
    else if (path === 'apps/source-build/inspect') value = { params: params(target), name: 'source-fixture', environments: [], review: [], blocked: [] }
    else if (path === 'apps/source-build/build') {
      const receipt = { buildId: String(++sequence).padStart(24, '0'), params: params(target), image: 'sha256:' + 'a'.repeat(64), wrangler: '4.171.1', artifactSha256: 'b'.repeat(64), createdAt: now, review: [] }
      buildResult = { receipt, bundle }
      value = { taskId: receipt.buildId, kind: 'apps.source.build', targetId: 'source-build', state: 'succeeded', startedAt: now, result: { artifactReady: true, deployed: false } }; status = 202
    } else if (path.startsWith('apps/source-build/results/')) value = buildResult
    else if (request.method() === 'GET') {
      reads.push(url)
      if (path.endsWith('/resources')) {
        const { type, jurisdiction } = url
        value = { items: resources.filter(item => item.type === type && (item.jurisdiction || '') === jurisdiction).map(item => ({ id: item.resource, type, jurisdiction, name: item.name })) }
      } else if (path.endsWith('/workers/caller/edit')) {
        value = { worker: { name: 'caller', fingerprint: 'f'.repeat(64), compatibilityDate: '2026-01-01', bindings: [{ name: 'KEEP', type: 'kv_namespace', resource: 'c'.repeat(32), resourceEditable: true }, { name: 'CACHE', type: 'kv_namespace', resource: 'c'.repeat(32), resourceEditable: !readonly }] }, source: 'export default {}', moduleName: 'index.js', versionId: 'version', deploymentId: 'deployment', fingerprint: 'f'.repeat(64), revision: 1, bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: bundle.modules[0].content }] } }
      } else if (path.endsWith('/config')) value = { project, record, cacheMiss: false, stale: false, checkedAt: now }
      else throw Error(`Unexpected source resource read ${path}`)
    } else if (path.endsWith('/pages/site/config')) {
      const body = request.postDataJSON(); submissions.push(body)
      check(body.environment === 'preview' && body.confirmName === 'site' && body.revision === record.revision && body.fingerprint === project.fingerprint, 'Pages config confirmation missing')
      for (const change of body.resources || []) {
        project.environments.preview.resources = project.environments.preview.resources.filter(item => item.name !== change.name)
        if (change.action === 'set') project.environments.preview.resources.push({ ...change, resourceEditable: true })
      }
      record.revision++
      value = { taskId: String(++sequence).padStart(24, '0'), kind: 'apps.pages.config.save', state: 'succeeded', startedAt: now, result: { configSaved: true, requiresDeployment: true } }; status = 202
    } else throw Error(`Unexpected source resource mutation ${path}`)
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
      const changed = task => { if (task) state.tasks = [task, ...state.tasks] }
      createApp({ render: () => [h(mode === 'create' ? Create : mode === 'update' ? Update : Pages, { accountId: 'legacy', workerName: 'caller', projectName: 'site', tasks: state.tasks, onChanged: changed }), h(Toast)] }).mount('#app')
    }, mode)
    if (mode === 'create') await page.getByRole('tab', { name: '多模块产物', exact: true }).click()
    if (mode === 'update') await page.getByRole('button', { name: '管理模块文件', exact: true }).click()
  }
  async function build() {
    await page.getByRole('button', { name: '源码构建', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: '源码导入与构建', exact: true })
    await dialog.locator('input[type=file]').evaluate(input => { const data = new DataTransfer(); data.items.add(new File(['fixture'], 'source.zip', { type: 'application/zip' })); input.files = data.files; input.dispatchEvent(new Event('change', { bubbles: true })) })
    await dialog.getByRole('button', { name: '开始独立构建', exact: true }).click()
    await dialog.getByLabel('同时载入资源绑定草稿', { exact: true }).waitFor()
    check(!await dialog.getByLabel('同时载入资源绑定草稿', { exact: true }).isChecked(), 'Resources were implicitly selected')
    await fits()
    return dialog
  }
  function pagesFixture() {
    const env = items => ({ variables: [{ name: 'MODE', type: 'plain_text', value: 'keep', editable: true }], services: [], resources: items, compatibilityFlags: [], bindingCounts: {}, bindingNames: ['MODE', ...items.map(item => item.name)], wranglerManaged: false })
    project = { name: 'site', fingerprint: 'f'.repeat(64), environments: { preview: env([{ name: 'KEEP', type: 'kv_namespace', resource: 'c'.repeat(32), resourceEditable: true }]), production: env([]) } }
    record = { name: 'site', status: 'ready', revision: 1, buildSource: { environment: 'preview', receipt: { params: params('pages'), review: [] } } }
  }
  try {
    await page.goto(`${baseURL}/`)
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 }); target = 'workers'; readonly = false
      const workerSubmittedBefore = submissions.length
      for (const mode of ['create', 'update']) {
        await mount(mode)
        let dialog = await build()
        await dialog.getByRole('button', { name: '载入产物与兼容配置', exact: true }).click()
        await dialog.waitFor({ state: 'detached' })
        check(await rows.count() === (mode === 'create' ? 0 : 2), 'Unchecked build changed resource bindings')
        dialog = await build()
        await dialog.getByLabel('同时载入资源绑定草稿', { exact: true }).check()
        await dialog.getByRole('button', { name: '载入产物与兼容配置', exact: true }).click()
        await dialog.waitFor({ state: 'detached' })
        if (mode === 'update') await page.getByRole('tab', { name: '资源绑定', exact: true }).click()
        check(await rows.count() === (mode === 'create' ? 3 : 4), 'Explicit resource draft was not merged')
        await page.waitForFunction(() => [...document.querySelectorAll('.resource-binding-row [aria-label="选择资源"]')].every(select => !select.disabled))
        const values = await rowState()
        check(resources.every(item => values.some(row => row.name === item.name && row.resource === item.resource && row.action === 'set')), 'Source resource ID lost')
        check(mode !== 'update' || values.some(row => row.name === 'KEEP' && row.action === 'keep'), 'Unrelated live binding changed')
        check(await page.getByLabel('R2 管辖区域', { exact: true }).inputValue() === 'eu', 'R2 jurisdiction lost')
        check(await page.locator('.toast').count() === 0 && submissions.length === workerSubmittedBefore, 'Loading a Worker draft caused toast or cloud writes')
        await fits()
        if (includeScreenshots) screenshots.push({ mode, width, image: (await page.screenshot()).toString('base64') })
        checks.push({ mode, width, explicitDraft: true, defaultUnchecked: true, preserveOtherBindings: true, fits: true })
      }
      readonly = true; await mount('update')
      const before = JSON.stringify(await rowState()), oldEntry = await page.getByLabel(/^入口模块/).inputValue()
      const conflict = await build()
      await conflict.getByLabel('同时载入资源绑定草稿', { exact: true }).check()
      await conflict.getByRole('button', { name: '载入产物与兼容配置', exact: true }).click()
      await conflict.waitFor({ state: 'detached' })
      await page.getByText('资源绑定 CACHE 类型不同或只读，不能载入源码配置', { exact: true }).waitFor()
      check(before === JSON.stringify(await rowState()) && oldEntry === await page.getByLabel(/^入口模块/).inputValue(), 'Resource conflict partially applied code or bindings')
      check(await page.getByRole('button', { name: '移除构建来源关联', exact: true }).count() === 0, 'Failed resource merge retained source receipt')
      checks.push({ mode: 'update-conflict', width, atomicProtection: true })
      target = 'pages'; pagesFixture(); await mount('pages')
      const load = page.getByRole('button', { name: '载入源码资源草稿', exact: true })
      await load.waitFor()
      const submittedBefore = submissions.length
      check(await rows.count() === 1, 'Pages source resources automatically applied')
      await load.click()
      await page.getByText('源码资源草稿已载入，尚未保存。', { exact: true }).waitFor()
      await page.waitForFunction(() => [...document.querySelectorAll('.resource-binding-row [aria-label="选择资源"]')].every(select => !select.disabled))
      check(await rows.count() === 4 && submissions.length === submittedBefore && await page.locator('.toast').count() === 0, 'Pages draft auto-saved or produced toast')
      await page.getByRole('group', { name: '配置环境' }).getByRole('button', { name: '生产', exact: true }).click()
      check(await load.isDisabled() && await rows.count() === 0, 'Preview source crossed environment')
      await page.getByRole('group', { name: '配置环境' }).getByRole('button', { name: '预览', exact: true }).click()
      check(await rows.count() === 4 && await page.getByText('源码资源草稿已载入，尚未保存。', { exact: true }).count() === 0, 'Environment switch lost draft or retained old feedback')
      check(await page.getByRole('button', { name: '保存预览配置', exact: true }).isDisabled(), 'Pages save did not require confirmation')
      await fits()
      if (includeScreenshots) screenshots.push({ mode: 'pages', width, image: (await page.screenshot()).toString('base64') })
      await page.getByLabel('输入完整项目名称确认保存', { exact: true }).fill('site')
      await page.getByRole('button', { name: '保存预览配置', exact: true }).click()
      await page.getByText('配置已保存，新部署后生效；现有部署未改变。', { exact: true }).waitFor()
      check(submissions.at(-1).resources.length === 3 && submissions.at(-1).variables.length === 0 && !submissions.at(-1).services && project.environments.production.resources.length === 0, 'Pages save changed unrelated environment or bindings')
      check(reads.some(item => item.type === 'r2_bucket' && item.jurisdiction === 'eu' && item.provider === 'pages'), 'Pages resource lookup used wrong provider or jurisdiction')
      record.buildSource.receipt.params.resources = [{ ...resources[0], name: 'MODE' }, resources[1]]
      await mount('pages'); await load.waitFor()
      const previous = JSON.stringify(await rowState()); await load.click()
      await page.getByText('资源绑定 MODE 与其他绑定冲突', { exact: true }).waitFor()
      check(previous === JSON.stringify(await rowState()) && submissions.length === submittedBefore + 1, 'Pages conflict partially applied or saved')
      project.environments.preview.wranglerManaged = true; await mount('pages'); await load.waitFor()
      check(await load.isDisabled(), 'Wrangler-managed Pages environment permitted source override')
      checks.push({ mode: 'pages', width, explicitSave: true, matchingEnvironment: true, atomicConflict: true, wranglerManagedProtection: true, fits: true })
    }
    check(errors.length === 0, JSON.stringify(errors))
    return { checks, simulatedSubmissions: submissions.length, cloudWrites: 0, pageErrors: errors, screenshots }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}\n${JSON.stringify(errors)}`) }
  finally { await context.close() }
}
