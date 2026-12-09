export default async function queues(browserPage, { baseURL = 'http://127.0.0.1:19639', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], reads = [], results = [], now = new Date().toISOString(), id = 'b'.repeat(32)
  const item = { queue_id: id, queue_name: 'background-jobs', settings: { delivery_delay: 0, delivery_paused: false, message_retention_period: 345600 }, producers_total_count: 3, producers: [{ type: 'worker', script: 'producer' }], consumers_total_count: 1, consumers: [{ type: 'http_pull', consumer_id: 'c'.repeat(32), settings: { max_retries: 0, batch_size: 10 } }] }
  let mode = 'success', held
  page.on('pageerror', error => errors.push(error.message))
  page.setDefaultTimeout(10000)
  await page.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0], provider = request.url().split('provider=')[1]
    if (request.method() !== 'GET') throw Error(`unexpected mutation: ${path}`)
    if (path === 'auth/state') return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ setupRequired: true }) })
    if (path === 'apps/accounts') {
      const token = { configured: true, source: 'global', effectiveRevision: 1, revision: 0, enabled: false, saved: false }
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ items: [{ id: 'legacy', name: '测试账号', accountId: 'a'.repeat(32), configured: true, tokens: { workers: token, pages: token } }], global: { configured: true } }) })
    }
    if (path === 'apps/accounts/legacy/applications') return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ items: [], records: [], checkedAt: now, stale: false, cacheMiss: false }) })
    if (path.endsWith('/queues/operations')) return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ items: [], owned: [] }) })
    if (!path.includes('/accounts/legacy/queues') || !['workers', 'pages'].includes(provider)) throw Error(`wrong scope: ${path}`)
    reads.push({ path, provider })
    if (path.endsWith('/consumers')) return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ queue: item, items: item.consumers, checkedAt: now }) })
    if (mode === 'hold') { held = route; return }
    return route.fulfill({ status: mode === 'fail' ? 403 : 200, contentType: 'application/json', body: JSON.stringify(mode === 'fail' ? { error: { code: 'upstream_error', message: 'fixture queue denied' } } : { items: path.endsWith('/' + id) ? [item] : [item, { queue_id: 'd'.repeat(32), queue_name: 'other-jobs', settings: {}, producers: [], consumers: [] }], checkedAt: now }) })
  })
  try {
    await page.goto(baseURL)
    for (const [width, provider] of [[1280, 'workers'], [390, 'pages']]) {
      mode = 'success'
      await page.setViewportSize({ width, height: 900 })
      await page.evaluate(async provider => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, ref } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Dialog } = await import('/src/components/QueueManagerDialog.vue')
        const open = ref(true)
        createApp({ render: () => open.value ? h(Dialog, { accountId: 'legacy', provider, onClose: () => open.value = false }) : h('div') }).mount('#app')
      }, provider)
      await page.getByRole('button', { name: '查看队列 background-jobs', exact: true }).waitFor()
      await page.getByRole('textbox', { name: '搜索队列', exact: true }).fill('background')
      if (await page.getByText('other-jobs', { exact: true }).count()) throw Error('search did not filter')
      await page.getByRole('button', { name: '查看队列 background-jobs', exact: true }).click()
      await page.getByText('消息保留时间', { exact: true }).waitFor()
      await page.getByText('最大重试：0', { exact: true }).waitFor()
      if (!await page.getByText('0 秒', { exact: true }).isVisible() || !await page.getByText('已返回 1 / 3', { exact: true }).isVisible() || !await page.getByText('最大重试：0', { exact: true }).isVisible()) throw Error('zero fields or partial relation count lost')
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().right <= innerWidth))
      if (!fits) throw Error('queue dialog overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/queues-${width}.png`, fullPage: true })
      mode = 'fail'
      await page.getByRole('button', { name: '刷新 Queues', exact: true }).click()
      await page.waitForFunction(async () => (await import('/src/feedback.ts')).toast.value?.kind === 'alert')
      if (await page.getByRole('alert').count() || !await page.getByText('消息保留时间', { exact: true }).isVisible()) throw Error('failed refresh erased data or left permanent error')
      mode = 'success'
      await page.getByRole('button', { name: '刷新 Queues', exact: true }).click()
      await page.waitForFunction(async () => (await import('/src/feedback.ts')).toast.value?.message === 'Queues 刷新成功')
      await page.getByRole('button', { name: '返回列表', exact: true }).click()
      mode = 'hold'
      await page.getByRole('button', { name: '刷新 Queues', exact: true }).click()
      await page.getByText('正在读取 Queues', { exact: true }).waitFor()
      await page.getByRole('button', { name: '关闭', exact: true }).click()
      if (!held) throw Error('missing held request')
      const pending = held; held = undefined
      await pending.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ items: [item], checkedAt: now }) })
      await page.getByRole('dialog').waitFor({ state: 'detached' })
      results.push({ width, provider, automaticList: true, detail: true, zeroAndPartialCounts: true, retry: true, closeCancelsRead: true, fits })
    }
    mode = 'success'
    await page.evaluate(async () => {
      document.getElementById('app').__vue_app__?.unmount()
      const { createApp, h } = await import('/node_modules/.vite/deps/vue.js')
      const { default: Applications } = await import('/src/components/ApplicationsView.vue')
      createApp({ render: () => h(Applications, { tasks: [] }) }).mount('#app')
    })
    await page.getByRole('button', { name: 'Cloudflare Queues', exact: true }).waitFor()
    await page.getByRole('button', { name: 'Pages', exact: true }).click()
    await page.getByRole('button', { name: 'Cloudflare Queues', exact: true }).click()
    await page.getByRole('button', { name: '查看队列 background-jobs', exact: true }).waitFor()
    if (reads.at(-1).provider !== 'pages') throw Error('application entry lost provider')
    await page.getByRole('button', { name: '关闭', exact: true }).click()
    if (!await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)) throw Error('application toolbar overflow')
    if (errors.length) throw Error(JSON.stringify(errors))
    return { results, applicationEntry: true, reads, errors }
  } finally { await context.close() }
}
