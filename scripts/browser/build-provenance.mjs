export default async function buildProvenance(browserPage, { baseURL = 'http://127.0.0.1:19269', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], checks = [], fixture = { target: 'workers', request: null, seq: 0 }
  page.setDefaultTimeout(8000)
  page.on('pageerror', error => errors.push(error.message))
  const now = new Date().toISOString(), buildId = 'b'.repeat(24), fingerprint = 'f'.repeat(64)
  const bundle = { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] }, artifact = { files: [{ name: 'index.html', content: 'PGgxPmJ1aWx0PC9oMT4=' }] }
  const assets = { artifact, binding: 'ASSETS', config: { html_handling: 'none', not_found_handling: 'none', run_worker_first: true } }
  const receipt = target => ({ buildId, params: { sourceId: 'a'.repeat(64), target, root: '.', config: 'wrangler.toml', environment: '', command: 'npm run build', install: true, entry: 'src/index.ts', output: 'dist', compatibilityDate: '2026-01-01', compatibilityFlags: [], ...(target === 'workers' ? { assets: { directory: 'public', binding: assets.binding, config: assets.config } } : {}) }, image: 'sha256:' + 'a'.repeat(64), wrangler: '4.171.1', artifactSha256: 'c'.repeat(64), createdAt: now, review: [], origin: { type: 'github', repository: 'fixture/repo', ref: 'main', commit: 'd'.repeat(40) } })
  const record = target => ({ profileId: 'legacy', accountId: 'a'.repeat(32), provider: target, name: 'fixture', ownership: 'adopted', status: 'ready', revision: 1, fingerprint, createdAt: now, updatedAt: now, buildSource: { receipt: receipt(target), taskId: 'e'.repeat(24), environment: 'production', branch: target === 'pages' ? 'main' : undefined, recordedAt: now }, ...(target === 'pages' ? { pages: { kind: 'adopt', projectId: 'project-fixture', productionBranch: 'main' } } : {}) })
  const project = { id: 'project-fixture', name: 'fixture', productionBranch: 'main', fingerprint, domains: [], source: 'direct_upload', functionsKnown: true, hasFunctions: false, environments: { production: { variables: [], bindingCounts: {} }, preview: { variables: [], bindingCounts: {} } } }
  try {
    await page.route('**/api/**', async route => {
      const request = route.request(), endpoint = request.url().split('/api/')[1].split('?')[0]
      let result = {}
      if (endpoint === 'auth/state') result = { setupRequired: true }
      else if (endpoint === 'apps/source-build/status') result = { ready: true, message: '独立构建执行器已就绪' }
      else if (endpoint.startsWith('apps/source-build/results/')) result = { receipt: receipt(fixture.target), ...(fixture.target === 'workers' ? { bundle, assets } : { artifact }) }
      else if (endpoint.endsWith('/resources/intents') || endpoint.endsWith('/resources')) result = { items: [] }
      else if (endpoint.endsWith('/edit')) result = { source: 'export default {fetch(){}}', moduleName: 'index.js', fingerprint, revision: 1, worker: { name: 'fixture', compatibilityDate: '2026-01-01', compatibilityFlags: [], bindings: [] } }
      else if (request.method() === 'GET' && endpoint.endsWith('/pages/fixture')) result = { project, record: record('pages'), checkedAt: now, stale: false, cacheMiss: false }
      else if (request.method() === 'GET' && endpoint.endsWith('/workers/fixture')) result = { worker: { name: 'fixture', fingerprint, bindings: [], compatibilityDate: '2026-01-01', compatibilityFlags: [], scriptType: 'modules', readable: true, editable: true }, record: record('workers'), checkedAt: now, stale: false, cacheMiss: false }
      else if (request.method() !== 'GET') {
        fixture.request = request.postDataJSON()
        result = { taskId: (++fixture.seq).toString(16).padStart(24, '0'), kind: endpoint.endsWith('/deploy') ? 'apps.pages.deploy' : endpoint.endsWith('/update') ? 'apps.worker.update' : 'apps.worker.create', state: 'succeeded', targetId: 'account:legacy', startedAt: now, result: { name: 'fixture' } }
      }
      await route.fulfill({ status: request.method() === 'POST' ? 202 : 200, contentType: 'application/json', body: JSON.stringify(result) })
    })
    await page.goto(baseURL)
    async function mount(mode) {
      fixture.target = mode.startsWith('pages') ? 'pages' : 'workers'; fixture.request = null
      await page.evaluate(async ({ mode, receipt, now }) => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
        const paths = { create: '/src/components/WorkerCreateDialog.vue', update: '/src/components/WorkerUpdatePane.vue', details: '/src/components/WorkerDetailsDialog.vue', pages: '/src/components/PagesDetailsDialog.vue' }
        const { default: Component } = await import(paths[mode])
        const state = reactive({ tasks: [{ taskId: receipt.buildId, kind: 'apps.source.build', state: 'succeeded', startedAt: now, result: { sourceBuild: receipt, artifactReady: true } }] })
        window.fixtureProvenance = state
        createApp({ render: () => h(Component, { accountId: 'legacy', workerName: 'fixture', projectName: 'fixture', tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks] } }) }).mount('#app')
      }, { mode, receipt: receipt(fixture.target), now })
    }
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      for (const mode of ['create', 'update', 'pages']) {
        await mount(mode)
        if (mode === 'create') { await page.getByRole('tab', { name: '多模块产物', exact: true }).click(); await page.getByLabel('Worker 名称', { exact: true }).fill('fixture'); await page.getByLabel('再次输入名称确认', { exact: true }).fill('fixture') }
        else if (mode === 'update') await page.getByRole('button', { name: '管理模块文件', exact: true }).click()
        else await page.getByRole('tab', { name: '部署', exact: true }).click()
        await page.getByRole('button', { name: '源码构建', exact: true }).click()
        const dialog = page.getByRole('dialog', { name: '源码导入与构建', exact: true })
        await dialog.getByRole('combobox', { name: /^最近构建/ }).selectOption(buildId)
        await dialog.getByRole('button', { name: fixture.target === 'workers' ? '载入代码、静态资源与兼容配置' : '载入产物', exact: true }).click()
        await dialog.waitFor({ state: 'detached' })
        await page.getByRole('button', { name: '移除构建来源关联', exact: true }).waitFor()
        if (mode === 'update') await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('fixture')
        if (mode === 'pages') { await page.getByRole('button', { name: '生产', exact: true }).click(); await page.getByLabel('输入完整名称确认部署', { exact: true }).fill('fixture') }
        await page.getByRole('button', { name: { create: '创建并部署', update: '更新并部署', pages: '部署到生产' }[mode], exact: true }).click()
        if (fixture.request?.sourceBuildId !== buildId) throw Error(`${mode} deployment omitted source build ID`)
        if (fixture.target === 'workers' && JSON.stringify(fixture.request.assets) !== JSON.stringify(assets)) throw Error(`${mode} deployment omitted complete build assets`)
        checks.push({ mode, width, sourceBuildId: true })
      }
      for (const mode of ['details', 'pages']) {
        await mount(mode)
        await page.getByText('最近源码部署尝试', { exact: true }).click()
        await page.getByText(/不代表当前线上版本/).waitFor()
        if (await page.getByRole('link', { name: 'd'.repeat(40), exact: true }).getAttribute('href') !== 'https://github.com/fixture/repo/commit/' + 'd'.repeat(40)) throw Error('commit link not pinned')
        if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v042-provenance-${mode}-${width}.png`, fullPage: true })
        if (!await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)) throw Error('provenance overflow')
        checks.push({ mode, width, persistentSource: true })
      }
      await mount('update')
      await page.getByRole('button', { name: '管理模块文件', exact: true }).click()
      await page.getByRole('button', { name: '源码构建', exact: true }).click()
      const workerDialog = page.getByRole('dialog', { name: '源码导入与构建', exact: true })
      await workerDialog.getByRole('combobox', { name: /^最近构建/ }).selectOption(buildId)
      await workerDialog.getByRole('button', { name: '载入代码、静态资源与兼容配置', exact: true }).click()
      await workerDialog.waitFor({ state: 'detached' })
      await page.getByRole('button', { name: '移除构建来源关联', exact: true }).waitFor()
      await page.getByRole('tab', { name: '静态资源', exact: true }).click()
      await page.getByLabel('优先运行 Worker', { exact: true }).uncheck()
      if (await page.getByRole('button', { name: '移除构建来源关联', exact: true }).count()) throw Error('manual update assets retained stale build association')
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('fixture')
      await page.getByRole('button', { name: '更新并部署', exact: true }).click()
      if (fixture.request?.sourceBuildId || !fixture.request?.bundle || fixture.request?.assets?.config.run_worker_first !== false) throw Error('manual asset update used stale provenance or lost code')
      checks.push({ mode: 'update-manual-assets', width, clearsSourceBuild: true })
      await mount('pages')
      await page.getByRole('tab', { name: '部署', exact: true }).click()
      await page.getByRole('button', { name: '源码构建', exact: true }).click()
      const dialog = page.getByRole('dialog', { name: '源码导入与构建', exact: true })
      await dialog.getByRole('combobox', { name: /^最近构建/ }).selectOption(buildId)
      await dialog.getByRole('button', { name: '载入产物', exact: true }).click()
      await dialog.waitFor({ state: 'detached' })
      await page.getByRole('button', { name: '清空产物', exact: true }).click()
      if (await page.getByRole('button', { name: '移除构建来源关联', exact: true }).count()) throw Error('manual Pages upload retained old association')
    }
    if (errors.length) throw Error(JSON.stringify(errors))
    return { checks, pagesManualClear: true, pageErrors: errors }
  } finally { await context.close() }
}
