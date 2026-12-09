export default async function workerCrons(browserPage, { baseURL = 'http://127.0.0.1:19859', includeScreenshots = false } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const checks = [], errors = [], writes = [], refreshes = [], screenshots = []
  const account = 'a'.repeat(32), fingerprint = 'f'.repeat(64), now = new Date().toISOString(), historyId = 'b'.repeat(24)
  let values, record, cached, editable, mode, failRefresh, sourceCrons, sequence = 0
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  const check = (value, message) => { if (!value) throw Error(message) }
  const task = (kind, state = 'succeeded', result = {}) => ({ taskId: String(++sequence).padStart(24, '0'), kind, state, startedAt: now, result })
  function reset() {
    values = ['0 0 * * MON']; cached = editable = true; mode = ''; failRefresh = false; sourceCrons = ['*/10 * * * *']
    record = { accountId: account, status: 'ready', ownership: 'adopted', revision: 1, fingerprint }
  }
  const buildResult = () => ({ receipt: { buildId: historyId, params: { target: 'workers', entry: 'index.js', cronTriggers: { crons: sourceCrons } }, review: [], artifactSha256: fingerprint }, bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] } })
  await page.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('?')[0].split('/api/')[1]
    let result, status = 200
    if (request.method() === 'GET') {
      if (path.endsWith('/workers/worker')) result = { worker: { name: 'worker', compatibilityDate: '2026-01-01', bindings: [], fingerprint }, record, checkedAt: now }
      else if (path.endsWith('/crons')) result = { items: values.map(cron => ({ cron, editable })), record: { ...record, buildSource: { receipt: { params: { cronTriggers: { crons: sourceCrons } } } } }, checkedAt: now, fingerprint, cacheMiss: !cached, stale: false, editable }
      else if (path.endsWith('/history')) result = { items: [{ id: historyId, purpose: 'cron', hasCronSnapshot: true, createdAt: now, versionId: '', moduleCount: 1 }], limit: 10 }
      else if (path.endsWith(`/history/${historyId}`)) result = { schema: 3, id: historyId, accountId: account, name: 'worker', scriptType: mode === 'classic' ? 'service_worker' : 'modules', entry: { purpose: 'cron', hasCronSnapshot: true, createdAt: now, versionId: '' }, bundle: buildResult().bundle, settings: {}, crons: ['0 0 * * MON'] }
      else if (path === 'apps/source-build/status') result = { ready: true }
      else if (path.endsWith(`/results/${historyId}`)) result = buildResult()
      else throw Error(`unexpected Cron fixture GET ${path}`)
    } else if (path.endsWith('/workers/worker/refresh')) { result = task('apps.worker.refresh'); status = 202 }
    else if (path.endsWith('/crons/refresh')) {
      refreshes.push(request.postDataJSON())
      if (failRefresh) { status = 503; result = { error: { code: 'upstream_error', message: 'fixture refresh unavailable' } } }
      else { cached = true; result = task('apps.worker.crons.refresh'); status = 202 }
    } else if (path.endsWith('/crons/configure')) {
      const body = request.postDataJSON(); writes.push({ path, body })
      check(body.confirmName === 'worker' && body.revision === record.revision && body.fingerprint === fingerprint && Array.isArray(body.crons), 'Cron confirmation/revision/fingerprint missing')
      if (mode === 'denied') result = task('apps.worker.crons.configure', 'failed')
      else if (mode === 'unknown') { record = { ...record, cronIntent: { fingerprint, taskId: historyId } }; result = task('apps.worker.crons.configure', 'partial', { verifyRequired: true }) }
      else { values = body.crons; record = { ...record, revision: record.revision + 1 }; result = task('apps.worker.crons.configure') }
      status = 202
    } else if (path.endsWith('/crons/acknowledge')) {
      const body = request.postDataJSON(); check(body.confirmName === 'worker' && !!record.cronIntent, 'Cron acknowledgement not explicit')
      record = { ...record, cronIntent: undefined, revision: record.revision + 1 }; result = task('apps.worker.crons.acknowledge'); status = 202
    } else throw Error(`unexpected Cron fixture write ${path}`)
    await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
  })
  await page.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }))
  async function mount(source = false) {
    await page.evaluate(async ({ source, historyId }) => {
      document.getElementById('app').__vue_app__?.unmount()
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
      const { default: Worker } = await import('/src/components/WorkerDetailsDialog.vue')
      const { default: Source } = await import('/src/components/SourceBuildDialog.vue')
      const { default: Toast } = await import('/src/components/ToastHost.vue')
      const { dismissToast } = await import('/src/feedback.ts'); dismissToast()
      const state = reactive({ tasks: source ? [{ taskId: historyId, kind: 'apps.source.build', state: 'succeeded', startedAt: new Date().toISOString(), result: { artifactReady: true, sourceBuild: { params: { target: 'workers' } } } }] : [] })
      createApp({ render: () => [source ? h(Source, { target: 'workers', tasks: state.tasks }) : h(Worker, { accountId: 'legacy', workerName: 'worker', tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks] } }), h(Toast)] }).mount('#app')
    }, { source, historyId })
    if (!source) await page.waitForFunction(() => ![...document.querySelectorAll('[role=tab]')].find(node => node.textContent === 'Cron')?.disabled)
  }
  async function openCron() {
    const tab = page.getByRole('tab', { name: 'Cron', exact: true })
    if (await tab.getAttribute('aria-selected') !== 'true') await tab.click()
    await page.waitForFunction(() => !document.querySelector('[aria-label="刷新 Cron"]')?.disabled)
  }
  async function confirm() { await page.getByLabel('输入 Worker 名称确认', { exact: true }).fill('worker') }
  async function idle() { await page.waitForFunction(() => !document.querySelector('[aria-label="刷新 Cron"]')?.disabled) }
  async function fits() {
    check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && document.querySelectorAll('dialog[open]').length === 1 && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().left >= 0 && node.getBoundingClientRect().right <= innerWidth && node.scrollWidth <= node.clientWidth)), 'Cron dialog overflow or nested windows')
  }
  try {
    await page.goto(`${baseURL}/`)
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 }); reset()
      const initialRefreshes = refreshes.length
      await mount(); await openCron()
      check(refreshes.length === initialRefreshes, 'fresh Cron cache caused an automatic refresh')
      await page.getByRole('button', { name: '添加', exact: true }).click()
      await page.getByLabel('Cron 2', { exact: true }).fill('*/5 * * * *')
      check(!await page.getByRole('button', { name: '保存 Cron', exact: true }).isEnabled(), 'Cron draft bypassed name confirmation')
      check(!await page.getByRole('tab', { name: '配置', exact: true }).isEnabled(), 'Cron draft did not lock parent')
      await confirm(); await fits()
      if (includeScreenshots) screenshots.push({ width, image: (await page.screenshot()).toString('base64') })
      mode = 'denied'; await page.getByRole('button', { name: '保存 Cron', exact: true }).click()
      await page.waitForFunction(() => !document.querySelector('.worker-crons button.primary')?.disabled)
      check(await page.getByLabel('Cron 2', { exact: true }).inputValue() === '*/5 * * * *', 'denied Cron draft cleared')
      mode = ''; await page.getByRole('button', { name: '保存 Cron', exact: true }).click(); await idle()
      check(values.length === 2, 'Cron create did not apply confirmed full list')
      await page.getByRole('button', { name: '删除 */5 * * * *', exact: true }).click(); await confirm()
      await page.getByRole('button', { name: '确认删除', exact: true }).click(); await idle()
      check(values.length === 1 && values[0] === '0 0 * * MON', 'Cron removal lost remaining entries')
      await page.getByRole('button', { name: '清空', exact: true }).click(); await confirm()
      await page.getByRole('button', { name: '确认清空', exact: true }).click(); await idle()
      check(values.length === 0, 'Cron empty array was not submitted')
      const beforeSource = writes.length
      await page.getByRole('button', { name: '载入源码 Cron 草稿', exact: true }).click()
      check(await page.getByLabel('Cron 1', { exact: true }).inputValue() === '*/10 * * * *' && writes.length === beforeSource, 'source draft auto-applied or disappeared')
      await confirm(); mode = 'unknown'; await page.getByRole('button', { name: '保存 Cron', exact: true }).click(); await idle()
      check(!await page.getByRole('button', { name: '添加', exact: true }).isEnabled() && !await page.getByRole('tab', { name: '代码与配置', exact: true }).isEnabled(), 'unknown Cron allowed conflicting edits')
      await page.getByRole('tab', { name: '配置', exact: true }).click()
      check(!await page.getByRole('button', { name: '解除本机管理', exact: true }).isEnabled(), 'unknown Cron bypassed forget guard')
      await openCron()
      check(writes.length === beforeSource + 1, 'unknown Cron was replayed by reopening')
      await page.getByRole('button', { name: '核对并接受当前状态', exact: true }).click(); await confirm()
      await page.getByRole('button', { name: '确认当前状态', exact: true }).click(); await idle()
      check(!record.cronIntent && values.length === 0 && writes.length === beforeSource + 1, 'acknowledgement wrote or claimed the target list')
      mode = 'classic'; await page.getByRole('tab', { name: '历史', exact: true }).click()
      await page.getByRole('button', { name: '查看 Cron 修改前快照', exact: true }).click()
      check(await page.getByRole('button', { name: '载入历史代码草稿', exact: true }).count() === 0, 'Cron history treated as ordinary version code')
      await page.getByRole('button', { name: '载入历史 Cron 草稿', exact: true }).click()
      await page.getByLabel('Cron 1', { exact: true }).waitFor()
      check(await page.getByLabel('Cron 1', { exact: true }).inputValue() === '0 0 * * MON' && !await page.getByRole('button', { name: '保存 Cron', exact: true }).isEnabled(), 'classic history skipped draft/confirmation')
      await page.getByRole('button', { name: '取消 Cron 草稿', exact: true }).click(); await idle()
      failRefresh = true
      await page.getByRole('button', { name: '刷新 Cron', exact: true }).click(); await idle()
      check(await page.locator('.toast').count() === 0 && !await page.getByText('fixture refresh unavailable', { exact: false }).count(), 'ordinary refresh error created persistent toast/error')
      failRefresh = false; editable = false
      await page.getByRole('button', { name: '刷新 Cron', exact: true }).click(); await idle()
      check(!await page.getByRole('button', { name: '添加', exact: true }).isEnabled(), 'unknown remote fields became writable')
      reset(); cached = false; await mount(); await openCron()
      check(refreshes.at(-1).automatic === true, 'cold Cron cache was not automatically loaded')
      await fits()
      reset(); sourceCrons = []; await mount(true)
      await page.getByRole('combobox').selectOption(historyId)
      await page.getByText('明确清空全部 Cron', { exact: true }).waitFor()
      check(await page.getByText('未应用于云端，仅保留来源草稿；代码部署不会修改 Cron。', { exact: true }).count() === 1, 'build preview implied automatic Cron deployment')
      await fits()
      checks.push({ width, freshCache: true, createDeleteClear: true, failureDraftPreserved: true, explicitSource: true, unknownNeverReplayed: true, parentPendingGuard: true, classicHistory: true, refreshSilent: true, unknownFieldsReadOnly: true, automaticColdLoad: true, sourceEmptyPreview: true, fits: true })
    }
    check(!errors.length, JSON.stringify(errors))
    return { checks, simulatedWrites: writes.length, cloudWrites: 0, errors, screenshots }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}\n${JSON.stringify({ writes, errors })}`) }
  finally { await context.close() }
}
