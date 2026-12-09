export default async function workerDOClasses(browserPage, { baseURL = 'http://127.0.0.1:19579', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], submitted = [], results = []
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  let seq = 0, outcome = 'failed'
  try {
    await page.route('**/api/**', async route => {
      let result = {}, status = 200
      const request = route.request()
      if (request.method() === 'POST') {
        submitted.push(request.postDataJSON())
        status = 202
        result = { taskId: (++seq).toString(16).padStart(24, '0'), kind: 'apps.worker.create', state: outcome, error: outcome === 'failed' ? 'fixture creation failed' : undefined, result: outcome === 'partial' ? { verifyRequired: true } : {} }
      }
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
    })
    await page.goto(baseURL)
    async function mount() {
      await page.evaluate(async () => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Create } = await import('/src/components/WorkerCreateDialog.vue')
        const state = reactive({ tasks: [], closed: false })
        createApp({ render() { return state.closed ? h('div') : h(Create, { accountId: 'legacy', tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks] }, onClose: () => state.closed = true }) } }).mount('#app')
      })
      await page.getByLabel('Worker 名称', { exact: true }).fill('rooms')
      await page.getByLabel('再次输入名称确认', { exact: true }).fill('rooms')
      await page.getByLabel('Module JavaScript', { exact: true }).fill('export class $ChatRoom {}\nexport default {}')
      await page.getByRole('button', { name: '添加 DO 类', exact: true }).click()
      await page.getByLabel('新类的绑定名称', { exact: true }).fill('ROOM')
      await page.getByLabel('导出的 DO 类名', { exact: true }).fill('$ChatRoom')
    }
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      await mount()
      const submit = page.getByRole('button', { name: '创建并部署', exact: true })
      await page.getByRole('button', { name: '添加 DO 类', exact: true }).click()
      await page.getByLabel('新类的绑定名称', { exact: true }).nth(1).fill('OTHER')
      await page.getByLabel('导出的 DO 类名', { exact: true }).nth(1).fill('$ChatRoom')
      await page.getByText('DO 类名不能重复', { exact: true }).waitFor()
      if (await submit.isEnabled()) throw Error('duplicate class allowed')
      await page.getByRole('button', { name: '移除第 2 个 DO 类', exact: true }).click()
      await page.getByRole('button', { name: '添加', exact: true }).click()
      const variable = page.locator('.worker-binding-editor').first()
      await variable.getByLabel('名称', { exact: true }).fill('ROOM')
      await variable.getByLabel('值', { exact: true }).fill('fixture')
      await page.getByText('DO 绑定名称重复或与其他配置冲突', { exact: true }).waitFor()
      if (await submit.isEnabled()) throw Error('variable/class binding collision allowed')
      await variable.getByLabel('名称', { exact: true }).fill('TITLE')
      const classInput = page.getByLabel('导出的 DO 类名', { exact: true })
      await classInput.fill('Room' + 'x'.repeat(124))
      if (!await submit.isEnabled()) throw Error('128 character class refused')
      await classInput.fill('$ChatRoom')
      await submit.scrollIntoViewIfNeeded()
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.getBoundingClientRect().right <= innerWidth && node.getBoundingClientRect().left >= 0))
      if (!fits) throw Error('create dialog overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v056-do-classes-${width}.png`, fullPage: true })
      outcome = 'failed'
      await submit.click()
      await page.getByRole('alert').waitFor()
      if (await classInput.inputValue() !== '$ChatRoom' || await page.getByLabel('新类的绑定名称', { exact: true }).inputValue() !== 'ROOM') throw Error('failure erased class draft')
      outcome = 'succeeded'
      await submit.click()
      await page.getByRole('dialog').waitFor({ state: 'detached' })
      const body = submitted.at(-1)
      if (body.durableObjectClasses?.length !== 1 || body.durableObjectClasses[0].name !== 'ROOM' || body.durableObjectClasses[0].className !== '$ChatRoom' || body.bindings.length !== 1 || body.bindings[0].name !== 'TITLE') throw Error('class metadata/ordinary binding lost')
      await mount()
      outcome = 'partial'
      await page.getByRole('button', { name: '创建并部署', exact: true }).click()
      await page.getByRole('dialog').waitFor({ state: 'detached' })
      results.push({ width, fits, conflictBlocked: true, longClass: true, draftRetained: true, creation: true, unknownNotRetried: true })
    }
    if (errors.length) throw Error(errors.join('; '))
    return { results, simulatedSubmissions: submitted.length, errors }
  } catch (cause) {
    throw Error(`${cause.message}\n${await page.locator('body').innerText()}`)
  } finally { await context.close() }
}
