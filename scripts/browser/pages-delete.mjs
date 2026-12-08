export default async function pagesDelete(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1280, height: 900 } });
  const view = await context.newPage(), errors = [], calls = [], sizes = [];
  view.setDefaultTimeout(8000); view.on('pageerror', error => errors.push(error.message));
  const name = 'fixture-pages', now = new Date().toISOString(), fingerprint = 'd'.repeat(64);
  let sequence = 0, record, cacheMiss = true, outcome = 'present', failRefresh = false, mode = 'unknown', tasks = [];
  const project = { id: 'project-1', name, createdAt: now, subdomain: 'fixture-unique.pages.dev', productionBranch: 'main', domains: ['fixture-unique.pages.dev', 'old.example.com'], source: 'github', hasFunctions: true, functionsKnown: true, fingerprint: 'f'.repeat(64), environments: { production: { variables: [], bindingCounts: { kv_namespaces: 1 }, resources: [{ name: 'PERSISTENT_KV', type: 'kv_namespace', resource: 'a'.repeat(32) }] }, preview: { variables: [], bindingCounts: { d1_databases: 1, r2_buckets: 1 }, resources: [{ name: 'DATABASE', type: 'd1', resource: '11111111-1111-4111-8111-111111111111' }, { name: 'IMAGES', type: 'r2_bucket', resource: `long-persistent-bucket-${'a'.repeat(32)}` }] } } };
  record = { profileId: 'legacy', accountId: 'a'.repeat(32), provider: 'pages', name, status: 'ready', ownership: 'adopted', revision: 1, fingerprint: project.fingerprint, pages: { kind: 'adopt', projectId: project.id, productionBranch: 'main' } };
  const preview = () => ({ project, domains: [{ id: 'domain-1', name: 'old.example.com', domainId: 'binding-1', status: 'active', fingerprint, createdAt: now }], fingerprint });
  const check = (condition, message) => { if (!condition) throw Error(message); };
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
    if (request.method() === 'GET') {
      if (path.endsWith('/deletion')) return send({ preview: cacheMiss || outcome === 'absent' ? undefined : preview(), record, outcome, cacheMiss, stale: cacheMiss, checkedAt: now });
      if (path.endsWith(`/${name}`)) return send({ project, record, cacheMiss: false, stale: false, checkedAt: now });
      throw Error(`Unexpected GET ${path}`);
    }
    const body = request.postDataJSON(), action = path.split('/').at(-1);
    calls.push({ action, body });
    if (action === 'refresh' && failRefresh) return send({ error: { code: 'cloudflare_api', message: 'fixture error detail should not stick' } }, 503);
    let state = 'succeeded', result = { name };
    if (action === 'refresh') { cacheMiss = false; if (outcome === 'absent') { record = undefined; result.deleted = true; } }
    else {
      check(body.confirmName === name && body.revision === record.revision && body.fingerprint === fingerprint, 'Confirmation/revision/fingerprint missing');
      record = { ...record, revision: record.revision + 1 };
      if (action === 'delete') {
        record.pagesDeleteIntent = { projectId: project.id, taskId: String(sequence + 1).padStart(24, '0'), fingerprint, startedAt: now };
        if (mode === 'queued') state = 'queued';
        else if (mode === 'success') { record = undefined; outcome = 'absent'; result.deleted = true; }
        else { state = 'partial'; result.verifyRequired = true; }
      } else if (action === 'acknowledge') { delete record.pagesDeleteIntent; result.remoteChanged = false; }
      else throw Error(`Unexpected action ${path}`);
    }
    const task = { taskId: String(++sequence).padStart(24, '0'), kind: action === 'delete' ? 'apps.pages.delete' : `apps.pages.deletion.${action}`, state, targetId: 'account:legacy', startedAt: new Date().toISOString(), finishedAt: now, result, automatic: body.automatic };
    tasks = [task, ...tasks]; return send(task, 202);
  });
  await view.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }));
  try {
    await view.goto(`${baseURL}/`);
    await view.evaluate(async name => {
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js');
      const { default: Pane } = await import('/src/components/PagesDetailsDialog.vue');
      const { default: Toast } = await import('/src/components/ToastHost.vue');
      const state = reactive({ tasks: [], open: true }); window.__pagesDeleteState = state;
      createApp({ render: () => [state.open ? h(Pane, { accountId: 'legacy', projectName: name, tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks]; }, onClose: () => { state.open = false; } }) : null, h(Toast)] }).mount('#app');
    }, name);
    await view.getByRole('tab', { name: '删除', exact: true }).click();
    await view.getByText('old.example.com', { exact: true }).waitFor();
    check(calls.length === 1 && calls[0].body.automatic, 'Delete preview did not load automatically');
    check(await view.getByRole('button', { name: '确认删除远端 Pages', exact: true }).isDisabled(), 'Missing confirmation allowed deletion');
    await view.getByLabel('输入完整名称确认删除', { exact: true }).fill(name);
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 900 });
      await view.locator('.editor-body').evaluate(el => { el.scrollTop = 0; });
      const size = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialog: document.querySelector('dialog').getBoundingClientRect().width })); sizes.push(size);
      check(size.scroll <= size.width && size.dialog <= size.width, 'Deletion layout overflow');
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v027-pages-delete-${width}.png` });
    }
    await view.getByRole('button', { name: '确认删除远端 Pages', exact: true }).click();
    await view.getByText('删除结果待核验。刷新只查询状态，不会再次发送删除请求。', { exact: true }).waitFor();
    check(await view.getByRole('button', { name: '确认删除远端 Pages', exact: true }).count() === 0, 'Unknown result permitted replay');
    check(await view.getByRole('tab', { name: '配置', exact: true }).isDisabled(), 'Deletion did not protect config');
    failRefresh = true;
    await view.getByRole('button', { name: '刷新 Pages 删除预览与远端状态', exact: true }).click();
    await view.getByText('本次核对未完成，可重新刷新；详情见日志。', { exact: true }).waitFor();
    check(await view.getByText('old.example.com', { exact: true }).count() === 1, 'Failure erased last good preview');
    check(await view.locator('.error-notice').count() === 0, 'Historical error stuck on page');
    failRefresh = false; outcome = 'replaced'; project.id = 'project-replacement';
    await view.getByRole('button', { name: '刷新 Pages 删除预览与远端状态', exact: true }).click();
    await view.getByText('删除结果待核验。远端出现了不同 ID 的同名项目，不会继续删除。', { exact: true }).waitFor();
    await view.getByLabel('输入完整名称确认接受', { exact: true }).fill(name);
    await view.getByRole('button', { name: '接受当前状态，不重试删除', exact: true }).click();
    await view.getByText('远端项目身份已变化，需在项目页明确接管当前项目。', { exact: true }).waitFor();
    check(calls.filter(call => call.action === 'delete').length === 1, 'Accept/refresh repeated deletion');
    check(await view.getByRole('button', { name: '确认删除远端 Pages', exact: true }).count() === 0, 'Replacement was adopted implicitly');
    await view.getByRole('tab', { name: '项目', exact: true }).click();
    await view.getByLabel('输入完整名称确认接管', { exact: true }).waitFor();
    // Simulate a separately confirmed adoption, then queued deletion and shared task completion.
    record = { ...record, revision: record.revision + 1, pages: { ...record.pages, projectId: project.id } }; outcome = 'present'; mode = 'queued';
    await view.getByRole('tab', { name: '删除', exact: true }).click();
    await view.getByRole('button', { name: '刷新 Pages 删除预览与远端状态', exact: true }).click();
    await view.getByLabel('输入完整名称确认删除', { exact: true }).fill(name);
    await view.getByRole('button', { name: '确认删除远端 Pages', exact: true }).click();
    check(await view.getByRole('button', { name: '刷新 Pages 删除预览与远端状态', exact: true }).isDisabled(), 'Queued deletion allowed another write');
    record = undefined; outcome = 'absent'; tasks[0] = { ...tasks[0], state: 'succeeded', result: { name, deleted: true, verified: true } };
    await view.evaluate(tasks => { window.__pagesDeleteState.tasks = tasks; }, tasks);
    await view.getByRole('dialog').waitFor({ state: 'hidden' });
    mode = 'success'; outcome = 'present'; cacheMiss = true;
    record = { profileId: 'legacy', accountId: 'a'.repeat(32), provider: 'pages', name, status: 'ready', ownership: 'adopted', revision: 10, fingerprint: project.fingerprint, pages: { kind: 'adopt', projectId: project.id, productionBranch: 'main' } };
    await view.evaluate(() => { window.__pagesDeleteState.open = true; });
    await view.getByRole('tab', { name: '删除', exact: true }).click();
    await view.getByLabel('输入完整名称确认删除', { exact: true }).fill(name);
    await view.getByRole('button', { name: '确认删除远端 Pages', exact: true }).click();
    await view.getByRole('dialog').waitFor({ state: 'hidden' });
    check(errors.length === 0, `Browser errors: ${errors.join('; ')}`);
    return { calls: calls.map(call => ({ action: call.action, automatic: call.body.automatic })), sizes, errors };
  } finally { await context.close(); }
}
