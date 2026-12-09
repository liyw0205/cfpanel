export default async function queueConsumers(browserPage, { baseURL = 'http://127.0.0.1:19699', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], writes = [], results = [], now = new Date().toISOString(), id = 'b'.repeat(32), deadID = 'c'.repeat(32), consumerID = 'd'.repeat(32)
  const queue = { queue_id: id, queue_name: 'jobs', fingerprint: 'f'.repeat(64), settingsEditable: true, created_on: now, settings: {}, producers: [], consumers: [], consumers_total_count: 0 }
  let consumers = [], operations = [], denied = false, unknown = false, delayed = false, seq = 0, reads = 0
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('?')[0]
    let result = {}, status = 200
    if (path.endsWith('/auth/state')) result = { setupRequired: true }
    else if (request.method() === 'GET') {
      if (path.endsWith('/operations')) result = { items: operations, owned: [] }
      else if (path.endsWith('/consumer-targets')) result = { workers: [{ name: 'consumer' }], queues: [queue, { queue_id: deadID, queue_name: 'dead', created_on: now, settings: {} }] }
      else if (path.endsWith('/consumers')) { reads++; if (denied) { status = 403; result = { error: { code: 'upstream_error', message: 'fixture consumer permission denied' } } } else result = { queue, items: consumers, checkedAt: now } }
      else result = { items: [queue], checkedAt: now }
    } else {
      if (request.method() !== 'POST' || !request.headers()['idempotency-key']) throw Error('missing consumer idempotency key')
      const body = request.postDataJSON(); writes.push({ path, body })
      if (denied) { status = 403; result = { error: { code: 'upstream_error', message: 'fixture consumer permission denied' } } }
      else {
        const taskId = (++seq).toString(16).padStart(24, '0')
        let outcome = {}, kind = 'apps.queues.resolve', state = 'succeeded'
        if (path.endsWith('/resolve')) {
          if (body.abandon) { operations = []; outcome = { abandoned: true } }
          else if (body.candidateId) { operations = []; outcome = { consumerVerified: true, accepted: true, queue } }
          else outcome = { intentId: operations[0].taskId, verifyRequired: true, consumerCandidates: consumers }
        } else {
          const action = path.endsWith('/consumers') ? 'create' : path.split('/').at(-1)
          kind = `apps.queues.consumer.${action}`
          if (action === 'delete') { consumers = []; outcome = { consumerDeleted: true, queue } }
          else {
            consumers = [{ consumer_id: consumerID, ...body.configuration, fingerprint: 'e'.repeat(64), editable: true, queue_name: 'jobs', created_on: now }]
            outcome = { consumerVerified: true, queue }
            if (unknown) { operations = [{ taskId, provider: 'workers', action: 'consumer_create', name: 'jobs', queueId: id, status: 'pending', startedAt: now, consumer: { configuration: body.configuration } }]; outcome = { intentId: taskId, verifyRequired: true }; state = 'failed' }
          }
        }
        result = { taskId, state: delayed ? 'queued' : state, kind, startedAt: now, finishedAt: now, result: delayed ? {} : outcome }
        if (delayed) {
          await route.fulfill({ status: 202, contentType: 'application/json', body: JSON.stringify(result) })
          await page.evaluate(({ taskId, kind, state, outcome, now }) => setTimeout(() => { window.consumerState.tasks = [{ taskId, kind, state, startedAt: now, finishedAt: now, result: outcome }, ...window.consumerState.tasks.filter(task => task.taskId !== taskId)] }, 100), { taskId, kind, state, outcome, now })
          return
        }
        status = 202
      }
    }
    await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
  })
  async function mount() {
    await page.evaluate(async () => {
      document.getElementById('app').__vue_app__?.unmount()
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
      const { default: Dialog } = await import('/src/components/QueueManagerDialog.vue')
      window.consumerState = reactive({ tasks: [] })
      createApp({ render: () => h(Dialog, { accountId: 'legacy', provider: 'workers', tasks: window.consumerState.tasks, onChanged: task => { window.consumerState.tasks = [task, ...window.consumerState.tasks.filter(value => value.taskId !== task.taskId)] } }) }).mount('#app')
    })
    await page.getByRole('button', { name: '查看队列 jobs', exact: true }).click()
    await page.getByRole('button', { name: '添加消费者', exact: true }).waitFor()
    await page.waitForFunction(() => !document.querySelector('.queue-consumers button')?.disabled)
  }
  async function confirm() {
    await page.getByLabel('确认消费者变更影响消息投递，已暂停其他配置修改', { exact: true }).check()
    await page.getByLabel('输入完整队列名称确认消费者操作', { exact: true }).fill('jobs')
  }
  async function fits() {
    return await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().right <= innerWidth && node.getBoundingClientRect().left >= 0))
  }
  try {
    await page.goto(baseURL)
    for (const width of [1280, 390]) {
      consumers = []; operations = []; denied = unknown = delayed = false
      await page.setViewportSize({ width, height: 900 }); await mount()
      await page.getByRole('button', { name: '添加消费者', exact: true }).click()
      await page.getByLabel('消费 Worker', { exact: true }).selectOption('consumer')
      await page.getByLabel('并发模式', { exact: true }).selectOption('automatic')
      await page.getByLabel('最大重试', { exact: true }).fill('0')
      await page.getByLabel('最大等待（毫秒）', { exact: true }).fill('0')
      await confirm()
      if (await page.getByRole('button', { name: '创建消费者', exact: true }).isEnabled()) throw Error('message risk bypassed')
      await page.getByLabel('确认无死信队列、更换死信或减少重试可能丢失失败消息', { exact: true }).check()
      if (!await fits()) throw Error('consumer create overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/consumer-create-${width}.png`, fullPage: true })
      denied = true
      await page.getByRole('button', { name: '创建消费者', exact: true }).click()
      await page.waitForFunction(async () => (await import('/src/feedback.ts')).toast.value?.kind === 'alert')
      if (await page.getByLabel('最大重试', { exact: true }).inputValue() !== '0') throw Error('failed consumer draft cleared')
      denied = false; delayed = true
      await page.getByRole('button', { name: '创建消费者', exact: true }).click()
      await page.getByRole('button', { name: `编辑消费者 ${consumerID}`, exact: true }).waitFor()
      const created = writes.at(-1).body
      if (created.configuration.settings.max_concurrency !== null || created.configuration.settings.max_retries !== 0 || created.configuration.settings.max_wait_time_ms !== 0 || !created.confirmMessageLoss || created.queueFingerprint !== queue.fingerprint) throw Error('creation lost automatic/zero/identity')
      if (await page.getByRole('button', { name: '添加消费者', exact: true }).isEnabled()) throw Error('second consumer enabled')
      denied = true
      await page.getByRole('button', { name: '刷新消费者', exact: true }).click()
      await page.waitForFunction(() => !document.querySelector('.queue-consumers [aria-label="刷新消费者"]')?.disabled)
      if (await page.getByRole('button', { name: `编辑消费者 ${consumerID}`, exact: true }).count() !== 1) throw Error('failed refresh cleared list')
      denied = false; delayed = false
      await page.getByRole('button', { name: `编辑消费者 ${consumerID}`, exact: true }).click()
      await page.getByLabel('消费者类型', { exact: true }).selectOption('http_pull')
      await page.getByLabel('可见性超时（毫秒）', { exact: true }).fill('0')
      await page.getByLabel('死信队列', { exact: true }).selectOption(deadID)
      await confirm()
      if (!await fits()) throw Error('consumer update overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/consumer-update-${width}.png`, fullPage: true })
      await page.getByRole('button', { name: '保存消费者配置', exact: true }).click()
      await page.getByRole('button', { name: `解除消费者 ${consumerID}`, exact: true }).waitFor()
      const updated = writes.at(-1).body
      if (updated.configuration.type !== 'http_pull' || updated.configuration.settings.visibility_timeout_ms !== 0 || 'max_concurrency' in updated.configuration.settings || 'max_wait_time_ms' in updated.configuration.settings || 'script_name' in updated.configuration || updated.deadLetterId !== deadID || !updated.fingerprint) throw Error('replacement retained Worker settings')
      await page.getByRole('button', { name: `解除消费者 ${consumerID}`, exact: true }).click(); await confirm()
      await page.getByRole('button', { name: '确认解除消费者', exact: true }).click()
      await page.getByText('暂无消费者', { exact: true }).waitFor()
      if ('configuration' in writes.at(-1).body) throw Error('delete sent replacement configuration')
      await page.getByRole('button', { name: '添加消费者', exact: true }).click()
      await page.getByLabel('消费者类型', { exact: true }).selectOption('http_pull')
      await confirm(); await page.getByLabel('确认无死信队列、更换死信或减少重试可能丢失失败消息', { exact: true }).check()
      unknown = true
      await page.getByRole('button', { name: '创建消费者', exact: true }).click()
      await page.getByRole('button', { name: '只读核验', exact: true }).waitFor()
      await page.getByLabel('输入完整队列名称确认', { exact: true }).fill('jobs')
      await page.getByRole('button', { name: '只读核验', exact: true }).click()
      await page.getByLabel('选择接受的消费者', { exact: true }).selectOption(consumerID)
      if (!await fits()) throw Error('consumer recovery overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/consumer-recovery-${width}.png`, fullPage: true })
      await page.getByRole('button', { name: '接受所选消费者', exact: true }).click()
      await page.getByRole('button', { name: `编辑消费者 ${consumerID}`, exact: true }).waitFor()
      if (!writes.at(-1).path.endsWith('/resolve') || writes.at(-1).body.candidateId !== consumerID || !writes.at(-2).path.endsWith('/resolve')) throw Error('unknown consumer replayed')
      if (await page.getByText('fixture consumer permission denied', { exact: true }).count()) throw Error('raw persistent page error')
      results.push({ width, create: true, completeReplacement: true, removal: true, asyncCompletion: true, failedDraft: true, failedRefreshCache: true, unknownCandidateAcceptance: true, fits: true })
    }
    if (errors.length) throw Error(JSON.stringify(errors))
    return { results, consumerReads: reads, simulatedSubmissions: writes.length, cloudWrites: 0, errors }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}\n${JSON.stringify({ errors, reads, writes })}`) }
  finally { await context.close() }
}
