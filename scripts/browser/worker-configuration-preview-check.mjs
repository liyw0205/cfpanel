export default async function workerConfigurationPreviewCheck(page, { baseURL = 'http://127.0.0.1:19159' } = {}) {
  const check = (ok, message) => { if (!ok) throw new Error(message) }
  const errors = [], results = [], id = '1'.repeat(24), account = 'a'.repeat(32)
  let scenario = '', reads = 0, attempts = 0, writes = 0
  page.setDefaultTimeout(6000)
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/__worker-configuration-preview*', route => route.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="zh-CN"><head><style>body{margin:0}#fixture{box-sizing:border-box;width:min(100%,1000px);margin:auto;padding:16px}</style></head><body><div id="fixture"></div><script type="module">
    import {createApp,h,ref} from '/node_modules/.vite/deps/vue.js';
    import History from '/src/components/WorkerHistoryPane.vue';
    import '/src/style.css';
    const revision=ref(1);window.changeRevision=()=>revision.value++;
    createApp({render:()=>h(History,{accountId:'legacy',workerName:'fixture',canEdit:new URLSearchParams(location.search).get('mode')!=='archive',revision:revision.value})}).mount('#fixture');
  </script></body></html>` }))
  const data = () => ({ accountId: account, name: 'fixture', snapshotId: id, revision: 1, fingerprint: '2'.repeat(64), checkedAt: '2026-12-10T12:00:00Z',
    changes: Array.from({ length: scenario === 'many' ? 45 : 3 }, (_, n) => ({ section: n % 2 ? 'bindings' : 'code', key: n ? `CONFIG_${n}` : 'bundle', action: scenario === 'same' ? 'same' : 'change', current: n ? 'plain_text' : '3'.repeat(64), snapshot: n ? 'json' : '4'.repeat(64), readOnly: scenario === 'unknown' })),
    issues: scenario === 'unknown' ? [{ code: 'settings_read_only', key: 'observability', message: '扩展配置仅比较，不自动重放' }] : scenario === 'many' ? Array.from({ length: 25 }, (_, n) => ({ code: 'secret_values', key: `SECRET_${n}`, message: 'Secret 原值未保存，类型相同不表示原值相同' })) : [],
  })
  await page.route('**/api/**', async route => {
    const request = route.request(), path = await page.evaluate(value => new URL(value).pathname, request.url())
    if (request.method() !== 'GET') { writes++; throw new Error('Preview attempted a mutation') }
    const send = (body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })
    if (path.endsWith('/history')) return send({ items: [{ id, purpose: scenario === 'legacy' ? 'version' : 'configuration', createdAt: '2026-12-10T12:00:00Z', moduleCount: 1, versionId: 'fixture-version' }], limit: 10 })
    check(path.endsWith(`/${id}/preview`), `Unexpected API read: ${path}`)
    reads++; attempts++
    if (scenario === 'failure' && attempts === 1) return send({ error: { message: 'fixture failure', code: 'upstream_failed' } }, 503)
    if (scenario === 'cancel') {
      await page.waitForTimeout(150)
      try { return await send(data()) } catch { return }
    }
    return send(data())
  })
  async function open(mode, width) {
    scenario = mode; reads = 0; attempts = 0
    await page.setViewportSize({ width, height: 960 })
    await page.goto(`${baseURL}/__worker-configuration-preview?mode=${mode}`)
    await page.getByRole('heading', { name: '历史快照', exact: true }).waitFor()
    await page.getByRole('button', { name: '查看 ' + (mode === 'legacy' ? 'fixture-version' : '组合快照'), exact: true }).waitFor()
    check(reads === 0, 'History automatically fetched a preview')
  }
  for (const width of [1280, 390]) {
    for (const mode of ['same', 'different', 'many', 'unknown', 'failure', 'cancel', 'revision', 'archive', 'legacy']) {
      await open(mode, width)
      const compare = page.getByRole('button', { name: '对比当前配置', exact: true })
      if (mode === 'legacy') { check(await compare.count() === 0, 'Legacy history offered a configuration preview'); results.push({ mode, width }); continue }
      if (mode === 'archive') { check(await compare.isDisabled(), 'Archive without a ready record offered a preview'); results.push({ mode, width }); continue }
      await compare.click()
      if (mode === 'cancel') {
        await page.getByRole('button', { name: '关闭对比', exact: true }).click()
        await page.waitForTimeout(200)
        check(await page.getByRole('heading', { name: '组合快照差异', exact: true }).count() === 0, 'Closed preview reappeared')
        check(!(await compare.isDisabled()), 'Cancellation left history busy')
      } else {
        if (mode === 'failure') {
          await page.getByText('本次对比未完成，请重试。', { exact: true }).waitFor()
          check(reads === 1, 'Failed preview retried automatically')
          await page.getByRole('button', { name: '重新对比', exact: true }).click()
        }
        await page.getByText(/项差异 · 核对时间/).waitFor()
        if (mode === 'same') {
          await page.getByText('当前范围没有差异', { exact: true }).waitFor()
          await page.getByRole('checkbox', { name: '仅显示差异', exact: true }).uncheck()
          check(await page.locator('.preview-table tbody tr').count() === 3, 'Same items were not available')
        }
        if (mode === 'many') {
          check(await page.locator('.preview-table tbody tr').count() === 20, 'Difference page is unbounded')
          await page.getByRole('button', { name: '下一页差异', exact: true }).click()
          await page.getByRole('button', { name: '下一页差异', exact: true }).click()
          check(await page.locator('.preview-table tbody tr').count() === 5, 'Last page incorrect')
          check(await page.locator('.preview-issues li').count() === 20, 'Issue page is unbounded')
          await page.getByRole('button', { name: '下一页核对项', exact: true }).click()
          check(await page.locator('.preview-issues li').count() === 5, 'Issue pagination incorrect')
          await page.getByRole('combobox', { name: '对比范围', exact: true }).selectOption('bindings')
          check(await page.locator('.preview-table tbody tr').count() === 20, 'Filter did not reset pagination')
        }
        if (mode === 'unknown') check(await page.getByText('只读', { exact: true }).count() === 3, 'Unknown shape was not read-only')
        if (mode === 'revision') {
          await page.evaluate(() => window.changeRevision())
          await page.getByText('本次对比未完成，请重试。', { exact: true }).waitFor()
          check(await page.locator('.preview-table').count() === 0, 'Obsolete preview retained')
        }
        const dimensions = await page.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth }))
        check(dimensions.scroll <= width, `Horizontal overflow at ${width}`)
        check(await page.getByRole('button', { name: /恢复/ }).count() === 0, 'Read-only preview offered placeholder restoration')
      }
      check(reads === (mode === 'failure' ? 2 : 1), 'Unexpected preview replay or polling')
      results.push({ mode, width, reads })
    }
  }
  check(writes === 0 && errors.length === 0, `Browser errors or writes: ${errors.join('; ')}`)
  await open('different', 390)
  await page.getByRole('button', { name: '对比当前配置', exact: true }).click()
  await page.getByText(/项差异 · 核对时间/).waitFor()
  return { results, errors, writes }
}
