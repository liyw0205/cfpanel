export default async function sourceQueueConsumers(browserPage, { baseURL = 'http://127.0.0.1:19699', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], writes = [], checks = [], now = new Date().toISOString(), queueID = 'b'.repeat(32), deadID = 'c'.repeat(32), consumerID = 'd'.repeat(32), fingerprint = 'f'.repeat(64)
  const queue = { queue_id: queueID, queue_name: 'jobs', fingerprint, created_on: now, settings: {}, settingsEditable: true, producers: [], consumers: [], consumers_total_count: 0 }
  const source = { queueName: 'jobs', deadLetterQueue: 'dead', settings: { batch_size: 20, max_retries: 0, max_wait_time_ms: 0, max_concurrency: null } }
  let consumers = [], denied = false, missing = false, seq = 0
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('?')[0]
    let status = 200, result = {}
    if (path.endsWith('/auth/state')) result = { setupRequired: true }
    else if (request.method() === 'GET') {
      if (path.endsWith('/workers/consumer')) result = { worker: { name: 'consumer', fingerprint, bindings: [], readable: true, editable: true, compatibilityDate: '2026-01-01' }, record: { status: 'ready', revision: 1, fingerprint, ownership: 'adopted', buildSource: { receipt: { buildId: 'a'.repeat(24), params: { target: 'workers', queueConsumers: [source, { queueName: 'missing', settings: {} }] }, wrangler: '4.171.1' }, environment: 'production', recordedAt: now } } }
      else if (path.endsWith('/operations')) result = { items: [], owned: [] }
      else if (path.endsWith('/consumer-targets')) result = { workers: [{ name: 'consumer' }], queues: [queue, ...missing ? [] : [{ queue_id: deadID, queue_name: 'dead', settings: {} }]] }
      else if (path.endsWith('/consumers')) result = { queue, items: consumers, checkedAt: now }
      else result = { items: [queue], checkedAt: now }
    } else if (path.endsWith('/workers/consumer/refresh')) {
      result = { taskId: (++seq).toString(16).padStart(24, '0'), kind: 'apps.worker.refresh', automatic: true, state: 'succeeded', startedAt: now, result: {} }; status = 202
    } else {
      if (!path.includes('/consumers') || request.method() !== 'POST' || !request.headers()['idempotency-key']) throw Error('unexpected non-consumer write or missing idempotency key')
      const body = request.postDataJSON(); writes.push({ path, body })
      if (denied) { status = 403; result = { error: { code: 'upstream_error', message: 'fixture source consumer denied' } } }
      else {
        consumers = [{ consumer_id: consumerID, ...body.configuration, fingerprint: 'e'.repeat(64), editable: true }]
        result = { taskId: (++seq).toString(16).padStart(24, '0'), kind: path.endsWith('/consumers') ? 'apps.queues.consumer.create' : 'apps.queues.consumer.update', state: 'succeeded', startedAt: now, result: { consumerVerified: true, queue } }; status = 202
      }
    }
    await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
  })
  async function mount() {
    await page.evaluate(async () => {
      document.getElementById('app').__vue_app__?.unmount()
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
      const { default: Dialog } = await import('/src/components/WorkerDetailsDialog.vue')
      window.sourceConsumerState = reactive({ tasks: [] })
      createApp({ render: () => h(Dialog, { accountId: 'legacy', workerName: 'consumer', tasks: window.sourceConsumerState.tasks, onChanged: task => { if (task) window.sourceConsumerState.tasks = [task, ...window.sourceConsumerState.tasks] } }) }).mount('#app')
    })
    await page.waitForFunction(() => ![...document.querySelectorAll('[role="tab"]')].find(node => node.textContent === '队列消费者')?.disabled)
    await page.getByRole('tab', { name: '队列消费者', exact: true }).click()
    await page.getByRole('button', { name: '管理队列 jobs 消费者', exact: true }).waitFor()
    await page.waitForFunction(() => !document.querySelector('[aria-label="管理队列 jobs 消费者"]')?.disabled)
    if (await page.getByRole('button', { name: '管理队列 missing 消费者', exact: true }).isEnabled()) throw Error('missing source queue enabled')
    await page.getByRole('button', { name: '管理队列 jobs 消费者', exact: true }).click()
    await page.getByRole('button', { name: '载入源码消费者', exact: true }).waitFor()
    await page.waitForFunction(() => !document.querySelector('[aria-label="刷新消费者"]')?.disabled)
  }
  async function confirm() {
    await page.getByLabel('确认消费者变更影响消息投递，已暂停其他配置修改', { exact: true }).check()
    await page.getByLabel('输入完整队列名称确认消费者操作', { exact: true }).fill('jobs')
    const risk = page.getByLabel('确认无死信队列、更换死信或减少重试可能丢失失败消息', { exact: true })
    if (await risk.count()) await risk.check()
  }
  async function fits() {
    return await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && document.querySelectorAll('dialog[open]').length === 1 && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().right <= innerWidth && node.getBoundingClientRect().left >= 0))
  }
  try {
    await page.goto(baseURL)
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 }); consumers = []; denied = missing = false
      const before = writes.length
      await mount()
      if (!await fits()) throw Error('queue consumer navigation nested dialogs or overflow')
      if (writes.length !== before) throw Error('source inspection wrote cloud state')
      missing = true
      await page.getByRole('button', { name: '载入源码消费者', exact: true }).click()
      await page.waitForFunction(async () => (await import('/src/feedback.ts')).toast.value?.kind === 'alert')
      if (await page.getByRole('button', { name: '创建消费者', exact: true }).count()) throw Error('missing dead letter silently removed')
      missing = false
      await page.getByRole('button', { name: '载入源码消费者', exact: true }).click()
      await page.getByRole('button', { name: '创建消费者', exact: true }).waitFor()
      if (writes.length !== before || await page.getByLabel('输入完整队列名称确认消费者操作', { exact: true }).inputValue()) throw Error('source loading wrote or accepted confirmation')
      if (await page.getByRole('button', { name: '创建消费者', exact: true }).isEnabled()) throw Error('source import bypassed confirmation')
      if (await page.getByLabel('并发模式', { exact: true }).inputValue() !== 'automatic' || await page.getByLabel('最大重试', { exact: true }).inputValue() !== '0' || await page.getByLabel('消费者类型', { exact: true }).isEnabled() || await page.getByLabel('消费 Worker', { exact: true }).isEnabled()) throw Error('source draft identity or settings lost')
      await confirm()
      if (!await fits()) throw Error('source consumer draft overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/source-consumer-${width}.png`, fullPage: true })
      denied = true
      await page.getByRole('button', { name: '创建消费者', exact: true }).click()
      await page.waitForFunction(() => !document.querySelector('.queue-consumers button[type="submit"]')?.disabled)
      if (await page.getByLabel('最大重试', { exact: true }).inputValue() !== '0') throw Error('failed source draft cleared')
      denied = false
      await page.getByRole('button', { name: '创建消费者', exact: true }).click()
      await page.getByRole('button', { name: `编辑消费者 ${consumerID}`, exact: true }).waitFor()
      if (writes.at(-1).body.configuration.settings.max_concurrency !== null || writes.at(-1).body.deadLetterId !== deadID) throw Error('source submission settings or dead letter lost')
      consumers[0].settings = { batch_size: 99, max_retries: 8, retry_delay: 50 }
      await page.getByRole('button', { name: '刷新消费者', exact: true }).click()
      await page.waitForFunction(() => !document.querySelector('[aria-label="刷新消费者"]')?.disabled)
      await page.getByRole('button', { name: '载入源码消费者', exact: true }).click()
      await page.getByRole('button', { name: '保存消费者配置', exact: true }).waitFor()
      if (await page.getByLabel('重试延迟（秒）', { exact: true }).inputValue()) throw Error('source replacement merged old setting')
      await confirm(); await page.getByRole('button', { name: '保存消费者配置', exact: true }).click()
      await page.getByRole('button', { name: `编辑消费者 ${consumerID}`, exact: true }).waitFor()
      if (!writes.at(-1).path.endsWith('/update') || !writes.at(-1).body.fingerprint || 'retry_delay' in writes.at(-1).body.configuration.settings) throw Error('source did not use complete confirmed update')
      consumers = [{ consumer_id: consumerID, type: 'http_pull', settings: {}, editable: true, fingerprint }]
      await page.getByRole('button', { name: '刷新消费者', exact: true }).click()
      await page.getByText('队列已关联其他 Worker 或 HTTP 消费者', { exact: true }).waitFor()
      if (await page.getByRole('button', { name: '载入源码消费者', exact: true }).isEnabled() || await page.getByRole('button', { name: `编辑消费者 ${consumerID}`, exact: true }).isEnabled() || await page.getByRole('button', { name: `解除消费者 ${consumerID}`, exact: true }).isEnabled()) throw Error('source context permitted other consumer overwrite')
      if (!await fits()) throw Error('conflict status overflow')
      await page.getByRole('button', { name: '关闭', exact: true }).click()
      await page.getByRole('tab', { name: '队列消费者', exact: true }).waitFor()
      checks.push({ width, sourceQueueDiscovery: true, missingTargetsBlocked: true, explicitDraftOnly: true, confirmedCreate: true, completeUpdate: true, failurePreserved: true, conflictingConsumerReadOnly: true, singleDialog: true, fits: true })
    }
    if (errors.length) throw Error(JSON.stringify(errors))
    return { checks, simulatedSubmissions: writes.length, cloudWrites: 0, pageErrors: errors }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}\n${JSON.stringify({ errors, writes })}`) }
  finally { await context.close() }
}
