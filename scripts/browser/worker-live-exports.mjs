export default async function workerLiveExports(browserPage, { baseURL = 'http://127.0.0.1:19599', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], submissions = [], results = []
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  let outcome = 'rejected', seq = 0
  const longClass = 'Room' + 'x'.repeat(124)
  try {
    await page.route('**/api/**', async route => {
      const request = route.request(), path = request.url().split('?')[0]
      let status = 200, result = {}
      if (path.endsWith('/edit')) result = {
        worker: { name: 'rooms', hasModules: true, hasAssets: false, compatibilityDate: '2026-01-01', compatibilityFlags: [], scriptSettings: {}, bindings: [] },
        source: 'export default {}', moduleName: 'index.js', versionId: 'v1', deploymentId: 'd1', fingerprint: 'f'.repeat(64), revision: 1,
        bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] },
        liveExports: { [longClass]: { type: 'durable-object', storage: 'sqlite' }, OldRoom: { type: 'durable-object', state: 'created', storage: 'legacy-kv' }, default: { type: 'worker', cache: { enabled: false } } },
      }
      else if (path.endsWith('/update')) {
        submissions.push({ body: request.postDataJSON(), key: request.headers()['idempotency-key'] })
        if (outcome === 'rejected') { status = 409; result = { error: { code: 'worker_update_changed', message: 'fixture namespace changed' } } }
        else { status = 202; result = { taskId: (++seq).toString(16).padStart(24, '0'), kind: 'apps.worker.update', state: outcome, result: outcome === 'partial' ? { verifyRequired: true } : { liveExportsPreserved: true } } }
      }
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
    })
    await page.goto(baseURL)
    async function mount() {
      await page.evaluate(async () => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Update } = await import('/src/components/WorkerUpdatePane.vue')
        const { default: Dialog } = await import('/src/components/EditorDialog.vue')
        const state = reactive({ tasks: [], closed: false })
        createApp({ render() {
          return state.closed ? h('div') : h(Dialog, { title: 'Worker 代码与配置', wide: true }, { default: () => h(Update, { accountId: 'legacy', workerName: 'rooms', tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks] }, onFinished: () => state.closed = true }) })
        } }).mount('#app')
      })
      await page.getByRole('tab', { name: 'Durable Objects', exact: true }).click()
      await page.getByText(longClass, { exact: true }).waitFor()
    }
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      await mount()
      const exports = page.locator('.worker-live-exports')
      if (!(await exports.innerText()).includes('SQLite') || !(await exports.innerText()).includes('Legacy KV') || !(await exports.innerText()).includes('缓存关闭')) throw Error('live declarations missing')
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().right <= innerWidth && node.getBoundingClientRect().left >= 0))
      if (!fits) throw Error('live exports editor overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v057-live-exports-${width}.png`, fullPage: true })
      await page.getByRole('tab', { name: '代码', exact: true }).click()
      const source = page.locator('.worker-source')
      await source.fill('export default { fetch() { return new Response("new") } }')
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('rooms')
      const submit = page.getByRole('button', { name: '更新并部署', exact: true })
      outcome = 'rejected'
      await submit.click()
      await page.getByRole('alert').waitFor()
      if (!(await source.inputValue()).includes('new')) throw Error('preflight rejection erased code draft')
      const first = submissions.at(-1)
      outcome = 'succeeded'
      await submit.click()
      await page.getByRole('dialog').waitFor({ state: 'detached' })
      const last = submissions.at(-1)
      if (JSON.stringify(first.body) !== JSON.stringify(last.body) || first.key !== last.key || last.body.exports || last.body.liveExports || last.body.durableObjectClasses || !last.body.source) throw Error('frontend rewrote preserved declarations or retry identity')
      await mount()
      await page.getByRole('tab', { name: '代码', exact: true }).click()
      await page.locator('.worker-source').fill('export default { fetch() {} }')
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('rooms')
      outcome = 'partial'
      await page.getByRole('button', { name: '更新并部署', exact: true }).click()
      await page.getByRole('dialog').waitFor({ state: 'detached' })
      results.push({ width, fits, liveDeclarations: true, preflightDraftRetained: true, success: true, unknownNotReplayed: true })
    }
    if (errors.length) throw Error(errors.join('; '))
    return { results, simulatedSubmissions: submissions.length, errors }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}`) }
  finally { await context.close() }
}
