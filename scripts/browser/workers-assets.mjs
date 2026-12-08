export default async function workersAssets(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1280, height: 900 } });
  const view = await context.newPage(), errors = [], calls = [], layouts = [];
  view.setDefaultTimeout(8000); view.on('pageerror', error => errors.push(error.message));
  const name = 'assets-fixture', check = (ok, message) => { if (!ok) throw Error(message); };
  const worker = { name, fingerprint: 'f'.repeat(64), hasModules: true, hasAssets: true, compatibilityDate: '2026-01-01', compatibilityFlags: [], bindings: [{ name: 'ASSETS', type: 'assets', sensitive: true }] };
  let mode = 'success', seq = 0, zipFailure = false;
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (path.endsWith('/edit')) return send({ worker, source: 'export default {}', moduleName: 'index.js', versionId: 'version-1', deploymentId: 'deployment-1', fingerprint: 'e'.repeat(64), revision: 1, bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] } });
    if (path === 'apps/worker-assets/preview') {
      check(request.url().endsWith('root=dist') && request.headers()['content-type'].startsWith('multipart/form-data'), 'ZIP root or upload protocol missing');
      if (zipFailure) return send({ error: { code: 'invalid_input', message: 'fixture ZIP error' } }, 400);
      return send({ files: [{ name: 'index.html', content: 'Zml4dHVyZQ==' }, { name: 'assets/app.js', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] });
    }
    check(request.method() === 'POST' && (path.endsWith('/workers') || path.endsWith('/update')), `Unexpected request ${path}`);
    const body = request.postDataJSON(); calls.push({ path, body });
    check(request.headers()['idempotency-key'], 'Mutation missing idempotency key');
    if (mode === 'http-failed') return send({ error: { code: 'cloudflare_api', message: 'fixture request error' } }, 503);
    return send({ taskId: String(++seq).padStart(24, '0'), kind: path.endsWith('/update') ? 'apps.worker.update' : 'apps.worker.create', targetId: 'account:legacy', state: mode === 'queued' ? 'queued' : 'succeeded', result: { assetsAccepted: !!body.assets }, startedAt: new Date().toISOString() }, 202);
  });
  await view.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }));
  const choose = async (names, directory = false) => {
    await view.locator(`.worker-assets-input input${directory ? '[webkitdirectory]' : '[type=file][multiple]:not([webkitdirectory])'}`).evaluate((input, { names, directory }) => {
      const data = new DataTransfer();
      for (const name of names) {
        const file = new File(['fixture'], name.split('/').at(-1));
        if (directory) Object.defineProperty(file, 'webkitRelativePath', { value: `dist/${name}` });
        data.items.add(file);
      }
      input.files = data.files; input.dispatchEvent(new Event('change', { bubbles: true }));
    }, { names, directory });
  };
  const zip = () => view.locator('.worker-assets-input input[accept]').evaluate(input => {
    const data = new DataTransfer(); data.items.add(new File([new Uint8Array([80, 75, 3, 4])], 'assets.zip', { type: 'application/zip' }));
    input.files = data.files; input.dispatchEvent(new Event('change', { bubbles: true }));
  });
  const layout = async label => {
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 900 });
      await view.getByLabel('HTML 路径', { exact: true }).scrollIntoViewIfNeeded();
      const result = await view.evaluate(() => {
        const container = document.querySelector('.worker-assets-config');
        const checkbox = document.querySelector('.worker-assets-input input[type=checkbox]').getBoundingClientRect();
        return { width: innerWidth, scroll: document.documentElement.scrollWidth, configFits: container.scrollWidth <= container.clientWidth, checkboxFits: checkbox.width === 18 && checkbox.height === 18 };
      });
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v031-workers-assets-${label}-${width}.png` });
      check(result.scroll <= width && result.configFits && result.checkboxFits, `Assets overflow ${label} ${JSON.stringify(result)}`); layouts.push(result);
    }
  };
  try {
    await view.goto(`${baseURL}/`);
    await view.evaluate(async () => {
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js');
      const { default: Create } = await import('/src/components/WorkerCreateDialog.vue');
      const { default: Update } = await import('/src/components/WorkerUpdatePane.vue');
      const { default: Dialog } = await import('/src/components/EditorDialog.vue');
      const state = reactive({ view: 'create', tasks: [], closed: false, finished: 0 }); window.__workerAssets = state;
      const onChanged = task => { if (task) state.tasks = [task, ...state.tasks]; };
      createApp({ render: () => state.view === 'create' ? state.closed ? null : h(Create, { accountId: 'legacy', tasks: state.tasks, onChanged, onClose: () => { state.closed = true; } }) : h(Dialog, { title: 'Worker 静态资源', wide: true }, () => h(Update, { accountId: 'legacy', workerName: 'assets-fixture', tasks: state.tasks, onChanged, onFinished: () => { state.finished++; } })) }).mount('#app');
    });
    await view.getByLabel('Worker 名称', { exact: true }).fill(name);
    await view.getByLabel('再次输入名称确认', { exact: true }).fill(name);
    await view.getByLabel('Module JavaScript', { exact: true }).fill('export default {}');
    await view.getByLabel('上传静态资源', { exact: true }).check();
    check(await view.getByRole('button', { name: '创建并部署', exact: true }).isDisabled(), 'Empty assets permitted deployment');
    await choose(['index.html', `assets/${'long-path-'.repeat(12)}app.js`], true);
    await view.getByText('index.html', { exact: true }).waitFor();
    await view.getByLabel('未找到资源', { exact: true }).selectOption('single-page-application');
    await view.getByLabel('优先运行 Worker', { exact: true }).check();
    await choose(['.env']);
    await view.locator('.worker-assets-input .error-notice').waitFor();
    check(await view.getByText('index.html', { exact: true }).count() === 1 && calls.length === 0, 'Invalid file discarded draft or submitted deployment');
    await layout('create');
    mode = 'http-failed'; await view.getByRole('button', { name: '创建并部署', exact: true }).click();
    await view.waitForFunction(() => !document.querySelector('button.primary').disabled);
    check(await view.getByText('index.html', { exact: true }).count() === 1, 'HTTP failure lost assets');
    mode = 'success'; await view.getByRole('button', { name: '创建并部署', exact: true }).click();
    await view.waitForFunction(() => window.__workerAssets.closed);
    const created = calls.at(-1).body;
    check(created.assets.artifact.files.length === 2 && created.assets.binding === 'ASSETS' && created.assets.config.run_worker_first && created.assets.config.not_found_handling === 'single-page-application', 'Create assets payload missing config or files');
    await view.evaluate(() => { window.__workerAssets.view = 'update'; });
    await view.getByRole('tab', { name: '静态资源', exact: true }).click();
    await view.getByText('当前静态资源保持不变', { exact: true }).waitFor();
    await view.getByLabel('输入完整名称确认立即部署', { exact: true }).fill(name);
    check(await view.getByRole('button', { name: '更新并部署', exact: true }).isDisabled(), 'Unchanged update enabled');
    await view.getByLabel('替换静态资源', { exact: true }).check();
    check(await view.getByLabel('资源绑定名称', { exact: true }).getAttribute('readonly') !== null, 'Existing asset binding could be silently renamed');
    check(await view.getByRole('button', { name: '更新并部署', exact: true }).isDisabled(), 'Empty replacement enabled');
    await view.getByLabel('ZIP 内产物根目录', { exact: true }).fill('dist');
    await zip(); await view.getByText('assets/app.js', { exact: true }).waitFor();
    zipFailure = true; await zip(); await view.locator('.worker-assets-input .error-notice').waitFor();
    check(await view.getByText('assets/app.js', { exact: true }).count() === 1, 'Failed ZIP discarded prior assets');
    await view.getByLabel('HTML 路径', { exact: true }).selectOption('drop-trailing-slash');
    await layout('update');
    mode = 'queued'; await view.getByRole('button', { name: '更新并部署', exact: true }).click();
    await view.waitForFunction(() => window.__workerAssets.tasks[0]?.state === 'queued');
    check(await view.getByLabel('替换静态资源', { exact: true }).isDisabled(), 'Queued deployment permitted editing');
    const updated = calls.at(-1).body;
    check(updated.assets.artifact.files.length === 2 && updated.assets.config.html_handling === 'drop-trailing-slash' && !updated.source && !updated.bundle && updated.fingerprint === 'e'.repeat(64), 'Asset-only update changed code or omitted identity');
    await view.evaluate(() => { const state = window.__workerAssets; state.tasks = state.tasks.map(task => ({ ...task, state: 'succeeded' })); });
    await view.waitForFunction(() => window.__workerAssets.finished === 1);
    await view.getByLabel('替换静态资源', { exact: true }).uncheck();
    await view.getByRole('tab', { name: '代码', exact: true }).click();
    await view.locator('textarea.worker-source').fill('export default { fetch() { return new Response("new") } }');
    mode = 'success'; await view.getByRole('button', { name: '更新并部署', exact: true }).click();
    await view.waitForFunction(() => window.__workerAssets.finished === 2);
    check(!calls.at(-1).body.assets && calls.at(-1).body.source, 'Code-only update replaced assets');
    check(errors.length === 0, errors.join('\n'));
    return { mutations: calls.length, layouts, errors };
  } finally { await context.close(); }
}
