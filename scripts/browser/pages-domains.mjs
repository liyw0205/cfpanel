export default async function pagesDomains(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1280, height: 900 } });
  const view = await context.newPage(), errors = [], calls = [], sizes = [];
  view.setDefaultTimeout(8000);
  view.on('pageerror', error => errors.push(error.message));
  const name = 'fixture-pages', now = new Date().toISOString();
  let sequence = 0, tasks = [], failRefresh = false, lostAttach = false, asyncRetry = false, domainMiss = true, record;
  const project = { id: 'project-fixture', name, subdomain: 'fixture-unique.pages.dev', productionBranch: 'main', domains: ['fixture-unique.pages.dev'], source: 'direct_upload', hasFunctions: false, functionsKnown: true, fingerprint: 'f'.repeat(64), environments: { production: { variables: [], bindingCounts: {} }, preview: { variables: [], bindingCounts: {} } } };
  record = { profileId: 'legacy', accountId: 'a'.repeat(32), name, provider: 'pages', ownership: 'adopted', status: 'ready', revision: 1, fingerprint: project.fingerprint, pages: { kind: 'adopt', projectId: project.id, productionBranch: 'main' } };
  const domain = (name, status = 'pending') => ({ id: name, domainId: name, name, status, createdAt: now, fingerprint: 'd'.repeat(64), verificationStatus: status, validationStatus: status });
  let domains = [domain('old.example.com', 'active')];
  const check = (ok, reason) => { if (!ok) throw Error(reason); };
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (value, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) });
    if (request.method() === 'GET') {
      if (path.endsWith('/domains')) return send({ items: domainMiss ? [] : domains, record, cacheMiss: domainMiss, stale: domainMiss, checkedAt: now });
      if (path.endsWith(`/${name}`)) return send({ project, record, checkedAt: now, stale: false, cacheMiss: false });
      throw Error(`Unexpected GET ${path}`);
    }
    const body = request.postDataJSON(), action = path.split('/').at(-1);
    calls.push({ action, body });
    if (action === 'refresh' && failRefresh) return send({ error: { code: 'cloudflare_api', message: 'fixture refresh error' } }, 503);
    let result = { name }, state = 'succeeded';
    if (action === 'refresh') domainMiss = false;
    else {
      check(body.revision === record.revision, 'Record revision not current');
      check(body.confirmName === name, 'Project name confirmation missing');
      if (action !== 'acknowledge') check(body.projectFingerprint === project.fingerprint, 'Project fingerprint missing');
      if (action === 'attach') {
        domains.push(domain(body.hostname)); result.activationPending = true;
        if (lostAttach) { record.pagesDomainIntent = { action, hostname: body.hostname, taskId: 'unknown', accepted: false }; result.verifyRequired = true; state = 'partial'; }
      } else if (action === 'detach' || action === 'retry') {
        check(body.confirmHostname === body.hostname && body.fingerprint === 'd'.repeat(64), 'Hostname confirmation or identity missing');
        if (action === 'detach') domains = domains.filter(item => item.name !== body.hostname);
      } else if (action === 'acknowledge') { delete record.pagesDomainIntent; }
      else throw Error(`Unexpected operation ${path}`);
      record = { ...record, revision: record.revision + 1 };
    }
    const task = { taskId: String(++sequence).padStart(24, '0'), kind: `apps.pages.domains.${action}`, state: action === 'retry' && asyncRetry ? 'queued' : state, targetId: 'account:legacy', startedAt: new Date().toISOString(), finishedAt: now, result, automatic: body.automatic };
    tasks = [task, ...tasks]; return send(task, 202);
  });
  await view.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }));
  try {
    await view.goto(`${baseURL}/`);
    await view.evaluate(async name => {
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js');
      const { default: Pane } = await import('/src/components/PagesDetailsDialog.vue');
      const { default: Toast } = await import('/src/components/ToastHost.vue');
      const state = reactive({ tasks: [], open: true }); window.__domainState = state;
      createApp({ render: () => [state.open ? h(Pane, { accountId: 'legacy', projectName: name, tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks]; }, onClose: () => { state.open = false; } }) : null, h(Toast)] }).mount('#app');
    }, name);
    await view.getByRole('tab', { name: '域名', exact: true }).click();
    await view.getByRole('link', { name: 'old.example.com', exact: true }).waitFor();
    check(calls.length === 1 && calls[0].body.automatic, 'Initial domain listing did not auto-refresh');
    await view.getByRole('button', { name: '添加域名', exact: true }).click();
    await view.getByLabel('完整域名', { exact: true }).fill('site.example.com');
    await view.getByRole('button', { name: '确认添加', exact: true }).click();
    await view.getByRole('link', { name: 'site.example.com', exact: true }).waitFor();
    check(await view.getByText('待验证 · DNS：待验证 · 证书：待验证', { exact: true }).count() === 1, 'Pending activation was not distinguished');
    check(await view.getByRole('link', { name: 'old.example.com', exact: true }).count() === 1, 'Attach erased old domain');
    await view.getByText('fixture-unique.pages.dev', { exact: true }).waitFor();
    await view.getByRole('button', { name: '解除 site.example.com 绑定', exact: true }).click();
    check(await view.getByRole('button', { name: '确认解除绑定', exact: true }).isDisabled(), 'Delete was enabled without hostname confirmation');
    await view.getByLabel('输入域名确认', { exact: true }).fill('site.example.com');
    await view.getByRole('button', { name: '确认解除绑定', exact: true }).click();
    await view.getByRole('link', { name: 'site.example.com', exact: true }).waitFor({ state: 'hidden' });
    // A queued task must finish from the shared task stream, not only a fast response.
    asyncRetry = true;
    await view.getByRole('button', { name: '重新验证 old.example.com', exact: true }).click();
    await view.getByLabel('输入域名确认', { exact: true }).fill('old.example.com');
    await view.getByRole('button', { name: '确认重新验证', exact: true }).click();
    check(await view.getByRole('button', { name: '添加域名', exact: true }).isDisabled(), 'In-flight mutation did not block another mutation');
    await view.waitForFunction(() => window.__domainState.tasks.some(task => task.kind === 'apps.pages.domains.retry' && task.state === 'queued'));
    tasks[0] = { ...tasks[0], state: 'succeeded' };
    await view.evaluate(tasks => { window.__domainState.tasks = tasks; }, tasks);
    await view.getByRole('button', { name: '确认重新验证', exact: true }).waitFor({ state: 'hidden' });
    asyncRetry = false;
    failRefresh = true;
    await view.getByRole('button', { name: '刷新 Pages 域名', exact: true }).click();
    await view.getByText('域名状态暂未更新，可重新刷新；详情见日志。', { exact: true }).waitFor();
    check(await view.getByRole('link', { name: 'old.example.com', exact: true }).count() === 1, 'Failed read erased last good domain');
    check(await view.locator('.error-notice').count() === 0, 'Historical error permanently displayed in domain pane');
    if (await view.getByRole('button', { name: '关闭提示', exact: true }).count()) await view.getByRole('button', { name: '关闭提示', exact: true }).click();
    failRefresh = false;
    await view.getByRole('button', { name: '刷新 Pages 域名', exact: true }).click();
    await view.getByText('域名状态暂未更新，可重新刷新；详情见日志。', { exact: true }).waitFor({ state: 'hidden' });
    lostAttach = true;
    await view.getByRole('button', { name: '添加域名', exact: true }).click();
    await view.getByLabel('完整域名', { exact: true }).fill('unknown.example.com');
    await view.getByRole('button', { name: '确认添加', exact: true }).click();
    await view.getByText('unknown.example.com 的添加结果待核验。', { exact: true }).waitFor();
    check(await view.getByRole('tab', { name: '部署', exact: true }).isDisabled(), 'Pending domain did not protect deployment');
    check(await view.getByRole('button', { name: '添加域名', exact: true }).isDisabled(), 'Unknown domain mutation enabled replay');
    await view.getByRole('button', { name: '核对并接受当前状态', exact: true }).click();
    await view.getByLabel('输入 Pages 名称确认', { exact: true }).fill(name);
    await view.getByRole('button', { name: '确认当前状态', exact: true }).click();
    await view.getByText('unknown.example.com 的添加结果待核验。', { exact: true }).waitFor({ state: 'hidden' });
    check(calls.filter(call => call.action === 'attach' && call.body.hostname === 'unknown.example.com').length === 1, 'Acknowledge replayed mutation');
    domains.push(domain(`long-subdomain-${'a'.repeat(40)}.example.com`));
    await view.getByRole('button', { name: '刷新 Pages 域名', exact: true }).click();
    await view.getByRole('link', { name: `long-subdomain-${'a'.repeat(40)}.example.com`, exact: true }).waitFor();
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 900 });
      await view.getByRole('button', { name: '添加域名', exact: true }).click();
      await view.getByLabel('完整域名', { exact: true }).fill(`long-subdomain-${'a'.repeat(40)}.example.com`);
      sizes.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialog: document.querySelector('dialog').getBoundingClientRect().width })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v023-pages-domains-${width}.png` });
      const overlaps = await view.locator('.worker-domain-list li').evaluateAll(items => items.some(item => { const text = item.querySelector('a').getBoundingClientRect(), buttons = item.querySelector('.row').getBoundingClientRect(); return text.right > buttons.left && text.bottom > buttons.top && text.top < buttons.bottom; }));
      check(!overlaps, 'Hostname overlapped domain controls');
      await view.getByRole('button', { name: '取消域名操作', exact: true }).click();
    }
    check(sizes.every(size => size.scroll <= size.width && size.dialog <= size.width), 'Mobile layout overflow');
    check(errors.length === 0, `Browser errors: ${errors.join('; ')}`);
    return { calls: calls.map(call => ({ action: call.action, automatic: call.body.automatic })), sizes, errors };
  } finally { await context.close(); }
}
