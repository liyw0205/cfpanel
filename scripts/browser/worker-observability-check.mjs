export default async function workerObservabilityCheck(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const check = (ok, message) => { if (!ok) throw new Error(message) }
  const version = '11111111-1111-4111-8111-111111111111', errors = [], results = []
  const source = 'export default {fetch(){return new Response("fixture")}}'
  const bundle = { mainModule: 'worker.mjs', modules: [{ name: 'worker.mjs', type: 'esm', content: await page.evaluate(value => btoa(value), source) }] }
  const current = {
    enabled: true, head_sampling_rate: 0.5, redact_query_string: true,
    agents: { enabled: true, head_sampling_rate: 0.5, persist: true }, issues: { enabled: true },
    logs: { enabled: true, invocation_logs: false, head_sampling_rate: 0.75, persist: true, destinations: ['original-logs'] },
    traces: { enabled: true, head_sampling_rate: 0.25, persist: true, destinations: ['original-traces'], propagation_policy: 'authenticated' },
  }
  let scenario = '', writes = []
  page.setDefaultTimeout(6000)
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/__worker-observability*', route => route.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="zh-CN"><head><style>body{margin:0}#fixture{box-sizing:border-box;width:min(100%,1000px);margin:auto;padding:16px}</style></head><body><div id="fixture"></div><script type="module">
    import {createApp,h} from '/node_modules/.vite/deps/vue.js';
    import Worker from '/src/components/WorkerUpdatePane.vue';
    import '/src/style.css';
    window.finished=0;
    const history=new URLSearchParams(location.search).has('history');
    createApp({render:()=>h(Worker,{accountId:'legacy',workerName:'fixture',tasks:[],snapshotId:history?'history':'',restoreConfig:history,onFinished:()=>window.finished++})}).mount('#fixture');
  </script></body></html>` }))
  await page.route('**/api/**', async route => {
    const request = route.request()
    const url = await page.evaluate(value => { const url = new URL(value); return { pathname: url.pathname, search: url.search } }, request.url())
    const send = (body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })
    if (request.method() !== 'GET') {
      check(url.pathname.endsWith('/workers/fixture/update'), 'Unexpected mutation')
      writes.push(request.postDataJSON())
      return send({ taskId: 'fixture-task', state: 'succeeded', result: {} }, 202)
    }
    if (url.pathname.endsWith('/workers/fixture/edit')) {
      if (!url.search && ['fixed', 'history', 'history-null'].includes(scenario)) return send({ error: { code: 'worker_update_conflict', message: 'fixture conflict' } }, 409)
      const worker = { name: 'fixture', hasModules: true, hasAssets: false, compatibilityDate: '2026-11-01', compatibilityFlags: [], bindings: [], fingerprint: '1'.repeat(64), scriptSettings: { logpush: false, tags: ['keep'], ...(scenario === 'absent' ? {} : { observability: current }), observabilityEditable: scenario !== 'readonly' } }
      return send({ worker, source, moduleName: 'worker.mjs', bundle, bundleSha256: '2'.repeat(64), revision: 1, fingerprint: '3'.repeat(64), versionId: version, deploymentId: 'fixture-deployment', ...(url.search ? { versioned: true, versionNumber: 3, sourceMaps: [] } : {}) })
    }
    if (url.pathname.endsWith('/workers/fixture/history/history')) return send({ schema: 4, entry: { versionId: version }, bundle, settings: { compatibility_date: '2026-11-01', compatibility_flags: [], bindings: [], observability: scenario === 'history-null' ? null : { enabled: false, head_sampling_rate: null, agents: null, issues: null, logs: null, traces: { enabled: false, head_sampling_rate: 0, persist: false, destinations: [], propagation_policy: null } } }, version: { number: 2, createdAt: '2026-12-01T00:00:00Z', sourceMaps: [] } })
    return send({ items: [], checkedAt: new Date().toISOString(), stale: false, cacheMiss: false })
  })
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 960 })
    for (scenario of ['classic', 'fixed', 'reset', 'groups', 'history', 'history-null', 'readonly', 'invalid', 'absent', 'unchanged']) {
      writes = []
      const fixed = ['fixed', 'history', 'history-null'].includes(scenario)
      await page.goto(`${baseURL}/__worker-observability${scenario.startsWith('history') ? '?history=1' : ''}`)
      if (fixed) await page.getByRole('button', { name: '读取已部署版本', exact: true }).click()
      await page.getByRole('tab', { name: '运行与日志', exact: true }).click()
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('fixture')
      const operation = page.getByLabel('Observability 操作', { exact: true })
      const select = (name, value) => page.getByLabel(`${name} 操作`, { exact: true }).selectOption(value)
      const submit = page.getByRole('button', { name: '更新并部署', exact: true })
      let expected
      if (scenario === 'readonly') {
        check(await operation.isDisabled(), 'Unknown remote settings became editable')
        await page.getByLabel('修改 Logpush', { exact: true }).check()
        await page.getByLabel('启用 Worker Logpush', { exact: true }).check()
      } else if (scenario === 'history-null') {
        check(await operation.inputValue() === 'null', 'History null became defaults')
        expected = null
      } else if (scenario === 'history') {
        check(await operation.inputValue() === 'set', 'History was not staged')
        expected = { enabled: false, headSamplingRate: null, agents: null, issues: null, logs: null, traces: { enabled: false, headSamplingRate: 0, persist: false, destinations: [], propagationPolicy: null } }
      } else if (scenario === 'reset') {
        await operation.selectOption('null'); expected = null
      } else {
        await operation.selectOption('set')
        if (scenario === 'groups') {
          for (const name of ['Agent', '问题检测', 'Worker 日志', '请求跟踪']) await select(name, 'null')
          expected = { agents: null, issues: null, logs: null, traces: null }
        } else if (scenario === 'absent') {
          await select('启用 Observability', 'set')
          expected = { enabled: false }
        } else if (scenario === 'invalid') {
          await select('请求跟踪', 'set'); await select('跟踪采样比例', 'set')
          await page.getByLabel('跟踪采样比例', { exact: true }).fill('2')
          check(await submit.isDisabled(), 'Invalid sampling rate accepted')
        } else if (scenario === 'unchanged') {
          await select('请求采样比例', 'set')
          check(await submit.isDisabled(), 'Unchanged settings acquired defaults')
        } else {
          await select('请求采样比例', 'null')
          await select('Agent', 'set'); await select('持久保存 Agent', 'set')
          await page.getByLabel('持久保存 Agent', { exact: true }).uncheck()
          await select('Worker 日志', 'set'); await select('日志目标', 'set')
          await page.getByLabel('日志目标', { exact: true }).fill('')
          await select('请求跟踪', 'set'); await select('跟踪采样比例', 'set')
          await page.getByLabel('跟踪采样比例', { exact: true }).fill('0')
          await select('跟踪传播策略', 'null')
          expected = { headSamplingRate: null, agents: { persist: false }, logs: { destinations: [] }, traces: { headSamplingRate: 0, propagationPolicy: null } }
        }
      }
      const dimensions = await page.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth }))
      check(dimensions.scroll <= width, `Horizontal overflow at ${width}`)
      if (screenshotDir && ['fixed', 'history', 'readonly'].includes(scenario)) await page.screenshot({ path: `${screenshotDir}/worker-observability-${scenario}-${width}.png`, fullPage: true })
      if (['invalid', 'unchanged'].includes(scenario)) {
        check(writes.length === 0, 'Invalid or unchanged input submitted')
        results.push({ scenario, width, writes: 0, ...dimensions }); continue
      }
      check(await submit.isEnabled(), `Valid ${scenario} draft blocked`)
      await submit.click(); await page.waitForFunction(() => window.finished === 1)
      check(writes.length === 1, 'Observability update duplicated')
      const body = writes[0]
      check(JSON.stringify(body.scriptSettings) === JSON.stringify(scenario === 'readonly' ? { logpush: true } : { observability: expected }), `Wrong patch in ${scenario}: ${JSON.stringify(body.scriptSettings)}`)
      check(fixed ? body.baseVersionId === version : !('baseVersionId' in body), 'Wrong version mode')
      check(!body.source && !body.bundle && (!body.sourceMaps || scenario.startsWith('history') && body.sourceMaps.length === 0), 'Settings-only update changed code')
      results.push({ scenario, width, writes: writes.length, ...dimensions })
    }
  }
  check(errors.length === 0, `Browser errors: ${errors.join('; ')}`)
  return { results, errors }
}
