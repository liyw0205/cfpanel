export default async function queueManagement(browserPage, { baseURL = 'http://127.0.0.1:19679', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], writes = [], results = [], now = new Date().toISOString(), id = 'b'.repeat(32)
  let queue, operations = [], rejected = false, unknown = false, blocked = false, seq = 0
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('?')[0]
    let result = {}, status = 200
    if (path.endsWith('/auth/state')) result = { setupRequired: true }
    else if (request.method() === 'GET') {
      if (path.endsWith('/operations')) result = { items: operations, owned: [] }
      else if (path.endsWith('/consumers')) result = { queue, items: [], checkedAt: now }
      else if (path.endsWith('/delete-preview')) result = { queue, fingerprint: 'd'.repeat(64), scanComplete: !blocked, references: [], blockers: blocked ? ['历史版本仍引用此队列'] : [] }
      else result = { items: queue ? [queue] : [], checkedAt: now }
    } else {
      if (request.method() !== 'POST' || !request.headers()['idempotency-key']) throw Error('unexpected method or missing idempotency key')
      const body = request.postDataJSON(); writes.push({ path, body })
      if (rejected) { status = 403; result = { error: { code: 'upstream_error', message: 'fixture permission denied' } } }
      else {
        const taskId = (++seq).toString(16).padStart(24, '0')
        let outcome = { queueVerified: true }, state = 'succeeded'
        if (path.endsWith('/queues')) queue = { queue_id: id, queue_name: body.name, settings: { delivery_delay: 0, delivery_paused: false, message_retention_period: 86400, ...body.settings }, fingerprint: 'f'.repeat(64), settingsEditable: true, producers: [], consumers: [], producers_total_count: 0, consumers_total_count: 0 }
        else if (path.endsWith('/update')) { queue = { ...queue, settings: { ...queue.settings, ...body.settings } }; if (unknown) { operations = [{ taskId, provider: 'workers', action: 'update', name: queue.queue_name, queueId: id, status: 'pending', startedAt: now }]; outcome = { intentId: taskId, verifyRequired: true }; state = 'failed' } }
        else if (path.endsWith('/resolve')) { if (body.abandon) outcome = { abandoned: true }; operations = [] }
        else if (path.endsWith('/delete')) { queue = undefined; outcome = { queueDeleted: true } }
        if (queue && outcome.queueVerified) outcome.queue = queue
        status = 202; result = { taskId, state, kind: 'apps.queues.' + (path.endsWith('/queues') ? 'create' : path.split('/').at(-1)), startedAt: now, finishedAt: now, result: outcome }
      }
    }
    await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
  })
  try {
    await page.goto(baseURL)
    for (const width of [1280, 390]) {
      queue = undefined; operations = []; rejected = unknown = blocked = false
      await page.setViewportSize({ width, height: 900 })
      await page.evaluate(async () => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Dialog } = await import('/src/components/QueueManagerDialog.vue')
        createApp({ render: () => h(Dialog, { accountId: 'legacy', provider: 'workers', tasks: [] }) }).mount('#app')
      })
      await page.getByRole('button', { name: '新建队列', exact: true }).click()
      await page.getByLabel('队列名称', { exact: true }).fill('jobs')
      await page.getByLabel('投递延迟（秒）', { exact: true }).fill('0')
      await page.getByLabel('输入完整队列名称确认', { exact: true }).fill('jobs')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/queue-create-${width}.png`, fullPage: true })
      await page.getByRole('button', { name: '创建队列', exact: true }).click()
      await page.getByRole('button', { name: '队列设置', exact: true }).waitFor()
      if (writes.at(-1).body.settings.delivery_delay !== 0 || 'delivery_paused' in writes.at(-1).body.settings) throw Error('creation sent pause or lost zero')
      await page.getByRole('button', { name: '队列设置', exact: true }).click()
      await page.getByLabel('消息保留时间（秒）', { exact: true }).fill('60')
      await page.getByRole('combobox', { name: /^投递状态/ }).selectOption('pause')
      await page.getByLabel('输入完整队列名称确认', { exact: true }).fill('jobs')
      if (await page.getByRole('button', { name: '保存队列配置', exact: true }).isEnabled()) throw Error('retention risk not confirmed')
      await page.getByLabel('确认缩短或重设保留时间可能使已有消息过期', { exact: true }).check()
      rejected = true
      await page.getByRole('button', { name: '保存队列配置', exact: true }).click()
      await page.waitForFunction(async () => (await import('/src/feedback.ts')).toast.value?.kind === 'alert')
      if (await page.getByLabel('消息保留时间（秒）', { exact: true }).inputValue() !== '60') throw Error('permission error discarded draft')
      rejected = false
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/queue-settings-${width}.png`, fullPage: true })
      await page.getByRole('button', { name: '保存队列配置', exact: true }).click()
      await page.getByRole('button', { name: '队列设置', exact: true }).waitFor()
      const updated = writes.at(-1).body
      if (!updated.confirmRetentionLoss || updated.settings.delivery_paused !== true || updated.settings.message_retention_period !== 60 || 'delivery_delay' in updated.settings) throw Error('settings overwrote retained fields')
      await page.getByRole('button', { name: '队列设置', exact: true }).click()
      await page.getByRole('combobox', { name: /^投递状态/ }).selectOption('resume')
      await page.getByLabel('输入完整队列名称确认', { exact: true }).fill('jobs')
      unknown = true
      await page.getByRole('button', { name: '保存队列配置', exact: true }).click()
      await page.getByRole('button', { name: '只读核验', exact: true }).waitFor()
      await page.getByLabel('输入完整队列名称确认', { exact: true }).fill('jobs')
      unknown = false
      await page.getByRole('button', { name: '只读核验', exact: true }).click()
      await page.getByRole('button', { name: '队列设置', exact: true }).waitFor()
      if (!writes.at(-1).path.endsWith('/resolve') || writes.at(-2).body.settings.delivery_paused !== false) throw Error('unknown operation replay or false lost')
      blocked = true
      await page.getByRole('button', { name: '删除预览', exact: true }).click()
      await page.getByText('历史版本仍引用此队列', { exact: true }).waitFor()
      if (await page.getByRole('button', { name: '删除队列', exact: true }).isEnabled()) throw Error('blocked deletion enabled')
      blocked = false
      await page.getByRole('button', { name: '重新扫描引用', exact: true }).click()
      await page.getByLabel('确认删除队列及全部消息', { exact: true }).check()
      await page.getByLabel('输入完整队列名称确认', { exact: true }).fill('jobs')
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().right <= innerWidth && node.getBoundingClientRect().left >= 0))
      if (!fits) throw Error('queue management overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/queue-delete-${width}.png`, fullPage: true })
      await page.getByRole('button', { name: '删除队列', exact: true }).click()
      await page.getByText('当前账号暂无队列', { exact: true }).waitFor()
      if (writes.at(-1).body.confirmDataLoss !== true || 'settings' in writes.at(-1).body) throw Error('deletion confirmation lost')
      results.push({ width, create: true, settings: true, permissionRetry: true, retentionGuard: true, readOnlyRecovery: true, deleteGuard: true, fits })
    }
    if (errors.length) throw Error(JSON.stringify(errors))
    return { results, mockSubmissions: writes.length, errors }
  } finally { await context.close() }
}
