export default async function sourceDurableObjects(browserPage, { baseURL = 'http://127.0.0.1:19839', includeScreenshots = false } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], checks = [], reads = [], submissions = [], screenshots = [], now = new Date().toISOString()
  const check = (ok, message) => { if (!ok) throw Error(message) }
  const bindings = [{ name: 'ROOM', className: '$Room' }, { name: 'REMOTE', className: 'Room', scriptName: 'rooms' }]
  const namespaces = [{ id: 'a'.repeat(32), class: '$Room', script: 'caller' }, { id: 'b'.repeat(32), class: 'Room', script: 'rooms' }, { id: 'c'.repeat(32), class: 'OldRoom', script: 'caller' }]
  const bundle = { mainModule: 'built.js', modules: [{ name: 'built.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] }
  let scenario = 'success', sequence = 0, result, waiting, release
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  const rows = page.locator('.durable-object-row')
  const rowState = () => rows.evaluateAll(rows => rows.map(row => ({ name: row.querySelector('input').value, action: row.querySelector('[aria-label="DO 绑定操作"]').value, namespaceId: row.querySelector('[aria-label="DO 命名空间"]')?.value })))
  const entry = () => page.getByLabel(/^入口模块/).inputValue()
  async function fits() {
    check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().left >= 0 && node.getBoundingClientRect().right <= innerWidth && node.scrollWidth <= node.clientWidth)), 'Source DO UI overflow')
  }
  await page.route('**/api/**', async route => {
    const request = route.request(), path = await page.evaluate(value => new URL(value).pathname.split('/api/')[1], request.url())
    let value, status = 200
    if (path === 'apps/source-build/status') value = { ready: true, image: 'sha256:' + 'a'.repeat(64), wrangler: '4.171.1' }
    else if (path === 'apps/source-build/import') value = { sourceId: 'a'.repeat(64), roots: ['.'], configs: ['wrangler.jsonc'], files: 2, bytes: 100 }
    else if (path === 'apps/source-build/inspect') value = { params: { sourceId: 'a'.repeat(64), target: 'workers', root: '.', config: 'wrangler.jsonc', environment: '', entry: 'src/index.ts', compatibilityDate: '2026-01-01', durableObjects: bindings }, environments: [], review: [], blocked: [] }
    else if (path === 'apps/source-build/build') {
      const receipt = { buildId: String(++sequence).padStart(24, '0'), params: { sourceId: 'a'.repeat(64), target: 'workers', root: '.', entry: 'built.js', compatibilityDate: '2026-01-01', durableObjects: bindings.map(item => scenario === 'legacy' && item.name === 'REMOTE' ? { ...item, environment: 'legacy' } : item) }, image: 'sha256:' + 'a'.repeat(64), wrangler: '4.171.1', artifactSha256: 'b'.repeat(64), createdAt: now, review: [] }
      result = { receipt, bundle }
      value = { taskId: receipt.buildId, kind: 'apps.source.build', targetId: 'source-build', state: 'succeeded', startedAt: now, result: { artifactReady: true, deployed: false } }; status = 202
    } else if (path.startsWith('apps/source-build/results/')) value = result
    else if (request.method() === 'GET') {
      reads.push(path)
      if (path.endsWith('/worker-durable-objects')) {
        if (scenario === 'pending') { waiting?.(); await new Promise(resolve => { release = resolve }) }
        if (scenario === 'unavailable') { status = 503; value = { error: { code: 'request_failed', message: 'namespace fixture unavailable' } } }
        else value = { items: scenario === 'missing' ? [] : scenario === 'ambiguous' ? [...namespaces, { ...namespaces[0], id: 'd'.repeat(32) }] : namespaces }
      } else if (path.endsWith('/workers/caller/edit')) {
        value = { worker: { name: 'caller', compatibilityDate: '2026-01-01', fingerprint: 'f'.repeat(64), bindings: [{ name: 'KEEP', type: 'durable_object_namespace', namespaceId: 'c'.repeat(32), className: 'OldRoom', scriptName: '', durableObjectEditable: true }, scenario === 'unknown' ? { name: 'ROOM', type: 'future' } : { name: 'ROOM', type: 'durable_object_namespace', namespaceId: 'c'.repeat(32), className: 'OldRoom', scriptName: '', durableObjectEditable: scenario !== 'readonly' }] }, source: 'export default {}', moduleName: 'index.js', versionId: 'version', deploymentId: 'deployment', fingerprint: 'f'.repeat(64), revision: 1, bundle: { ...bundle, mainModule: 'index.js', modules: [{ ...bundle.modules[0], name: 'index.js' }] } }
      } else throw Error(`Unexpected source DO read ${path}`)
    } else if (path === 'apps/accounts/legacy/workers' || path === 'apps/accounts/legacy/workers/caller/update') {
      submissions.push({ path, body: request.postDataJSON(), key: request.headers()['idempotency-key'] })
      value = { taskId: String(++sequence).padStart(24, '0'), kind: 'apps.worker.deploy', state: 'succeeded', startedAt: now, result: { deployed: true } }; status = 202
    } else throw Error(`Unexpected source DO mutation ${path}`)
    try { await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) }) } catch (error) { if (scenario !== 'pending') throw error }
  })
  await page.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }))
  async function mount(mode) {
    await page.evaluate(async mode => {
      document.getElementById('app').__vue_app__?.unmount()
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
      const { default: Create } = await import('/src/components/WorkerCreateDialog.vue')
      const { default: Update } = await import('/src/components/WorkerUpdatePane.vue')
      const { default: Editor } = await import('/src/components/EditorDialog.vue')
      const { default: Toast } = await import('/src/components/ToastHost.vue')
      const { toast } = await import('/src/feedback.ts'); toast.value = undefined
      const state = reactive({ tasks: [], accountId: 'legacy' }); window.__sourceDOState = state
      const changed = task => { if (task) state.tasks = [task, ...state.tasks] }
      createApp({ render: () => [mode === 'create' ? h(Create, { accountId: state.accountId, tasks: state.tasks, onChanged: changed }) : h(Editor, { title: 'Worker 编辑', wide: true }, { default: () => h(Update, { accountId: state.accountId, workerName: 'caller', tasks: state.tasks, onChanged: changed }) }), h(Toast)] }).mount('#app')
    }, mode)
    if (mode === 'create') { await page.getByLabel('Worker 名称', { exact: true }).fill('caller'); await page.getByRole('tab', { name: '多模块产物', exact: true }).click() }
    else await page.getByRole('button', { name: '管理模块文件', exact: true }).click()
  }
  async function build() {
    await page.getByRole('button', { name: '源码构建', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: '源码导入与构建', exact: true })
    await dialog.locator('input[type=file]').evaluate(input => { const data = new DataTransfer(); data.items.add(new File(['fixture'], 'source.zip', { type: 'application/zip' })); input.files = data.files; input.dispatchEvent(new Event('change', { bubbles: true })) })
    await dialog.getByRole('button', { name: '开始独立构建', exact: true }).click()
    const toggle = dialog.getByLabel('同时载入 DO 绑定草稿', { exact: true })
    await toggle.waitFor(); check(!await toggle.isChecked(), 'DO source bindings were implicitly selected')
    await fits()
    return dialog
  }
  async function accept(dialog, explicit = true) {
    if (explicit) await dialog.getByLabel('同时载入 DO 绑定草稿', { exact: true }).check()
    await dialog.getByRole('button', { name: '载入产物与兼容配置', exact: true }).click()
    await dialog.waitFor({ state: 'detached' })
  }
  try {
    await page.goto(`${baseURL}/`)
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      for (const mode of ['create', 'update']) {
        scenario = 'success'; await mount(mode)
        const before = submissions.length, readBefore = reads.length
        await accept(await build(), false)
        check(await rows.count() === (mode === 'create' ? 0 : 2) && reads.length === readBefore, 'Unchecked source changed DO or queried namespaces')
        await accept(await build())
        if (mode === 'update') await page.getByRole('tab', { name: 'Durable Objects', exact: true }).click()
        await page.waitForFunction(() => [...document.querySelectorAll('.durable-object-row [aria-label="DO 命名空间"]')].every(select => !select.disabled))
        const values = await rowState()
        check(values.some(row => row.name === 'ROOM' && row.namespaceId === 'a'.repeat(32) && row.action === 'set') && values.some(row => row.name === 'REMOTE' && row.namespaceId === 'b'.repeat(32)), 'Source DO did not match exact account namespace')
        check(mode !== 'update' || values.some(row => row.name === 'KEEP' && row.action === 'keep'), 'Source DO changed unrelated binding')
        check(submissions.length === before && await page.locator('.toast').count() === 0, 'DO source loading wrote cloud data or produced a toast')
        await fits()
        if (includeScreenshots) screenshots.push({ mode, width, image: (await page.screenshot()).toString('base64') })
        await page.getByLabel(mode === 'create' ? '再次输入名称确认' : '输入完整名称确认立即部署', { exact: true }).fill('caller')
        await page.getByRole('button', { name: mode === 'create' ? '创建并部署' : '更新并部署', exact: true }).click()
        await page.waitForFunction(() => window.__sourceDOState.tasks.some(task => task.kind === 'apps.worker.deploy'))
        const submission = submissions.at(-1), changes = mode === 'create' ? submission.body.bindings : submission.body.durableObjects
        check(submissions.length === before + 1 && submission.key && submission.body.sourceBuildId === result.receipt.buildId && submission.body.bundle.mainModule === 'built.js', 'Explicit source deployment lost receipt/code/idempotency')
        check(changes.length === 2 && changes.some(item => item.name === 'ROOM' && item.namespaceId === 'a'.repeat(32)) && changes.some(item => item.name === 'REMOTE' && item.scriptName === 'rooms') && !submission.body.durableObjectClasses, 'Deployment changed unrelated DO or created classes')
        checks.push({ mode, width, defaultUnchecked: true, exactNamespaces: true, explicitDeployment: true, preserveOtherBindings: true, fits: true })
      }
      for (const failure of ['readonly', 'missing', 'ambiguous', 'legacy', 'unknown', 'unavailable']) {
        scenario = failure; await mount('update')
        const before = JSON.stringify(await rowState()), oldEntry = await entry(), writes = submissions.length
        await accept(await build())
        await page.locator('.toast').waitFor()
        const message = await page.locator('.toast').innerText()
        check(failure === 'readonly' ? message.includes('只读') : failure === 'legacy' ? message.includes('不能忽略环境') : failure === 'unknown' ? message.includes('冲突') : failure === 'unavailable' ? message.includes('请求未完成') : message.includes('唯一命名空间'), `Wrong failure feedback ${failure}: ${message}`)
        check(before === JSON.stringify(await rowState()) && oldEntry === await entry() && submissions.length === writes && await page.getByRole('button', { name: '移除构建来源关联', exact: true }).count() === 0, `Failure partially applied source draft ${failure}`)
        await fits(); checks.push({ mode: failure, width, atomicProtection: true, noWrites: true })
      }
    }
    for (const failure of ['account-change', 'unmount', 'timeout']) {
      scenario = 'pending'; await mount('create')
      const writes = submissions.length, oldEntry = await entry()
      const pending = new Promise(resolve => { waiting = resolve })
      if (failure === 'timeout') await page.clock.install()
      await accept(await build()); await pending
      check(await page.getByLabel('Worker 名称', { exact: true }).isDisabled(), 'Source query did not lock the parent form')
      if (failure === 'account-change') { await page.evaluate(() => { window.__sourceDOState.accountId = 'other' }); release(); await page.getByText('目标账号或 Worker 名称已变化，请重新载入源码草稿', { exact: true }).waitFor() }
      else if (failure === 'timeout') { await page.clock.fastForward(10001); await page.getByText('读取 DO 命名空间超时，原草稿未改变，请稍后重试', { exact: true }).waitFor(); release() }
      else { await page.evaluate(() => document.getElementById('app').__vue_app__.unmount()); release(); await mount('create'); check(await page.locator('.toast').count() === 0, 'Unmounted source query reported stale errors') }
      check(await rows.count() === 0 && oldEntry === await entry() && submissions.length === writes, `Pending query partially applied ${failure}`)
      checks.push({ mode: failure, atomicProtection: true, noWrites: true })
    }
    check(errors.length === 0, JSON.stringify(errors))
    return { checks, namespaceReads: reads.filter(path => path.endsWith('/worker-durable-objects')).length, simulatedSubmissions: submissions.length, cloudWrites: 0, pageErrors: errors, screenshots }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}\n${JSON.stringify(errors)}`) }
  finally { release?.(); await context.close() }
}
