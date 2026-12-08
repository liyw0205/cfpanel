export default async function workerServices(browserPage, { baseURL = 'http://127.0.0.1:19509', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], submitted = [], results = []
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  page.on('console', message => { if (message.type() === 'error' && !message.text().includes('403')) errors.push(message.text()) })
  let seq = 0, denied = false, reads = 0
  try {
    const now = new Date().toISOString()
    const worker = { name: 'caller', hasModules: true, hasAssets: false, compatibilityDate: '2026-01-01', compatibilityFlags: [], scriptSettings: {}, bindings: [
      { name: 'API', type: 'service', service: 'internal-api', entrypoint: 'Api', serviceEditable: true },
      { name: 'LEGACY', type: 'service', service: 'legacy-api', serviceEditable: false },
      { name: 'KEY', type: 'secret_text', sensitive: true },
    ] }
    await page.route('**/api/**', async route => {
      const request = route.request(), path = request.url().split('?')[0]
      let result = {}, status = 200
      if (path.endsWith('/worker-services')) {
        reads++
        if (denied) { status = 403; result = { error: { code: 'cloudflare_api', message: 'fixture service read denied' } } }
        else result = { items: ['internal-api', 'internal-api-next'].map(name => ({ name, provider: 'workers' })) }
      } else if (path.endsWith('/edit')) result = { worker, source: 'export default {}', moduleName: 'index.js', versionId: 'version-current', deploymentId: 'deployment-current', fingerprint: 'f'.repeat(64), revision: 1, bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] } }
      else if (path.includes('/history/')) result = { bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] }, entry: { versionId: 'version-old' }, settings: { compatibility_date: '2026-01-01', bindings: [{ name: 'API', type: 'service', service: 'internal-api-next' }, { name: 'LEGACY', type: 'service', service: 'legacy-api', environment: 'production' }, { name: 'KEY', type: 'secret_text' }] } }
      else if (request.method() === 'POST') {
        submitted.push({ path, body: request.postDataJSON() })
        status = 202; result = { taskId: (++seq).toString(16).padStart(24, '0'), state: 'succeeded', kind: 'apps.worker.update', startedAt: now, finishedAt: now, result: {} }
      }
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
    })
    await page.goto(baseURL)
    async function mount(mode, history = false) {
      await page.evaluate(async ({ mode, history }) => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Create } = await import('/src/components/WorkerCreateDialog.vue')
        const { default: Update } = await import('/src/components/WorkerUpdatePane.vue')
        const { default: Dialog } = await import('/src/components/EditorDialog.vue')
        const state = reactive({ tasks: [], closed: false })
        createApp({ render() {
          const onChanged = task => { if (task) state.tasks = [task, ...state.tasks] }
          const props = { accountId: 'legacy', tasks: state.tasks, onChanged, onClose: () => state.closed = true, onFinished: () => state.closed = true }
          return state.closed ? h('div') : mode === 'create' ? h(Create, props) : h(Dialog, { title: 'Worker 代码与配置', wide: true }, { default: () => h(Update, { ...props, workerName: 'caller', ...(history ? { snapshotId: '1'.repeat(24), restoreConfig: true } : {}) }) })
        } }).mount('#app')
      }, { mode, history })
    }
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      await mount('create')
      await page.getByLabel('Worker 名称', { exact: true }).fill('caller')
      await page.getByLabel('再次输入名称确认', { exact: true }).fill('caller')
      await page.getByLabel('Module JavaScript', { exact: true }).fill('export default {}')
      await page.getByRole('button', { name: '添加服务绑定', exact: true }).click()
      const row = page.locator('.service-binding-row').first()
      await row.getByLabel('服务绑定名称', { exact: true }).fill('API')
      await row.getByLabel('目标 Worker', { exact: true }).selectOption('internal-api')
      await row.getByLabel('命名入口', { exact: true }).fill('Api')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v053-services-create-${width}.png`, fullPage: true })
      await page.getByRole('button', { name: '创建并部署', exact: true }).click()
      await page.getByRole('dialog').waitFor({ state: 'detached' })
      const created = submitted.at(-1).body
      if (created.bindings.length !== 1 || created.bindings[0].service !== 'internal-api' || created.bindings[0].entrypoint !== 'Api' || created.bindings[0].type !== 'service') throw Error('creation lost service metadata')
      await mount('update')
      await page.getByRole('tab', { name: '服务绑定', exact: true }).click()
      const serviceRow = page.locator('.service-binding-row').first(), legacy = page.locator('.service-binding-row').nth(1)
      await legacy.getByLabel('服务绑定操作', { exact: true }).waitFor()
      if (await legacy.getByLabel('服务绑定操作', { exact: true }).isEnabled()) throw Error('legacy environment editable')
      denied = true
      await serviceRow.getByLabel('服务绑定操作', { exact: true }).selectOption('set')
      await page.getByText('目标列表尚未更新', { exact: true }).waitFor()
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('caller')
      if (await page.getByRole('button', { name: '更新并部署', exact: true }).isEnabled()) throw Error('denied target allowed submission')
      denied = false
      await page.getByRole('button', { name: '刷新目标 Worker', exact: true }).click()
      await serviceRow.getByLabel('目标 Worker', { exact: true }).selectOption('internal-api-next')
      await serviceRow.getByLabel('命名入口', { exact: true }).fill('')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v053-services-update-${width}.png`, fullPage: true })
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().right <= innerWidth && node.getBoundingClientRect().left >= 0))
      if (!fits) throw Error('service editor overflow')
      await page.getByRole('button', { name: '更新并部署', exact: true }).click()
      await page.waitForFunction(() => !document.querySelector('.service-binding-row'))
      const updated = submitted.at(-1).body
      if (updated.services.length !== 1 || updated.services[0].service !== 'internal-api-next' || updated.bindings.length || updated.resources.length || updated.source || updated.bundle || updated.services.some(item => item.name === 'LEGACY')) throw Error('service-only update changed other fields')
      await mount('update', true)
      await page.getByRole('tab', { name: '服务绑定', exact: true }).click()
      await page.locator('.service-binding-row').first().getByLabel('目标 Worker', { exact: true }).selectOption('internal-api-next')
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('caller')
      await page.getByRole('button', { name: '更新并部署', exact: true }).click()
      await page.waitForFunction(() => !document.querySelector('.service-binding-row'))
      const history = submitted.at(-1).body
      if (history.services.length !== 1 || history.services[0].name !== 'API' || history.services[0].service !== 'internal-api-next' || history.bindings.length) throw Error('history did not preserve unsupported bindings')
      await mount('update')
      await page.getByRole('tab', { name: '服务绑定', exact: true }).click()
      await page.locator('.service-binding-row').first().getByLabel('服务绑定操作', { exact: true }).selectOption('delete')
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('caller')
      await page.getByRole('button', { name: '更新并部署', exact: true }).click()
      await page.waitForFunction(() => !document.querySelector('.service-binding-row'))
      if (JSON.stringify(submitted.at(-1).body.services) !== JSON.stringify([{ name: 'API', action: 'delete' }])) throw Error('unbind not explicit')
      results.push({ width, fits, create: true, update: true, history: true, unbind: true, deniedRecovery: true })
    }
    if (errors.length) throw Error(errors.join('; '))
    return { results, simulatedSubmissions: submitted.length, targetReads: reads, errors }
  } catch (cause) {
    throw Error(`${cause.message}\n${await page.locator('body').innerText()}\n${JSON.stringify({ errors, reads, submissions: submitted.map(item => item.path) })}`)
  } finally { await context.close() }
}
