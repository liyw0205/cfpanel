export default async function workerHistoryDraft(browserPage, { baseURL = 'http://127.0.0.1:19209', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext()
  const page = await context.newPage()
  try {
    const errors = []
    page.setDefaultTimeout(8000)
    page.on('pageerror', error => errors.push(error.message))
    page.on('console', message => { if (message.type() === 'error') errors.push(message.text()) })
    const now = new Date().toISOString(), id = '1'.repeat(24), accountId = 'a'.repeat(32)
    const historicalSource = await page.evaluate(() => btoa('export default { fetch() { return new Response("historical") } }'))
    const currentSource = await page.evaluate(() => btoa('export default {}'))
    const fixture = { writes: 0, seq: 0, submitted: [],
      record: { schema: 10, profileId: 'legacy', accountId, provider: 'workers', name: 'fixture-worker', ownership: 'adopted', status: 'ready', revision: 10, fingerprint: 'f'.repeat(64), createdAt: now, updatedAt: now },
      worker: { name: 'fixture-worker', tag: 'b'.repeat(32), etag: 'etag', fingerprint: 'f'.repeat(64), modifiedAt: now, hasModules: true, hasAssets: false, compatibilityDate: '2026-12-01', compatibilityFlags: ['nodejs_compat'], bindings: [
        { name: 'MODE', type: 'plain_text', text: 'current' }, { name: 'REMOVE', type: 'plain_text', text: 'new' },
        { name: 'TOKEN', type: 'secret_text', sensitive: true }, { name: 'SAME', type: 'plain_text', text: 'same' },
        { name: 'CHANGED', type: 'plain_text', text: 'current' }, { name: 'DATA', type: 'kv_namespace', resource: 'kv-fixture' },
      ], scriptSettings: { logpush: false, tags: ['current'], tail_consumers: [{ service: 'current-logger' }], observability: { enabled: false, head_sampling_rate: 1, logs: { enabled: false, invocation_logs: false } } } },
      entry: { id, accountId, name: 'fixture-worker', createdAt: now, versionId: 'version-before', deploymentId: 'deploy-before', fingerprint: 'e'.repeat(64), bundleSha256: 'd'.repeat(64), settingsSha256: 'c'.repeat(64), moduleCount: 2, hasAssets: false, size: 400, sha256: 'b'.repeat(64) },
      bundle: { mainModule: 'src/main.mjs', modules: [ { name: 'src/main.mjs', type: 'esm', content: historicalSource }, { name: 'data.bin', type: 'data', content: 'AP+A' } ] },
    }
    await page.unrouteAll({ behavior: 'wait' })
    await page.route('**/api/**', async route => {
      const req = route.request(), path = req.url().split('?')[0]
      let data = {}
      if (req.method() === 'GET' && path.endsWith('/history')) data = { items: [fixture.entry], limit: 10 }
      else if (path.endsWith('/history/' + id)) data = { schema: 1, id, accountId, name: 'fixture-worker', entry: fixture.entry, bundle: fixture.bundle, settings: {
        compatibility_date: '2024-02-29', bindings: [ { name: 'MODE', type: 'plain_text', text: '' }, { name: 'ADDED', type: 'plain_text', text: 'historical' },
          { name: 'TOKEN', type: 'secret_text' }, { name: 'DATA', type: 'kv_namespace' }, { name: 'SAME', type: 'plain_text', text: 'same' }, { name: 'CHANGED', type: 'secret_text' } ],
        logpush: true, tags: ['historical', 'team-a'], tail_consumers: [{ service: 'old-logger', environment: 'production' }],
        observability: { enabled: true, head_sampling_rate: 0.25, logs: { enabled: true, invocation_logs: true, persist: false } },
      } }
      else if (path.endsWith('/edit')) data = { worker: fixture.worker, source: 'export default {}', moduleName: 'main.js', versionId: 'current-version', deploymentId: 'current-deploy', fingerprint: 'f'.repeat(64), revision: 10, bundle: { mainModule: 'main.js', modules: [{ name: 'main.js', type: 'esm', content: currentSource }] } }
      else if (req.method() === 'GET' && path.endsWith('/fixture-worker')) data = { worker: fixture.worker, record: fixture.record, checkedAt: now, cacheMiss: false, stale: false }
      else if (req.method() === 'POST') {
        if (path.endsWith('/update')) { fixture.writes++; fixture.submitted.push(req.postDataJSON()) }
        data = { taskId: (++fixture.seq).toString(16).padStart(24, '0'), kind: path.endsWith('/update') ? 'apps.worker.update' : 'apps.worker.refresh', state: 'succeeded', targetId: 'account:legacy', startedAt: now, finishedAt: now, result: {} }
      }
      await route.fulfill({ status: req.method() === 'POST' ? 202 : 200, contentType: 'application/json', body: JSON.stringify(data) })
    })
    await page.goto(baseURL)
    await page.evaluate(async () => {
      document.getElementById('app').__vue_app__?.unmount()
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
      const { default: Pane } = await import('/src/components/WorkerDetailsDialog.vue')
      const state = reactive({ tasks: [] })
      createApp({ render() { return h(Pane, { accountId: 'legacy', workerName: 'fixture-worker', tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks.filter(t => t.taskId !== task.taskId)] } }) } }).mount('#app')
    })
    const results = []
    for (const { width, restoreConfig } of [1280, 390].flatMap(width => [false, true].map(restoreConfig => ({ width, restoreConfig })))) {
      await page.setViewportSize({ width, height: 900 })
      await page.getByRole('tab', { name: '历史', exact: true }).click()
      await page.getByRole('button', { name: '查看 version-before 快照', exact: true }).click()
      const checkbox = page.getByLabel('同时载入支持的历史配置', { exact: true })
      if (await checkbox.isChecked()) throw Error('configuration restoration was not opt-in')
      if (restoreConfig) await checkbox.check()
      await page.getByRole('button', { name: restoreConfig ? '载入历史配置草稿' : '载入历史代码草稿', exact: true }).click()
      await page.getByText(/代码草稿来自历史版本 version-before/).waitFor()
      if (fixture.writes !== results.length) throw Error('preview wrote to Cloudflare')
      await page.getByRole('tab', { name: '环境变量与 Secret', exact: true }).click()
      const rows = page.locator('.worker-update-binding')
      const value = await rows.nth(0).getByLabel('值', { exact: true }).inputValue()
      if (value !== (restoreConfig ? '' : 'current')) throw Error('ordinary variable draft used wrong value')
      if (await rows.nth(2).getByLabel('值', { exact: true }).inputValue() !== '') throw Error('secret was prefilled')
      if (restoreConfig) {
        if (await rows.nth(1).locator('select').first().inputValue() !== 'delete') throw Error('removed variable was not explicit')
        if (await rows.nth(4).locator('select').first().inputValue() !== 'keep') throw Error('type conflict was replaced')
        await page.getByText(/CHANGED 未自动恢复/).waitFor()
        if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v037-history-${width}.png`, fullPage: true })
      }
      await page.getByRole('tab', { name: '兼容配置', exact: true }).click()
      if (await page.getByLabel('修改兼容配置', { exact: true }).isChecked() !== restoreConfig) throw Error('compatibility checkbox was not opt-in')
      if (await page.getByLabel('兼容日期', { exact: true }).inputValue() !== (restoreConfig ? '2024-02-29' : '2026-12-01')) throw Error('wrong compatibility date')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v037-compatibility-${width}-${restoreConfig}.png`, fullPage: true })
      await page.getByRole('tab', { name: '运行与日志', exact: true }).click()
      if (await page.getByLabel('修改 Logpush', { exact: true }).isChecked() !== restoreConfig) throw Error('Logpush restoration was not opt-in')
      if (await page.getByLabel('启用 Worker Logpush', { exact: true }).isChecked() !== restoreConfig) throw Error('wrong Logpush setting')
      if (await page.getByLabel('修改标签', { exact: true }).isChecked() !== restoreConfig) throw Error('tag restoration was not opt-in')
      if (await page.getByLabel('每行一个标签', { exact: true }).inputValue() !== (restoreConfig ? 'historical\nteam-a' : 'current')) throw Error('wrong historical tags')
      if (await page.getByLabel('Worker 名称', { exact: true }).first().inputValue() !== (restoreConfig ? 'old-logger' : 'current-logger')) throw Error('wrong Tail Consumer')
      if (await page.getByLabel('请求采样比例', { exact: true }).inputValue() !== (restoreConfig ? '0.25' : '1')) throw Error('wrong observability sampling rate')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v052-runtime-${width}-${restoreConfig}.png`, fullPage: true })
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)
      if (!fits) throw Error('viewport overflow')
      await page.getByLabel('输入完整名称确认立即部署').fill('wrong')
      if (await page.getByRole('button', { name: '更新并部署', exact: true }).isEnabled()) throw Error('confirmation missing')
      await page.getByLabel('输入完整名称确认立即部署').fill('fixture-worker')
      await page.getByRole('button', { name: '更新并部署', exact: true }).click()
      await page.getByRole('tab', { name: '配置', exact: true }).waitFor()
      await page.waitForFunction(() => !document.querySelector('.worker-update-binding'))
      const submitted = fixture.submitted.at(-1)
      if (submitted.fingerprint !== 'f'.repeat(64) || submitted.bundle.mainModule !== 'src/main.mjs' || submitted.resources.length || submitted.assets) throw Error('unsafe draft submission')
      if (!restoreConfig && (submitted.bindings.length || submitted.compatibility)) throw Error('code-only restoration changed configuration')
      if (restoreConfig && (submitted.bindings.length !== 3 || submitted.bindings.some(b => ['TOKEN', 'CHANGED', 'DATA', 'SAME'].includes(b.name)) || submitted.compatibility.date !== '2024-02-29' || submitted.compatibility.flags.length)) throw Error('explicit configuration draft submitted unsafe changes')
      if (!restoreConfig && submitted.scriptSettings) throw Error('code-only restoration changed script settings')
      if (restoreConfig && (submitted.scriptSettings.logpush !== true || submitted.scriptSettings.tags.join(',') !== 'historical,team-a' || submitted.scriptSettings.tailConsumers[0].service !== 'old-logger' || submitted.scriptSettings.observability.headSamplingRate !== 0.25 || submitted.scriptSettings.observability.logs.invocationLogs !== true)) throw Error('historical script settings were not submitted')
      results.push({ width, restoreConfig, fits, changes: submitted.bindings.length, compatibility: submitted.compatibility || 'preserved' })
    }
    await page.getByRole('tab', { name: '代码与配置', exact: true }).click()
    await page.getByRole('tab', { name: '兼容配置', exact: true }).click()
    await page.getByLabel('修改兼容配置', { exact: true }).check()
    await page.getByLabel('兼容日期', { exact: true }).fill('2024-02-29')
    await page.getByLabel('兼容标记', { exact: true }).fill('x, x')
    await page.getByLabel('输入完整名称确认立即部署').fill('fixture-worker')
    if (await page.getByRole('button', { name: '更新并部署', exact: true }).isEnabled()) throw Error('invalid flags allowed submission')
    await page.getByLabel('兼容标记', { exact: true }).fill('')
    await page.getByRole('button', { name: '更新并部署', exact: true }).click()
    await page.waitForFunction(() => !document.querySelector('.worker-update-binding'))
    const only = fixture.submitted.at(-1)
    if (fixture.writes !== 5 || only.bundle || only.source || only.bindings.length || !only.compatibility || only.scriptSettings) throw Error('compatibility-only edit changed code or script settings')
    await page.getByRole('tab', { name: '代码与配置', exact: true }).click()
    await page.getByRole('tab', { name: '运行与日志', exact: true }).click()
    await page.getByLabel('修改 Logpush', { exact: true }).check()
    await page.getByLabel('启用 Worker Logpush', { exact: true }).check()
    await page.getByLabel('输入完整名称确认立即部署').fill('fixture-worker')
    await page.getByRole('button', { name: '更新并部署', exact: true }).click()
    await page.waitForFunction(() => !document.querySelector('.worker-update-binding'))
    const settingsOnly = fixture.submitted.at(-1)
    if (fixture.writes !== 6 || settingsOnly.source || settingsOnly.bundle || settingsOnly.bindings.length || settingsOnly.scriptSettings.logpush !== true || Object.keys(settingsOnly.scriptSettings).length !== 1) throw Error('script-settings-only update changed other fields')
    if (errors.length) throw Error(errors.join('; '))
    return { results, writes: fixture.writes, compatibilityOnly: true, scriptSettingsOnly: true, pageErrors: errors }
  } finally { await context.close() }
}
