export default async function pagesConfig(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1280, height: 900 } });
  const view = await context.newPage(), calls = [], errors = [], sizes = [];
  view.setDefaultTimeout(8000);
  view.on('pageerror', error => errors.push(error.message));
  const name = 'fixture-pages', now = new Date().toISOString(), check = (ok, why) => { if (!ok) throw Error(why); };
  const env = variables => ({ compatibilityDate: '2026-12-01', compatibilityFlags: ['nodejs_compat'], variables, bindingCounts: { kv_namespaces: 1 }, wranglerManaged: false });
  const project = { id: 'project-1', name, productionBranch: 'main', source: 'direct_upload', domains: ['fixture.pages.dev'], hasFunctions: false, functionsKnown: true, fingerprint: 'f'.repeat(64), environments: {
    production: env([{ name: 'PROD', type: 'plain_text', value: 'production-original', editable: true }]),
    preview: env([{ name: 'KEEP', type: 'plain_text', value: 'preview-original', editable: true }, { name: 'SECRET', type: 'secret_text', editable: true }, { name: 'EXT', type: 'extension', editable: false }]),
  } };
  let record = { profileId: 'legacy', accountId: 'a'.repeat(32), provider: 'pages', name, ownership: 'adopted', status: 'ready', revision: 1, pages: { kind: 'adopt', projectId: project.id, productionBranch: 'main' } };
  let sequence = 0, queued = true, lost = false, failRefresh = false, configMiss = true, tasks = [];
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (value, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) });
    if (request.method() === 'GET') {
      if (path.endsWith('/domains')) return send({ items: [], record, checkedAt: now, cacheMiss: false, stale: false });
      if (path.endsWith('/config') && configMiss) return send({ record, cacheMiss: true, stale: true });
      if (path.endsWith('/config') || path.endsWith(`/${name}`)) return send({ project, record, checkedAt: now, cacheMiss: false, stale: false });
      throw Error(`Unexpected GET ${path}`);
    }
    const body = request.postDataJSON(), action = path.endsWith('/config') ? 'save' : path.split('/').at(-1);
    calls.push({ action, body });
    if (action === 'refresh' && failRefresh) return send({ error: { code: 'cloudflare_api', message: 'fixture historical error' } }, 503);
    let state = 'succeeded', result = { name };
    if (action === 'save') {
      check(body.revision === record.revision && body.fingerprint === project.fingerprint && body.confirmName === name, 'Missing identity confirmation');
      const selected = project.environments[body.environment];
      for (const item of body.variables) {
        selected.variables = selected.variables.filter(value => value.name !== item.name);
        if (item.action === 'set') selected.variables.push({ name: item.name, type: item.type, ...(item.type === 'plain_text' ? { value: item.value } : {}), editable: true });
      }
      if (body.compatibilityDate) selected.compatibilityDate = body.compatibilityDate;
      if (body.compatibilityFlags) selected.compatibilityFlags = body.compatibilityFlags;
      record = { ...record, revision: record.revision + 1 };
      if (lost) { record.pagesConfigIntent = { environment: body.environment, secretWrite: true, accepted: false, taskId: 'unknown' }; state = 'partial'; result.verifyRequired = true; }
      else { result.configSaved = true; result.requiresDeployment = true; if (queued) state = 'queued'; }
    } else if (action === 'acknowledge') {
      check(body.confirmName === name && body.revision === record.revision && body.fingerprint === project.fingerprint, 'Missing acknowledgement identity');
      delete record.pagesConfigIntent; record.revision++;
    } else if (action === 'refresh') configMiss = false;
    else throw Error(`Unexpected mutation ${path}`);
    const task = { taskId: String(++sequence).padStart(24, '0'), kind: action === 'refresh' ? 'apps.pages.refresh' : `apps.pages.config.${action}`, targetId: 'account:legacy', state, result, startedAt: new Date().toISOString(), automatic: body.automatic };
    tasks = [task, ...tasks]; return send(task, 202);
  });
  await view.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }));
  try {
    await view.goto(`${baseURL}/`);
    await view.evaluate(async name => {
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js');
      const { default: Pane } = await import('/src/components/PagesDetailsDialog.vue');
      const { default: Toast } = await import('/src/components/ToastHost.vue');
      const state = reactive({ tasks: [] }); window.__pagesConfigState = state;
      createApp({ render: () => [h(Pane, { accountId: 'legacy', projectName: name, tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks]; } }), h(Toast)] }).mount('#app');
    }, name);
    await view.getByRole('tab', { name: '配置', exact: true }).click();
    const rows = view.locator('.pages-variable-row');
    await rows.nth(0).getByLabel('变量名称', { exact: true }).waitFor();
    check(calls.length === 1 && calls[0].body.automatic, 'Empty config cache did not trigger automatic reading');
    check(await rows.nth(2).getByLabel('变量操作', { exact: true }).isDisabled(), 'Unknown variable editable');
    await rows.nth(1).getByLabel('变量操作', { exact: true }).selectOption('set');
    await rows.nth(1).getByLabel('新值', { exact: true }).fill('fixture-secret');
    await view.getByRole('button', { name: '添加变量', exact: true }).click();
    await rows.nth(3).getByLabel('变量名称', { exact: true }).fill('NEW');
    await rows.nth(3).getByLabel('新值', { exact: true }).fill('new-preview');
    await view.getByLabel('修改兼容设置', { exact: true }).check();
    await view.getByLabel('兼容日期', { exact: true }).fill('2026-12-07');
    await view.getByLabel('兼容标记', { exact: true }).fill('');
    await view.getByRole('group', { name: '配置环境' }).getByRole('button', { name: '生产', exact: true }).click();
    check(await rows.nth(0).getByLabel('变量名称', { exact: true }).inputValue() === 'PROD', 'Environment not switched');
    await rows.nth(0).getByLabel('变量操作', { exact: true }).selectOption('set');
    await rows.nth(0).getByLabel('新值', { exact: true }).fill('production-draft');
    await view.getByRole('group', { name: '配置环境' }).getByRole('button', { name: '预览', exact: true }).click();
    check(await rows.nth(1).getByLabel('新值', { exact: true }).inputValue() === 'fixture-secret', 'Switch erased environment draft');
    check(await view.getByRole('button', { name: '保存预览配置', exact: true }).isDisabled(), 'Save without name confirmation');
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 900 });
      await view.getByRole('button', { name: '保存预览配置', exact: true }).scrollIntoViewIfNeeded();
      const size = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth }));
      check(size.scroll <= size.width, `Horizontal overflow at ${width}`); sizes.push(size);
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v024-pages-config-${width}.png` });
    }
    await view.getByLabel('输入完整项目名称确认保存', { exact: true }).fill(name);
    await view.getByRole('button', { name: '保存预览配置', exact: true }).click();
    check(await rows.nth(1).getByLabel('新值', { exact: true }).inputValue() === '', 'Accepted request retained Secret draft');
    check(await view.getByRole('tab', { name: '域名', exact: true }).isDisabled(), 'Queued write did not lock competing controls');
    const first = calls.find(item => item.action === 'save');
    check(first.body.environment === 'preview' && first.body.variables.length === 2 && !first.body.variables.some(item => ['KEEP', 'EXT', 'PROD'].includes(item.name)) && first.body.compatibilityFlags.length === 0, 'PATCH did not isolate changes');
    tasks[0] = { ...tasks[0], state: 'succeeded' };
    await view.evaluate(tasks => { window.__pagesConfigState.tasks = tasks; }, tasks);
    await view.getByText('配置已保存，新部署后生效；现有部署未改变。', { exact: true }).waitFor();
    check(project.environments.production.variables[0].value === 'production-original', 'Preview save changed production');
    queued = false; failRefresh = true;
    await rows.nth(0).getByLabel('变量操作', { exact: true }).selectOption('set');
    await rows.nth(0).getByLabel('新值', { exact: true }).fill('retained-draft');
    await view.getByRole('button', { name: '重新读取 Pages 配置', exact: true }).click();
    await view.getByText('配置暂未更新，草稿已保留；详情见日志。', { exact: true }).waitFor();
    check(await rows.nth(0).getByLabel('新值', { exact: true }).inputValue() === 'retained-draft', 'Failed read erased draft');
    check(await view.locator('.pages-config-pane .error-notice').count() === 0, 'Historical error permanently displayed');
    failRefresh = false;
    await view.getByRole('button', { name: '重新读取 Pages 配置', exact: true }).click();
    await view.getByText('配置暂未更新，草稿已保留；详情见日志。', { exact: true }).waitFor({ state: 'hidden' });
    lost = true;
    const secretIndex = await rows.evaluateAll(items => items.findIndex(item => item.querySelector('input').value === 'SECRET'));
    const secretRow = rows.nth(secretIndex);
    await secretRow.getByLabel('变量操作', { exact: true }).selectOption('set');
    await secretRow.getByLabel('新值', { exact: true }).fill('lost-secret');
    await view.getByLabel('输入完整项目名称确认保存', { exact: true }).fill(name);
    await view.getByRole('button', { name: '保存预览配置', exact: true }).click();
    await view.getByText(/Secret 提交响应未确认/).waitFor();
    check(await view.getByRole('tab', { name: '部署', exact: true }).isDisabled(), 'Unknown Secret did not protect deployments');
    const count = calls.filter(item => item.action === 'save').length;
    await view.getByRole('button', { name: '重新读取 Pages 配置', exact: true }).click();
    check(calls.filter(item => item.action === 'save').length === count, 'Refresh replayed Secret write');
    await view.getByRole('button', { name: '核对并接受当前配置', exact: true }).click();
    check(await view.getByRole('button', { name: '确认当前配置', exact: true }).isDisabled(), 'Acknowledgement lacked explicit confirmation');
    await view.getByLabel('已核对远端配置，接受当前状态，不重新提交变更', { exact: true }).check();
    await view.getByLabel('输入 Pages 名称确认', { exact: true }).fill(name);
    await view.getByRole('button', { name: '确认当前配置', exact: true }).click();
    await view.getByText(/Secret 提交响应未确认/).waitFor({ state: 'hidden' });
    check(calls.filter(item => item.action === 'save').length === count, 'Acknowledgement replayed Secret');
    check(errors.length === 0, errors.join('\n'));
    return { calls: calls.map(item => item.action), sizes, errors };
  } finally { await context.close(); }
}
