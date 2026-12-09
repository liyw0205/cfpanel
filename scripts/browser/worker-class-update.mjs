export default async function workerClassUpdate(browserPage, { baseURL = 'http://127.0.0.1:19619', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], submissions = [], results = []
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  let outcome = 'rejected', seq = 0, revision = 1
  const className = 'NewRoom' + 'x'.repeat(121)
  try {
    await page.route('**/api/**', async route => {
      const request = route.request(), path = request.url().split('?')[0]
      let status = 200, result = {}
      if (path.endsWith('/edit')) result = {
        worker: { name: 'rooms', hasModules: true, hasAssets: false, compatibilityDate: '2026-01-01', compatibilityFlags: [], scriptSettings: {}, bindings: [{ name: 'MODE', type: 'plain_text', text: 'old' }] },
        source: `export class ${className} {}\nexport default {}`, moduleName: 'index.js', versionId: `v${revision}`, deploymentId: `d${revision}`, fingerprint: revision.toString().repeat(64), revision,
        liveExports: { OldRoom: { type: 'durable-object', storage: 'legacy-kv' }, default: { type: 'worker', cache: { enabled: false } } },
      }
      else if (path.endsWith('/update')) {
        submissions.push({ body: request.postDataJSON(), key: request.headers()['idempotency-key'] })
        if (outcome === 'rejected') { status = 409; result = { error: { code: 'worker_update_changed', message: 'fixture namespace changed' } } }
        else {
          status = 202
          result = { taskId: (++seq).toString(16).padStart(24, '0'), kind: 'apps.worker.update', state: outcome, ...(outcome === 'failed' ? { error: 'fixture preflight rejected' } : { result: outcome === 'partial' ? { verifyRequired: true } : { durableObjectClasses: [{ name: 'NEW_ROOM', className }] } }) }
          if (outcome === 'failed') revision++
        }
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
      await page.getByRole('button', { name: '添加 DO 类', exact: true }).click()
    }
    for (const width of [1280, 390]) {
      revision = 1
      await page.setViewportSize({ width, height: 900 })
      await mount()
      const name = page.getByLabel('新类的绑定名称', { exact: true }), klass = page.getByLabel('导出的 DO 类名', { exact: true })
      const submit = page.getByRole('button', { name: '更新并部署', exact: true })
      await name.fill('MODE')
      await klass.fill(className)
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('rooms')
      await page.getByText('DO 绑定名称重复或与其他配置冲突', { exact: true }).waitFor()
      if (await submit.isEnabled()) throw Error('original binding conflict enabled submit')
      await name.fill('NEW_ROOM')
      await klass.fill('OldRoom')
      await page.getByText('DO 类名重复或与当前声明冲突', { exact: true }).waitFor()
      if (await submit.isEnabled()) throw Error('original class conflict enabled submit')
      await klass.fill(className)
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open], .worker-do-class-row')].every(node => node.getBoundingClientRect().right <= innerWidth && node.getBoundingClientRect().left >= 0))
      if (!fits) throw Error('class editor overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v058-class-update-${width}.png`, fullPage: true })
      outcome = 'rejected'
      await submit.click()
      await page.getByRole('alert').waitFor()
      if (await klass.inputValue() !== className) throw Error('HTTP rejection erased class draft')
      const first = submissions.at(-1)
      outcome = 'failed'
      await submit.click()
      await page.locator('form').waitFor({ state: 'detached' })
      const failed = submissions.at(-1)
      if (first.key !== failed.key || JSON.stringify(first.body) !== JSON.stringify(failed.body)) throw Error('identical preflight retry lost idempotency')
      await page.getByRole('button', { name: '重新读取代码与配置', exact: true }).click()
      await page.getByLabel('导出的 DO 类名', { exact: true }).waitFor()
      if (await klass.inputValue() !== className || await name.inputValue() !== 'NEW_ROOM') throw Error('fresh read erased retained class draft')
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('rooms')
      outcome = 'succeeded'
      await submit.click()
      await page.getByRole('dialog').waitFor({ state: 'detached' })
      const last = submissions.at(-1)
      if (last.body.revision !== 2 || last.body.fingerprint !== '2'.repeat(64) || last.key === first.key || JSON.stringify(last.body.durableObjectClasses) !== JSON.stringify([{ name: 'NEW_ROOM', className }]) || last.body.exports || last.body.liveExports || last.body.source) throw Error('new class request used stale state or rewrote old declarations')
      await mount()
      await page.getByLabel('新类的绑定名称', { exact: true }).fill('NEW_ROOM')
      await page.getByLabel('导出的 DO 类名', { exact: true }).fill(className)
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('rooms')
      outcome = 'partial'
      await submit.click()
      await page.getByRole('dialog').waitFor({ state: 'detached' })
      results.push({ width, fits, originalConflictsBlocked: true, classOnlyUpdate: true, failureDraftRetained: true, freshRevision: true, unknownNotReplayed: true })
    }
    if (errors.length) throw Error(errors.join('; '))
    return { results, simulatedSubmissions: submissions.length, errors }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}`) }
  finally { await context.close() }
}
