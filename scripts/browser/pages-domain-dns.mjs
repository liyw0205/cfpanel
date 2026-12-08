export default async function pagesDomainDNS(page, { baseURL = 'http://127.0.0.1:25437', screenshotDir } = {}) {
  const outcomes = [];
  for (const width of [1280, 390]) {
    const context = await page.context().browser().newContext({ viewport: { width, height: 900 } });
    const view = await context.newPage(), errors = [], writes = [];
    view.setDefaultTimeout(8000); view.on('pageerror', error => errors.push(error.message));
    const name = 'fixture-pages', hostname = 'site.example.com', now = new Date().toISOString(), zone = { id: 'b'.repeat(32), name: 'example.com', status: 'active', paused: false };
    const project = { id: 'project-1', name, subdomain: 'actual.pages.dev', productionBranch: 'main', domains: [], source: 'direct_upload', hasFunctions: false, functionsKnown: true, fingerprint: 'f'.repeat(64), environments: { production: { variables: [], bindingCounts: {} }, preview: { variables: [], bindingCounts: {} } } };
    let record = { profileId: 'legacy', accountId: 'a'.repeat(32), name, provider: 'pages', ownership: 'adopted', status: 'ready', revision: 1, fingerprint: project.fingerprint, pages: { kind: 'adopt', projectId: project.id, productionBranch: 'main' } }, sequence = 0, domains = [], records = [], failure = false, queued = false, conflict = false;
    const check = (ok, reason) => { if (!ok) throw Error(reason); };
    await view.route('**/api/**', async route => {
      const request = route.request(), path = request.url().split('/api/')[1].split('?')[0], action = path.split('/').at(-1), body = request.method() === 'GET' ? {} : request.postDataJSON();
      const send = (value, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) });
      if (request.method() === 'GET') {
        if (path.endsWith('/domains')) return send({ items: domains, record, checkedAt: now, cacheMiss: false, stale: false });
        return send({ project, record, checkedAt: now, cacheMiss: false, stale: false });
      }
      let result = { name }, state = 'succeeded';
      if (action === 'preview') {
        check(body.hostname === hostname && ['attach', 'detach', 'continue'].includes(body.action), 'Incorrect lifecycle preview input');
        result.preview = { action: body.action, hostname, target: project.subdomain, projectFingerprint: project.fingerprint, domainFingerprint: domains[0]?.fingerprint || '', revision: record.revision, fingerprint: 'e'.repeat(64), createAllowed: !conflict && records.length === 0, keepAllowed: false, deletable: records.map(item => item.id), dns: { zones: [zone], zone, records: conflict ? [{ id: 'conflict', type: 'TXT', content: 'unrelated' }] : records, pending: [], fingerprint: 'd'.repeat(64) } };
      } else if (action === 'attach' || action === 'detach' || action === 'continue') {
        check(body.revision === record.revision && body.confirmHostname === hostname, 'Missing revision/full hostname confirmation');
        if (action !== 'continue') {
          check(body.dns && body.dns.fingerprint === 'e'.repeat(64) && body.dns.zoneId === zone.id, 'Missing DNS preview confirmation');
          writes.push(`pages:${action}`);
          if (action === 'attach') domains = [{ id: 'binding-1', name: hostname, status: 'pending', fingerprint: 'c'.repeat(64) }]; else { check(body.dns.recordId === records[0].id, 'Deletion not explicitly selected'); domains = []; }
        }
        if (failure) {
          record.pagesDomainIntent = { action, hostname, dns: { operation: 'create', stage: 'dns_ready', target: project.subdomain, zoneId: zone.id } }; state = 'partial'; result.verifyRequired = true; result.pagesVerified = true;
        } else {
          writes.push(`dns:${action === 'detach' ? 'delete' : 'create'}`);
          records = action === 'detach' ? [] : [{ id: 'a'.repeat(32), type: 'CNAME', content: project.subdomain }];
          delete record.pagesDomainIntent; result.dnsVerified = true; result.dnsOperation = action === 'detach' ? 'delete' : 'create'; result.dnsChanged = true;
        }
        record = { ...record, revision: record.revision + 1 };
      } else if (action === 'verify') { delete record.pagesDomainIntent; result.dnsVerified = true; result.dnsOperation = 'create'; }
      else if (action === 'acknowledge') { check(body.confirmName === name, 'Accept missing project confirmation'); delete record.pagesDomainIntent; }
      else if (action !== 'refresh') throw Error(`Unexpected lifecycle action ${path}`);
      const task = { taskId: String(++sequence).padStart(24, '0'), kind: `apps.pages.domains.${path.includes('/lifecycle/') ? 'lifecycle.' : ''}${action}`, state: queued && action === 'attach' ? 'queued' : state, targetId: 'account:legacy', startedAt: now, finishedAt: now, result };
      return send(task, 202);
    });
    await view.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }));
    try {
      await view.goto(`${baseURL}/`);
      await view.evaluate(async name => {
        const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js');
        const { default: Pane } = await import('/src/components/PagesDetailsDialog.vue');
        const { default: Toast } = await import('/src/components/ToastHost.vue');
        const state = reactive({ tasks: [] }); window.__lifecycle = state;
        createApp({ render: () => [h(Pane, { accountId: 'legacy', projectName: name, tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks]; } }), h(Toast)] }).mount('#app');
      }, name);
      await view.getByRole('tab', { name: '域名', exact: true }).click();
      const openAttach = async () => {
        await view.getByRole('button', { name: '添加域名', exact: true }).click();
        await view.getByLabel('完整域名', { exact: true }).fill(hostname);
        await view.getByLabel('同时配置 CNAME', { exact: true }).check();
        await view.getByLabel('DNS 联动区域', { exact: true }).waitFor();
        check(await view.getByRole('button', { name: '确认添加', exact: true }).isDisabled(), 'Unconfirmed combination enabled');
        await view.getByLabel('输入完整域名确认', { exact: true }).fill(hostname);
      };
      await openAttach(); queued = true;
      await view.getByRole('button', { name: '确认添加', exact: true }).click();
      await view.waitForFunction(() => window.__lifecycle.tasks.some(task => task.kind === 'apps.pages.domains.attach' && task.state === 'queued'));
      check(await view.getByRole('button', { name: '添加域名', exact: true }).isDisabled(), 'Queued combination did not lock mutation');
      await view.evaluate(() => { window.__lifecycle.tasks = window.__lifecycle.tasks.map(task => task.state === 'queued' ? { ...task, state: 'succeeded' } : task); }); queued = false;
      await view.getByRole('button', { name: '确认添加', exact: true }).waitFor({ state: 'hidden' });
      await view.getByRole('button', { name: `解除 ${hostname} 绑定`, exact: true }).click();
      await view.getByLabel('同时删除所选 CNAME', { exact: true }).check();
      await view.getByLabel('删除的 CNAME', { exact: true }).waitFor();
      await view.getByLabel('输入域名确认', { exact: true }).fill(hostname);
      check(await view.getByRole('button', { name: '确认解除绑定', exact: true }).isDisabled(), 'Delete without selected record enabled');
      await view.getByLabel('删除的 CNAME', { exact: true }).selectOption(records[0].id);
      await view.getByRole('button', { name: '确认解除绑定', exact: true }).click();
      await view.getByRole('button', { name: '确认解除绑定', exact: true }).waitFor({ state: 'hidden' });
      check(writes.join(',') === 'pages:attach,dns:create,pages:detach,dns:delete', 'Combined sequence wrong');
      failure = true; await openAttach(); await view.getByRole('button', { name: '确认添加', exact: true }).click();
      await view.getByText('Pages 已完成，DNS 尚未完成。', { exact: true }).waitFor();
      failure = false; await view.getByRole('button', { name: '继续 DNS 联动', exact: true }).click();
      await view.getByLabel('DNS 联动区域', { exact: true }).waitFor();
      await view.getByLabel('输入完整域名确认', { exact: true }).fill(hostname);
      await view.getByRole('button', { name: '确认继续 DNS', exact: true }).scrollIntoViewIfNeeded();
      const metrics = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialog: document.querySelector('dialog').getBoundingClientRect().width }));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v033-pages-domain-dns-${width}.png` });
      await view.getByRole('button', { name: '确认继续 DNS', exact: true }).click();
      await view.getByRole('button', { name: '确认继续 DNS', exact: true }).waitFor({ state: 'hidden' });
      check(writes.filter(item => item === 'pages:attach').length === 2 && writes.at(-1) === 'dns:create', 'Continue repeated Pages attach');
      record.pagesDomainIntent = { action: 'attach', hostname, dns: { operation: 'create', stage: 'dns_submitted', target: project.subdomain, zoneId: zone.id } };
      await view.getByRole('button', { name: '刷新 Pages 域名', exact: true }).click();
      await view.getByRole('button', { name: '只读核验 DNS 联动', exact: true }).click();
      await view.getByRole('button', { name: '只读核验 DNS 联动', exact: true }).waitFor({ state: 'hidden' });
      record.pagesDomainIntent = { action: 'attach', hostname, dns: { operation: 'create', stage: 'dns_submitted', target: project.subdomain, zoneId: zone.id } };
      await view.getByRole('button', { name: '刷新 Pages 域名', exact: true }).click();
      await view.getByRole('button', { name: '核对并接受当前状态', exact: true }).click();
      await view.getByLabel('输入 Pages 名称确认', { exact: true }).fill(name);
      await view.getByRole('button', { name: '确认当前状态', exact: true }).click();
      await view.getByRole('button', { name: '确认当前状态', exact: true }).waitFor({ state: 'hidden' });
      domains = []; records = []; conflict = true;
      await view.getByRole('button', { name: '刷新 Pages 域名', exact: true }).click();
      await openAttach();
      check(await view.getByRole('button', { name: '确认添加', exact: true }).isDisabled(), 'Conflicting CNAME enabled combination');
      await view.getByRole('button', { name: '取消域名操作', exact: true }).click();
      check(await view.locator('.error-notice').count() === 0, 'Permanent error notice introduced');
      check(metrics.scroll <= width && metrics.dialog <= width && errors.length === 0, 'Layout or runtime error');
      outcomes.push({ width, writes, metrics, errors });
    } finally { await context.close(); }
  }
  return outcomes;
}
