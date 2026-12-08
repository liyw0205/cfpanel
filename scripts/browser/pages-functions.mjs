export default async function pagesFunctions(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1280, height: 900 } });
  const view = await context.newPage(), calls = [], errors = [], sizes = [];
  view.setDefaultTimeout(8000);
  view.on('pageerror', error => errors.push(error.message));
  const name = 'fixture-pages', now = new Date().toISOString(), check = (ok, why) => { if (!ok) throw Error(why); };
  const project = { id: 'project-1', name, productionBranch: 'main', source: 'direct_upload', hasFunctions: true, functionsKnown: true, domains: [], fingerprint: 'f'.repeat(64), environments: {
    production: { compatibilityDate: '2026-01-01', variables: [], bindingCounts: {} },
    preview: { compatibilityDate: '2025-01-01', variables: [], bindingCounts: {} },
  } };
  let record = { profileId: 'legacy', accountId: 'a'.repeat(32), provider: 'pages', name, ownership: 'adopted', status: 'ready', revision: 1, pages: { kind: 'adopt', projectId: project.id, productionBranch: 'main' } };
  let sequence = 0, mode = 'queued', archiveFailed = false, deployment, submitted;
  const files = names => names.map(name => ({ name, content: name === '_routes.json' ? 'eyJ2ZXJzaW9uIjoxLCJpbmNsdWRlIjpbIi8qIl0sImV4Y2x1ZGUiOltdfQ==' : name.endsWith('.js') ? 'ZXhwb3J0IGRlZmF1bHQge30=' : 'Zml4dHVyZQ==' }));
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (value, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) });
    if (request.method() === 'GET') {
      check(path.endsWith(`/${name}`), `Unexpected GET ${path}`);
      return send({ project, record, deployment, checkedAt: now, cacheMiss: false, stale: false });
    }
    if (path.endsWith('/pages-artifact/preview')) {
      check(request.url().endsWith('root=dist') && request.headers()['content-type'].startsWith('multipart/form-data'), 'ZIP root or multipart missing');
      if (archiveFailed) return send({ error: { code: 'pages_input', message: 'fixture ZIP failure' } }, 422);
      return send({ files: files(['index.html', '_worker.js/index.js', '_worker.js/settings.json', '_routes.json']) });
    }
    const body = request.postDataJSON(), action = path.split('/').at(-1);
    calls.push({ action, body });
    let state = 'succeeded', result = { name };
    if (action === 'deploy') {
      check(body.revision === record.revision && body.fingerprint === project.fingerprint && body.confirmName === name, 'Identity confirmation missing');
      check(body.artifact.files.some(file => file.name === '_worker.js' || file.name === '_worker.js/index.js'), 'Static upload overwrote Functions');
      check(!body.deployment_configs && !body.bindings, 'Deployment rewrote project config');
      submitted = body;
      record = { ...record, revision: record.revision + 1, status: mode === 'queued' ? 'deploying' : mode === 'partial' ? 'unknown' : 'ready', pages: { kind: 'deploy', projectId: project.id, productionBranch: 'main', deploymentId: `deployment-${sequence + 1}`, environment: body.environment, branch: body.branch, usesFunctions: true } };
      deployment = { id: record.pages.deploymentId, environment: body.environment, url: 'https://fixture.pages.dev', latest_stage: { name: 'deploy', status: 'success' }, uses_functions: true };
      state = mode === 'queued' ? 'queued' : mode === 'partial' ? 'partial' : 'succeeded';
      result = { ...result, deploymentVerified: state === 'succeeded', verifyRequired: state === 'partial' };
    } else if (action === 'refresh') record = { ...record, status: 'ready' };
    else throw Error(`Unexpected write ${path}`);
    return send({ taskId: String(++sequence).padStart(24, '0'), kind: `apps.pages.${action}`, targetId: 'account:legacy', state, result, startedAt: new Date().toISOString(), automatic: body.automatic }, 202);
  });
  await view.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }));
  const choose = async (names, directory = false) => {
    const input = view.locator(directory ? 'input[webkitdirectory]' : 'input[type=file][multiple]:not([webkitdirectory])');
    await input.evaluate((element, { names, directory }) => {
      const data = new DataTransfer();
      for (const name of names) {
        const content = name === '_routes.json' ? '{"version":1,"include":["/*"],"exclude":[]}' : name.endsWith('.js') ? 'export default {}' : 'fixture';
        const file = new File([content], name.split('/').at(-1));
        if (directory) Object.defineProperty(file, 'webkitRelativePath', { value: `dist/${name}` });
        data.items.add(file);
      }
      element.files = data.files; element.dispatchEvent(new Event('change', { bubbles: true }));
    }, { names, directory });
  };
  const zip = () => view.locator('input[type=file][accept]').evaluate(input => {
    const data = new DataTransfer(); data.items.add(new File([new Uint8Array([80, 75, 3, 4])], 'pages.zip', { type: 'application/zip' }));
    input.files = data.files; input.dispatchEvent(new Event('change', { bubbles: true }));
  });
  try {
    await view.goto(`${baseURL}/`);
    await view.evaluate(async name => {
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js');
      const { default: Pane } = await import('/src/components/PagesDetailsDialog.vue');
      const { default: Toast } = await import('/src/components/ToastHost.vue');
      const state = reactive({ tasks: [] }); window.__pagesFunctionsState = state;
      createApp({ render: () => [h(Pane, { accountId: 'legacy', projectName: name, tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks]; } }), h(Toast)] }).mount('#app');
    }, name);
    await view.getByRole('tab', { name: '部署', exact: true }).click();
    await choose(['index.html']);
    await view.getByText('index.html', { exact: true }).waitFor();
    await view.getByLabel('输入完整名称确认部署').fill(name);
    check(await view.getByRole('button', { name: '部署到预览', exact: true }).isDisabled(), 'Static upload enabled on a Functions project');
    await view.getByText('此产物不包含 Functions，不能覆盖当前项目。', { exact: true }).waitFor();
    await choose(['index.html', '_worker.js', '_routes.json']);
    await view.getByText('_worker.js', { exact: true }).waitFor();
    check(await view.getByRole('button', { name: '部署到预览', exact: true }).isEnabled(), 'Valid single Functions entry blocked');
    await choose(['_worker.ts']);
    await view.locator('.error-notice').waitFor();
    check(await view.getByText('_worker.js', { exact: true }).count() === 1, 'Invalid input discarded prior artifact');
    check(calls.length === 0, 'File selection wrote to Cloudflare');
    const longModule = `_worker.js/lib/${'long-path-'.repeat(12)}module.mjs`;
    await choose(['index.html', '_worker.js/index.js', longModule, '_worker.js/a.wasm', '_routes.json'], true);
    await view.getByText('_worker.js/index.js', { exact: true }).waitFor();
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 900 });
      await view.getByRole('button', { name: '部署到预览', exact: true }).scrollIntoViewIfNeeded();
      const size = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth }));
      check(size.scroll <= width, `Horizontal overflow at ${width}`); sizes.push(size);
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v026-pages-functions-${width}.png` });
    }
    await view.getByRole('button', { name: '部署到预览', exact: true }).click();
    check(submitted.branch === 'preview' && submitted.environment === 'preview' && submitted.artifact.files.length === 5, 'Module directory preview payload incorrect');
    await view.getByRole('tab', { name: '项目', exact: true }).waitFor();
    record.status = 'ready';
    await view.evaluate(() => { const state = window.__pagesFunctionsState; state.tasks = state.tasks.map(task => ({ ...task, state: 'succeeded', result: { name: 'fixture-pages', deploymentVerified: true } })); });
    await view.getByText(deployment.id, { exact: true }).waitFor();
    await view.getByRole('tab', { name: '部署', exact: true }).click();
    await view.getByLabel('ZIP 内产物根目录').fill('dist');
    await zip();
    await view.getByText('_worker.js/settings.json', { exact: true }).waitFor();
    archiveFailed = true; await zip();
    await view.locator('.error-notice').waitFor();
    check(await view.getByText('_worker.js/settings.json', { exact: true }).count() === 1, 'Failed ZIP discarded prior artifact');
    mode = 'partial';
    await view.getByRole('group', { name: '部署环境' }).getByRole('button', { name: '生产', exact: true }).click();
    await view.getByLabel('输入完整名称确认部署').fill(name);
    await view.getByRole('button', { name: '部署到生产', exact: true }).click();
    await view.getByRole('button', { name: '接受当前状态', exact: true }).waitFor();
    check(submitted.branch === 'main' && submitted.environment === 'production', 'Production branch incorrect');
    check(await view.getByRole('tab', { name: '部署', exact: true }).isDisabled(), 'Unknown deployment can be replayed');
    await view.getByRole('button', { name: '刷新 Pages 状态', exact: true }).click();
    await view.getByRole('button', { name: '解除本机管理', exact: true }).waitFor();
    check(calls.filter(call => call.action === 'deploy').length === 2, 'Read-only reconciliation replayed deployment');
    project.hasFunctions = false; project.functionsKnown = false;
    await view.getByRole('button', { name: '刷新 Pages 状态', exact: true }).click();
    await view.getByText('Pages Functions：状态待确认', { exact: true }).waitFor();
    await view.getByRole('tab', { name: '部署', exact: true }).click();
    await choose(['index.html']);
    await view.getByText('index.html', { exact: true }).waitFor();
    await view.getByLabel('输入完整名称确认部署').fill(name);
    check(await view.getByRole('button', { name: '部署到生产', exact: true }).isDisabled(), 'Unknown project accepted static upload');
    await choose(['_worker.js']); await view.getByText('_worker.js', { exact: true }).waitFor();
    check(await view.getByRole('button', { name: '部署到生产', exact: true }).isEnabled(), 'Unknown project blocks complete Functions artifact');
    project.source = 'github';
    await view.getByRole('button', { name: '刷新 Pages 状态', exact: true }).click();
    await view.getByRole('tab', { name: '项目', exact: true }).click();
    await view.getByText('github', { exact: true }).waitFor();
    check(await view.getByRole('tab', { name: '部署', exact: true }).isDisabled(), 'Git integration allowed Direct Upload');
    check(errors.length === 0, `Browser errors: ${errors.join(', ')}`);
    return { deployments: calls.filter(call => call.action === 'deploy').length, requests: calls.length, sizes, errors };
  } finally { await context.close(); }
}
