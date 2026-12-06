export default async function dnsWrite(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir = 'build/dns-write-ui' } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 960 } });
  const view = await context.newPage(), errors = [], requests = [];
  view.setDefaultTimeout(5000);
  const now = new Date().toISOString(), zoneId = 'b'.repeat(32), otherId = 'd'.repeat(32), recordId = 'c'.repeat(32);
  const authorization = { state: 'authorized', certificatePresent: true, checkedAt: now, stale: false };
  const accounts = [{ id: 'legacy', name: 'Fixture A', accountId: 'a'.repeat(32) }, { id: otherId, name: 'Fixture B', accountId: 'e'.repeat(32) }].map(item => ({ ...item, ...authorization, revision: 1, dnsToken: { configured: true, state: 'verified', revision: 1, checkedAt: now, writeState: 'unknown' } }));
  let records = [{ id: recordId, name: 'www.example.com', type: 'A', content: '203.0.113.10', ttl: 300, proxied: false, fingerprint: 'f'.repeat(64) }], pending = [], tasks = [], sequence = 0, uncertain = false;
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  const makeTask = (kind, result, state = 'succeeded') => ({ taskId: (++sequence).toString(16).padStart(24, '0'), kind, result, targetId: 'account:legacy', state, phase: 'complete', startedAt: now, finishedAt: now, canCancel: false, bytes: 0, total: 0 });
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => { window.__dnsStreams = []; window.EventSource = class extends EventTarget { constructor() { super(); window.__dnsStreams.push(this); } close() {} }; });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0], method = request.method();
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (method === 'GET') {
      if (path === 'auth/state') return send({ setupRequired: false });
      if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
      if (path === 'status') return send({ version: 'v0.8.0', port: 19119, startedAt: now });
      if (path === 'config') return send({ schemaVersion: 2, revision: 1, server: { bind: '0.0.0.0', port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto' } });
      if (path === 'cloudflared/status') return send({ installed: true, usable: true, platform: 'linux/amd64', currentVersion: '2026.12.0' });
      if (path === 'update/sources') return send({ items: [] });
      if (path === 'cloudflare/status') return send(authorization);
      if (path === 'tunnels') return send({ items: [], checkedAt: now, stale: false });
      if (path === 'tasks') return send({ items: tasks });
      if (path === 'cloudflare/accounts') return send({ items: accounts });
      if (/cloudflare\/accounts\/[^/]+\/zones$/.test(path)) {
        const other = path.includes(otherId);
        return send({ items: [{ id: other ? '9'.repeat(32) : zoneId, name: other ? 'other.example.net' : 'example.com', status: 'active', accountId: other ? 'e'.repeat(32) : 'a'.repeat(32) }], page: 1, totalPages: 1, totalCount: 1, checkedAt: now, stale: false });
      }
      if (path.endsWith('/records/pending')) return send({ items: pending });
      if (path.endsWith('/records')) return send({ items: records, zoneId, zoneName: 'example.com', accountId: 'a'.repeat(32), page: 1, totalPages: 1, totalCount: records.length, checkedAt: now, stale: false });
      throw new Error(`Unexpected read: ${path}`);
    }
    requests.push({ method, path, body: request.postDataJSON(), key: request.headers()['idempotency-key'] });
    check(path.startsWith(`cloudflare/accounts/legacy/zones/${zoneId}/records`), `Unexpected write: ${method} ${path}`);
    const body = request.postDataJSON();
    let task;
    if (path.endsWith('/verify')) {
      pending = [];
      task = makeTask('cloudflare.records.verify', { zoneId, verified: true, needsReview: false, cacheRefreshed: true, viewPage: 1, viewSearch: '', viewType: '' });
    } else if (method === 'POST' && path.endsWith('/records')) {
      check(body.input.type === 'TXT' && body.input.content === 'fixture text', 'TXT content was changed by the form');
      check(!!request.headers()['idempotency-key'], 'DNS create has no idempotency key');
      records = [...records, { ...body.input, name: 'test.example.com', id: '8'.repeat(32), fingerprint: '7'.repeat(64) }];
      task = makeTask('cloudflare.records.create', { zoneId, verified: true, cacheRefreshed: true, viewPage: 1, viewSearch: '', viewType: '' });
    } else if (method === 'PATCH') {
      check(body.expectedFingerprint === 'f'.repeat(64), 'Edit did not send the read fingerprint');
      records = records.map(item => item.id === recordId ? { ...item, ...body.input } : item);
      if (uncertain) {
        task = makeTask('cloudflare.records.update', { zoneId, needsReview: true }, 'partial');
        pending = [{ id: task.taskId, zoneId, recordId, name: 'www.example.com', type: 'A', operation: 'update', state: 'needs_review', createdAt: now }];
      } else task = makeTask('cloudflare.records.update', { zoneId, verified: true, cacheRefreshed: true, viewPage: 1, viewSearch: '', viewType: '' });
    } else if (method === 'DELETE') {
      check(body.confirm === true && !!body.expectedFingerprint, 'Delete did not request explicit confirmation/fingerprint');
      records = records.filter(item => !path.endsWith(`/${item.id}`));
      task = makeTask('cloudflare.records.delete', { zoneId, verified: true, cacheRefreshed: true, viewPage: 1, viewSearch: '', viewType: '' });
    } else throw new Error(`Unexpected write: ${method} ${path}`);
    tasks = [task, ...tasks];
    return send(task, 202);
  });
  try {
    await view.goto(`${baseURL}/dns`);
    await view.getByRole('button', { name: 'example.com', exact: true }).click();
    await view.getByRole('cell', { name: '203.0.113.10', exact: true }).waitFor();
    await view.getByRole('button', { name: '新增记录', exact: true }).click();
    let dialog = view.getByRole('dialog');
    await dialog.locator('form select').first().selectOption('TXT');
    await dialog.locator('form input').first().fill('test');
    await dialog.locator('form textarea').first().fill('fixture text');
    await dialog.getByRole('button', { name: '创建并核验', exact: true }).click();
    await view.getByRole('cell', { name: 'test.example.com', exact: true }).waitFor();
    check(await view.getByRole('dialog').count() === 0, 'Create dialog did not close');
    const row = view.getByRole('row').filter({ has: view.getByRole('cell', { name: 'www.example.com', exact: true }) });
    const editButton = row.getByRole('button', { name: '编辑记录', exact: true });
    const rowCount = await row.count();
    check(rowCount === 1, 'Existing DNS record row match count was ' + rowCount + ': ' + await view.locator('tbody').last().innerText());
    check(await editButton.count() === 1, 'Existing DNS record edit control is missing: ' + await row.innerText());
    check(await editButton.isEnabled(), 'Existing DNS record edit control is disabled: ' + await row.innerText());
    await editButton.click();
    dialog = view.getByRole('dialog');
    await dialog.locator('form input').nth(1).fill('203.0.113.11');
    await dialog.getByRole('button', { name: '保存并核验', exact: true }).click();
    await view.getByRole('cell', { name: '203.0.113.11', exact: true }).waitFor();
    uncertain = true;
    const editAgain = row.getByRole('button', { name: '编辑记录', exact: true });
    check(await editAgain.count() === 1, 'DNS edit control disappeared after the first update: ' + await view.locator('tbody').last().innerText());
    check(await editAgain.isEnabled(), 'DNS edit control is disabled after the first update: ' + await view.locator('tbody').last().innerText());
    await editAgain.click();
    await view.getByRole('dialog').locator('form input').nth(1).fill('203.0.113.12');
    await view.getByRole('dialog').getByRole('button', { name: '保存并核验', exact: true }).click();
    await view.getByLabel('待核验 DNS 写入').waitFor();
    await view.getByRole('button', { name: '只读核验此操作', exact: true }).click();
    await view.getByRole('cell', { name: '203.0.113.12', exact: true }).waitFor();
    await view.getByLabel('待核验 DNS 写入').waitFor({ state: 'detached' });
    await view.getByRole('button', { name: '新增记录', exact: true }).click();
    await view.getByRole('combobox', { name: '选择 Cloudflare 账号', exact: true }).selectOption(otherId);
    await view.getByRole('button', { name: 'other.example.net', exact: true }).waitFor();
    check(await view.getByRole('dialog').count() === 0, 'Switching account retained a DNS draft dialog');
    check(await view.getByRole('cell', { name: 'www.example.com', exact: true }).count() === 0, 'Previous-account records remained visible');
    await view.getByRole('combobox', { name: '选择 Cloudflare 账号', exact: true }).selectOption('legacy');
    await view.getByRole('button', { name: 'example.com', exact: true }).click();
    await row.getByRole('button', { name: '删除记录', exact: true }).click();
    await view.getByRole('dialog').getByRole('button', { name: '确认删除', exact: true }).click();
    await view.getByRole('cell', { name: 'www.example.com', exact: true }).waitFor({ state: 'detached' });
    for (const width of [1440, 390]) {
      await view.setViewportSize({ width, height: 960 });
      await view.getByRole('button', { name: '新增记录', exact: true }).click();
      const dimensions = await view.evaluate(() => ({ width: innerWidth, body: document.documentElement.scrollWidth }));
      check(dimensions.body <= dimensions.width, `Horizontal overflow at ${width}`);
      await view.screenshot({ path: `${screenshotDir}/dns-create-${width}.png`, fullPage: true });
      await view.getByRole('dialog').getByRole('button', { name: '关闭', exact: true }).click();
    }
    check(errors.length === 0, `Browser errors: ${errors.join('; ')}`);
    return { requests: requests.map(({ method, path }) => ({ method, path })), screenshots: `${screenshotDir}/dns-create-{1440,390}.png`, errors };
  } finally { await context.close(); }
}
