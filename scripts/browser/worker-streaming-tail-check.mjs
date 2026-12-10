export default async function workerStreamingTailCheck(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const check = (ok, message) => { if (!ok) throw new Error(message) }
  const version = '11111111-1111-4111-8111-111111111111', errors = [], results = []
  const source = 'export default {fetch(){return new Response("fixture")}}'
  const bundle = { mainModule: 'worker.mjs', modules: [{ name: 'worker.mjs', type: 'esm', content: await page.evaluate(value => btoa(value), source) }] }
  let scenario = '', writes = []
  page.setDefaultTimeout(6000)
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/__worker-streaming-tail*', route => route.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="zh-CN"><head><style>body{margin:0}#fixture{box-sizing:border-box;width:min(100%,1000px);margin:auto;padding:16px}</style></head><body><div id="fixture"></div><script type="module">
    import {createApp,h} from '/node_modules/.vite/deps/vue.js';
    import Worker from '/src/components/WorkerUpdatePane.vue';
    import '/src/style.css';
    window.finished=0;
    const history=new URLSearchParams(location.search).has('history');
    createApp({render:()=>h(Worker,{accountId:'legacy',workerName:'fixture',tasks:[],snapshotId:history?'history':'',restoreConfig:history,onFinished:()=>window.finished++})}).mount('#fixture');
  </script></body></html>` }))
  await page.route('**/api/**', async route => {
    const request = route.request()
    const url = await page.evaluate(value => { const u = new URL(value); return { path: u.pathname, search: u.search } }, request.url())
    const send = (body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })
    if (request.method() !== 'GET') {
      check(url.path.endsWith('/workers/fixture/update'), 'Unexpected mutation')
      writes.push(request.postDataJSON())
      return send({ taskId: 'fixture-task', state: 'succeeded', result: {} }, 202)
    }
    if (url.path.endsWith('/workers/fixture/edit')) {
      if (!url.search && ['fixed', 'clear', 'history'].includes(scenario)) return send({ error: { code: 'worker_update_conflict', message: 'fixture conflict' } }, 409)
      const worker = { name: 'fixture', hasModules: true, hasAssets: false, compatibilityDate: '2026-11-01', compatibilityFlags: [], bindings: [], fingerprint: '1'.repeat(64), scriptSettings: { logpush: false, tags: ['keep'], streaming_tail_consumers: [{ service: 'original-stream' }], streamingTailConsumersEditable: scenario !== 'readonly' } }
      return send({ worker, source, moduleName: 'worker.mjs', bundle, bundleSha256: '2'.repeat(64), revision: 1, fingerprint: '3'.repeat(64), versionId: version, deploymentId: 'fixture-deployment', ...(url.search ? { versioned: true, versionNumber: 3, sourceMaps: [] } : {}) })
    }
    if (url.path.endsWith('/workers/fixture/history/history')) return send({ schema: 4, entry: { versionId: version }, bundle, settings: { compatibility_date: '2026-11-01', compatibility_flags: [], bindings: [], streaming_tail_consumers: [{ service: 'history-stream' }] }, version: { number: 2, createdAt: '2026-12-01T00:00:00Z', sourceMaps: [] } })
    // All API reads are simulated, including child resource selectors.
    return send({ items: [], checkedAt: new Date().toISOString(), stale: false, cacheMiss: false })
  })
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 960 })
    for (scenario of ['classic', 'fixed', 'clear', 'history', 'invalid', 'readonly']) {
      writes = []
      await page.goto(`${baseURL}/__worker-streaming-tail${scenario === 'history' ? '?history=1' : ''}`)
      if (['fixed', 'clear', 'history'].includes(scenario)) await page.getByRole('button', { name: '读取已部署版本', exact: true }).click()
      await page.getByRole('tab', { name: '运行与日志', exact: true }).click()
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('fixture')
      const edit = page.getByLabel('修改 Streaming Tail Consumer', { exact: true })
      const input = page.getByLabel('Streaming Worker 名称', { exact: true })
      const submit = page.getByRole('button', { name: '更新并部署', exact: true })
      if (scenario === 'readonly') {
        check(await edit.isDisabled() && await input.isDisabled(), 'Unknown remote fields became editable')
        await page.getByLabel('修改 Logpush', { exact: true }).check()
        await page.getByLabel('启用 Worker Logpush', { exact: true }).check()
      } else if (scenario === 'history') {
        check(await edit.isChecked() && await input.inputValue() === 'history-stream', 'History did not stage the streaming tail draft')
      } else {
        await edit.check()
        if (scenario === 'clear') await page.getByRole('button', { name: '移除第 1 个 Streaming Tail Consumer', exact: true }).click()
        else if (scenario === 'invalid') {
          await page.getByRole('button', { name: '添加 Streaming Tail Consumer', exact: true }).click()
          await input.nth(1).fill('original-stream')
          check(await submit.isDisabled(), 'Duplicate streaming tail accepted')
        } else await input.fill('updated-stream')
      }
      const dimensions = await page.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth }))
      check(dimensions.scroll <= width, `Horizontal overflow at ${width}`)
      if (screenshotDir && ['fixed', 'history', 'readonly'].includes(scenario)) await page.screenshot({ path: `${screenshotDir}/worker-streaming-${scenario}-${width}.png`, fullPage: true })
      if (scenario === 'invalid') {
        check(writes.length === 0, 'Invalid draft was submitted')
        results.push({ scenario, width, writes: 0, ...dimensions })
        continue
      }
      check(await submit.isEnabled(), `Valid ${scenario} draft blocked`)
      await submit.click()
      await page.waitForFunction(() => window.finished === 1)
      check(writes.length === 1, 'Streaming tail update was duplicated')
      const body = writes[0]
      if (scenario === 'readonly') check(JSON.stringify(body.scriptSettings) === '{"logpush":true}', 'Unrelated update overwrote streaming tail settings')
      else {
        const expected = scenario === 'clear' ? [] : [{ service: scenario === 'history' ? 'history-stream' : 'updated-stream' }]
        check(JSON.stringify(body.scriptSettings) === JSON.stringify({ streamingTailConsumers: expected }), 'Streaming tail patch changed unrelated settings')
      }
      if (['fixed', 'clear', 'history'].includes(scenario)) check(body.baseVersionId === version, 'Fixed update lost its base version')
      else check(!('baseVersionId' in body), 'Classic update acquired a fixed version payload')
      check(!body.source && !body.bundle && (!body.sourceMaps || scenario === 'history' && body.sourceMaps.length === 0), `Settings-only update changed Worker code: ${JSON.stringify({ scenario, body })}`)
      results.push({ scenario, width, writes: writes.length, ...dimensions })
    }
  }
  check(errors.length === 0, `Browser errors: ${errors.join('; ')}`)
  return { results, errors }
}
