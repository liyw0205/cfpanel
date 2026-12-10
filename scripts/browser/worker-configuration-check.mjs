export default async function workerConfigurationCheck(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const check = (ok, message) => { if (!ok) throw new Error(message) }
  const errors = [], results = [], name = 'fixture', id = '1'.repeat(24), version = '11111111-1111-4111-8111-111111111111'
  const source = 'export default {fetch(){return new Response("fixture")}}'
  const content = await page.evaluate(value => btoa(value), source)
  let scenario = '', saved = false, writes = [], reads = 0
  page.setDefaultTimeout(6000)
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/__worker-configuration*', route => route.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="zh-CN"><head><style>body{margin:0}#fixture{box-sizing:border-box;width:min(100%,1000px);margin:auto;padding:16px}</style></head><body><div id="fixture"></div><script type="module">
    import {createApp,h,ref} from '/node_modules/.vite/deps/vue.js';
    import History from '/src/components/WorkerHistoryPane.vue';
    import '/src/style.css';
    const tasks=ref([]);window.changed=[];
    window.finishTask=value=>{tasks.value=[value]};
    createApp({render:()=>h(History,{accountId:'legacy',workerName:'fixture',canEdit:new URLSearchParams(location.search).get('mode')!=='readonly',revision:1,tasks:tasks.value,onChanged:value=>{window.changed.push(value);if(!tasks.value.some(item=>item.taskId===value.taskId))tasks.value=[value]}})}).mount('#fixture');
  </script></body></html>` }))
  const entry = () => ({ id, accountId: 'a'.repeat(32), name, createdAt: '2026-12-10T12:00:00Z', purpose: scenario === 'legacy' ? 'version' : 'configuration', versionId: scenario === 'classic' ? '' : version, deploymentId: '33333333-3333-4333-8333-333333333333', fingerprint: '2'.repeat(64), bundleSha256: '3'.repeat(64), settingsSha256: '4'.repeat(64), moduleCount: 1, hasAssets: false, size: 1024, sha256: '5'.repeat(64), domainCount: 1, routeCount: 1, cronCount: 1 })
  const task = state => ({ taskId: id, kind: 'apps.worker.history.save', state, result: { snapshotId: id, remoteChanged: false } })
  await page.route('**/api/**', async route => {
    const request = route.request(), path = await page.evaluate(value => new URL(value).pathname, request.url())
    const send = (body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })
    if (request.method() !== 'GET') {
      check(request.method() === 'POST' && path.endsWith('/workers/fixture/history'), 'Unexpected mutation')
      writes.push(request.postDataJSON())
      saved = scenario !== 'failed'
      if (scenario === 'sse-first') await page.evaluate(value => window.finishTask(value), task('succeeded'))
      return scenario === 'lost' ? send({ error: { code: 'upstream_failed', message: 'fixture failure' } }, 503) : send(task(scenario === 'failed' ? 'failed' : ['queued', 'sse-first'].includes(scenario) ? 'queued' : 'succeeded'), 202)
    }
    if (path.endsWith('/history')) { reads++; return send({ items: saved ? [entry()] : [], limit: 10 }) }
    check(path.endsWith(`/history/${id}`), 'Unexpected API read')
    const readonly = scenario === 'unknown'
    return send({ schema: scenario === 'legacy' ? 4 : 5, id, name, accountId: 'a'.repeat(32), entry: entry(), scriptType: scenario === 'classic' ? 'service_worker' : 'modules', bundle: { mainModule: 'worker.mjs', modules: [{ name: 'worker.mjs', type: 'esm', content }] }, settings: { compatibility_date: '2026-12-01', bindings: [] }, ...(scenario === 'classic' ? {} : { version: { number: 3, createdAt: '2026-12-01T00:00:00Z', sourceMaps: [] } }), ...(scenario === 'legacy' ? {} : { configuration: {
      routing: { domains: [{ id: 'domain', hostname: 'app.example.com', zone_name: 'example.com', editable: !readonly, enabled: true }], routes: [{ id: 'route', pattern: 'example.com/*', zoneName: 'example.com', editable: !readonly }], dev: { enabled: true, previews_enabled: false } }, crons: { items: [{ cron: '0 0 * * *', editable: !readonly }], editable: !readonly },
    } }) })
  })
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 960 })
    for (scenario of ['fast', 'queued', 'sse-first', 'failed', 'lost', 'readonly', 'classic', 'unknown', 'legacy']) {
      saved = ['readonly', 'classic', 'unknown', 'legacy'].includes(scenario); writes = []; reads = 0
      await page.goto(`${baseURL}/__worker-configuration?mode=${scenario}`)
      const save = page.getByRole('button', { name: '保存快照', exact: true })
      await page.getByRole('heading', { name: '历史快照', exact: true }).waitFor()
      if (!saved) {
        await page.getByText('暂无快照。下一次修改或删除前会自动保存。', { exact: true }).waitFor()
        await save.click()
        if (scenario === 'queued') {
          await page.getByText('正在保存快照', { exact: true }).waitFor()
          check(await save.isDisabled(), 'Pending save allowed a duplicate command')
          await page.evaluate(value => window.finishTask(value), task('succeeded'))
        }
        await page.waitForFunction(() => window.changed.length > 0 || new URL(location.href).searchParams.get('mode') === 'lost')
        await page.waitForFunction(() => !document.querySelector('button')?.disabled)
        if (scenario === 'failed') {
          check(await page.getByText('暂无快照。下一次修改或删除前会自动保存。', { exact: true }).isVisible(), 'Failed save fabricated history')
          check(writes.length === 1 && reads >= 2, 'Failed command was replayed or history was not refreshed')
          results.push({ scenario, width, writes: writes.length }); continue
        }
        check(writes.length === 1 && writes[0].confirmName === name && writes[0].revision === 1, 'Wrong or repeated save payload')
        check(Object.keys(writes[0]).length === 2, 'Snapshot contents entered command payload')
      }
      if (scenario === 'readonly') check(await save.isDisabled(), 'Unmanaged archive can create a snapshot')
      const label = scenario === 'legacy' ? version : '组合快照'
      await page.getByRole('button', { name: `查看 ${label}`, exact: true }).click()
      await page.getByRole('heading', { name: label, exact: true }).waitFor()
      if (scenario !== 'legacy') {
        for (const text of ['域名 · 1', '路由 · 1', 'Cron · 1']) await page.getByText(text, { exact: true }).click()
        check(await page.getByText('app.example.com', { exact: true }).isVisible(), 'Domain projection missing')
        check(await page.getByText('example.com/*', { exact: true }).isVisible(), 'Route projection missing')
        check(await page.getByText('0 0 * * *', { exact: false }).isVisible(), 'Cron projection missing')
        if (scenario === 'unknown') check(await page.getByText('扩展配置，只读', { exact: true }).count() >= 3, 'Unknown configuration became editable')
      }
      const loadCode = page.getByRole('button', { name: '载入历史代码草稿', exact: true })
      check(await loadCode.isDisabled() === ['readonly', 'classic'].includes(scenario), 'Classic/archive load-code boundary changed')
      const dimensions = await page.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth }))
      check(dimensions.scroll <= width, `Horizontal overflow at ${width}`)
      if (screenshotDir && ['fast', 'unknown'].includes(scenario)) await page.screenshot({ path: `${screenshotDir}/worker-configuration-${scenario}-${width}.png`, fullPage: true })
      results.push({ scenario, width, writes: writes.length, reads, ...dimensions })
    }
  }
  check(errors.length === 0, `Browser errors: ${errors.join('; ')}`)
  return { results, errors }
}
