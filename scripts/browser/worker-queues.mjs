export default async function workerQueues(browserPage, { baseURL = 'http://127.0.0.1:19659', screenshotDir, delayed = false } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], submitted = [], results = [], now = new Date().toISOString(), id = 'b'.repeat(32), nextID = 'd'.repeat(32)
  let denied = false, reads = 0, seq = 0
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  const worker = { name: 'producer', hasModules: true, hasAssets: false, compatibilityDate: '2026-01-01', compatibilityFlags: [], scriptSettings: {}, bindings: [{ name: 'JOBS', type: 'queue', queueName: 'jobs', queueEditable: true }, { name: 'EXTENDED', type: 'queue', queueName: 'extended', queueEditable: false }, { name: 'KEY', type: 'secret_text', sensitive: true }] }
  const bundle = { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] }
  const receipt = { buildId: 'e'.repeat(24), params: { sourceId: 'a'.repeat(64), target: 'workers', root: '.', config: 'wrangler.json', environment: '', entry: 'index.js', output: '', command: '', compatibilityDate: '2026-01-01', compatibilityFlags: [], install: false, queues: [{ name: 'JOBS', queueName: 'next-jobs' }] }, review: [], artifactSha256: 'f'.repeat(64), createdAt: now }
  if (delayed) { worker.bindings[0].deliveryDelay = 300; receipt.params.queues[0].deliveryDelay = 0 }
  await page.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('?')[0]
    let result = {}, status = 200
    if (path.endsWith('/queues')) {
      if (request.method() !== 'GET' || !request.url().endsWith('provider=workers')) throw Error('queue mutation or wrong provider')
      reads++
      if (denied) { status = 403; result = { error: { code: 'upstream_error', message: 'fixture queue permission denied' } } }
      else result = { items: [{ queue_id: id, queue_name: 'jobs' }, { queue_id: nextID, queue_name: 'next-jobs' }], checkedAt: now }
    } else if (path.endsWith('/edit')) result = { worker, source: 'export default {}', moduleName: 'index.js', versionId: 'version-current', deploymentId: 'deployment-current', fingerprint: 'f'.repeat(64), revision: 1, bundle }
    else if (path.includes('/history/')) result = { bundle, entry: { versionId: 'version-old' }, settings: { compatibility_date: '2026-01-01', bindings: [{ name: 'JOBS', type: 'queue', queue_name: 'next-jobs', ...(delayed ? { delivery_delay: 60 } : {}) }, { name: 'EXTENDED', type: 'queue', queue_name: 'extended', remote: true }, { name: 'KEY', type: 'secret_text' }] } }
    else if (path.endsWith('/source-build/status')) result = { ready: true, message: 'fixture executor ready' }
    else if (path.includes('/source-build/results/')) result = { receipt, bundle }
    else if (request.method() === 'POST') {
      submitted.push({ path, body: request.postDataJSON() }); status = 202
      result = { taskId: (++seq).toString(16).padStart(24, '0'), state: 'succeeded', kind: path.endsWith('/update') ? 'apps.worker.update' : 'apps.worker.create', startedAt: now, finishedAt: now, result: {} }
    }
    await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
  })
  async function mount(mode, history = false) {
    await page.evaluate(async ({ mode, history, receipt }) => {
      document.getElementById('app').__vue_app__?.unmount()
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
      const { default: Create } = await import('/src/components/WorkerCreateDialog.vue')
      const { default: Update } = await import('/src/components/WorkerUpdatePane.vue')
      const { default: Dialog } = await import('/src/components/EditorDialog.vue')
      const state = reactive({ closed: false, tasks: [{ taskId: receipt.buildId, kind: 'apps.source.build', state: 'succeeded', startedAt: receipt.createdAt, result: { sourceBuild: receipt, artifactReady: true } }] })
      createApp({ render() {
        const props = { accountId: 'legacy', tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks] }, onClose: () => state.closed = true, onFinished: () => state.closed = true }
        return state.closed ? h('div') : mode === 'create' ? h(Create, props) : h(Dialog, { title: 'Worker 代码与配置', wide: true }, { default: () => h(Update, { ...props, workerName: 'producer', ...(history ? { snapshotId: '1'.repeat(24), restoreConfig: true } : {}) }) })
      } }).mount('#app')
    }, { mode, history, receipt })
  }
  try {
    await page.goto(baseURL)
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      await mount('create')
      await page.getByLabel('Worker 名称', { exact: true }).fill('producer')
      await page.getByLabel('再次输入名称确认', { exact: true }).fill('producer')
      await page.getByLabel('Module JavaScript', { exact: true }).fill('export default {}')
      await page.getByRole('button', { name: '添加队列绑定', exact: true }).click()
      await page.getByLabel('队列绑定名称', { exact: true }).fill('JOBS')
      await page.getByLabel('目标队列', { exact: true }).selectOption(id)
      if (delayed) {
        await page.getByLabel('队列投递延迟模式', { exact: true }).selectOption('override')
        await page.getByLabel('队列投递延迟秒数', { exact: true }).fill('86401')
        await page.waitForFunction(() => [...document.querySelectorAll('button')].find(node => node.textContent.includes('创建并部署'))?.disabled)
        await page.getByLabel('队列投递延迟秒数', { exact: true }).fill('0')
      }
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/queues-create-${width}.png`, fullPage: true })
      await page.getByRole('button', { name: '创建并部署', exact: true }).click()
      await page.getByRole('dialog').waitFor({ state: 'detached' })
      const created = submitted.at(-1).body
      if (created.bindings.length !== 1 || created.bindings[0].type !== 'queue' || created.bindings[0].queueName !== 'jobs' || created.bindings[0].queueId !== id) throw Error('creation lost queue identity')
      if (delayed && created.bindings[0].deliveryDelay !== 0 || !delayed && Object.hasOwn(created.bindings[0], 'deliveryDelay')) throw Error('creation confused zero and default')
      await mount('update')
      await page.getByRole('tab', { name: 'Queues', exact: true }).click()
      const row = page.locator('.queue-binding-row').first(), extended = page.locator('.queue-binding-row').nth(1)
      if (await extended.getByLabel('队列绑定操作', { exact: true }).isEnabled()) throw Error('extended queue editable')
      denied = true
      await row.getByLabel('队列绑定操作', { exact: true }).selectOption('set')
      await page.getByText('队列列表尚未更新', { exact: true }).waitFor()
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('producer')
      if (await page.getByRole('button', { name: '更新并部署', exact: true }).isEnabled()) throw Error('denied queue allowed update')
      denied = false
      await page.getByRole('button', { name: '刷新队列列表', exact: true }).click()
      await row.getByLabel('目标队列', { exact: true }).selectOption(nextID)
      if (delayed) {
        if (await row.getByLabel('队列投递延迟秒数', { exact: true }).inputValue() !== '300') throw Error('current delay not loaded')
        await row.getByLabel('队列投递延迟秒数', { exact: true }).fill('60')
      }
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().right <= innerWidth && node.getBoundingClientRect().left >= 0))
      if (!fits) throw Error('queue editor overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/queues-update-${width}.png`, fullPage: true })
      await page.getByRole('button', { name: '更新并部署', exact: true }).click()
      await page.waitForFunction(() => !document.querySelector('.queue-binding-row'))
      const updated = submitted.at(-1).body
      if (updated.queues.length !== 1 || updated.queues[0].queueId !== nextID || updated.queues[0].queueName !== 'next-jobs' || updated.bindings.length || updated.resources.length || updated.source || updated.bundle) throw Error('queue-only update changed other fields')
      if (delayed && updated.queues[0].deliveryDelay !== 60) throw Error('update lost producer delay')
      await mount('update', true)
      await page.getByRole('tab', { name: 'Queues', exact: true }).click()
      await page.waitForFunction(id => document.querySelector('.queue-binding-target select')?.value === id, nextID)
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('producer')
      await page.getByRole('button', { name: '更新并部署', exact: true }).click()
      await page.waitForFunction(() => !document.querySelector('.queue-binding-row'))
      if (submitted.at(-1).body.queues[0].queueId !== nextID || submitted.at(-1).body.queues.length !== 1) throw Error('history failed fresh ID resolution')
      if (delayed && submitted.at(-1).body.queues[0].deliveryDelay !== 60) throw Error('history lost producer delay')
      if (delayed) for (const delay of ['0', 'default']) {
        await mount('update')
        await page.getByRole('tab', { name: 'Queues', exact: true }).click()
        const row = page.locator('.queue-binding-row').first()
        await row.getByLabel('队列绑定操作', { exact: true }).selectOption('set')
        await page.waitForFunction(id => document.querySelector('.queue-binding-target select')?.value === id, id)
        if (delay === 'default') await row.getByLabel('队列投递延迟模式', { exact: true }).selectOption('default')
        else await row.getByLabel('队列投递延迟秒数', { exact: true }).fill(delay)
        await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('producer')
        await page.getByRole('button', { name: '更新并部署', exact: true }).click()
        await page.waitForFunction(() => !document.querySelector('.queue-binding-row'))
        const input = submitted.at(-1).body
        if (input.queues[0].queueId !== id || input.queues[0].queueName !== 'jobs' || input.source || input.bundle || delay === 'default' && Object.hasOwn(input.queues[0], 'deliveryDelay') || delay === '0' && input.queues[0].deliveryDelay !== 0) throw Error('delay-only update changed identity or confused omission')
      }
      await mount('update')
      await page.getByRole('tab', { name: 'Queues', exact: true }).click()
      await page.locator('.queue-binding-row').first().getByLabel('队列绑定操作', { exact: true }).selectOption('delete')
      await page.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('producer')
      await page.getByRole('button', { name: '更新并部署', exact: true }).click()
      await page.waitForFunction(() => !document.querySelector('.queue-binding-row'))
      if (JSON.stringify(submitted.at(-1).body.queues) !== JSON.stringify([{ name: 'JOBS', action: 'delete' }])) throw Error('unbind not explicit')
      for (const selected of [false, true]) {
        await mount('create')
        await page.getByLabel('Worker 名称', { exact: true }).fill('producer')
        await page.getByLabel('再次输入名称确认', { exact: true }).fill('producer')
        await page.getByRole('tab', { name: '多模块产物', exact: true }).click()
        await page.getByRole('button', { name: '源码构建', exact: true }).click()
        await page.getByLabel('最近构建').selectOption(receipt.buildId)
        const checkbox = page.getByLabel('同时载入队列生产者绑定', { exact: true })
        await checkbox.waitFor()
        if (await checkbox.isChecked()) throw Error('source queue opt-in defaults to enabled')
        if (selected) await checkbox.check()
        await page.getByRole('button', { name: '载入产物与兼容配置', exact: true }).click()
        if (selected) await page.waitForFunction(id => document.querySelector('.queue-binding-target select')?.value === id, nextID)
        else if (await page.locator('.queue-binding-row').count()) throw Error('unselected source queues changed draft')
        await page.getByRole('button', { name: '创建并部署', exact: true }).click()
        await page.getByRole('dialog').waitFor({ state: 'detached' })
        const built = submitted.at(-1).body
        if (!built.bundle || built.sourceBuildId !== receipt.buildId || built.bindings.length !== (selected ? 1 : 0) || selected && built.bindings[0].queueId !== nextID) throw Error('source binding event lost or accidentally enabled')
        if (delayed && selected && built.bindings[0].deliveryDelay !== 0) throw Error('source zero delay not preserved')
      }
      results.push({ width, fits, create: true, update: true, history: true, unbind: true, deniedRecovery: true, sourceOptIn: true, producerDelay: delayed, delayOnly: delayed })
    }
    if (errors.length) throw Error(errors.join('; '))
    return { results, simulatedSubmissions: submitted.length, queueReads: reads, cloudWrites: 0, errors }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}\n${JSON.stringify({ errors, reads, submitted })}`) }
  finally { await context.close() }
}
