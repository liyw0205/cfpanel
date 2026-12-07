export default async function dnsScan(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir = '.' } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 960 } });
  const view = await context.newPage(), errors = [], writes = [];
  view.setDefaultTimeout(5000);
  const now = new Date().toISOString(), id = '11111111-2222-4333-8444-555555555555', accountId = 'a'.repeat(32);
  const zones = Array.from({ length: 4 }, (_, i) => ({ id: String(i + 1).padStart(32, '0'), name: `zone${i}.example`, accountId, status: 'active' }));
  const authorization = { state: 'authorized', certificatePresent: true, checkedAt: now, stale: false };
  const accounts = [{ ...authorization, id: 'legacy', name: 'Fixture', accountId, revision: 1, dnsToken: { configured: true, state: 'verified', revision: 1 } }];
  const tunnel = { id, accountId: 'legacy', name: 'fixture', originUrl: '', protocol: 'auto', revision: 1, ownership: 'remote_only', localConfigState: 'missing_credentials', localRuntimeState: 'stopped', runtimeMode: 'none', remoteState: 'disconnected', connections: 0, autoStart: false, credentialsPresent: false };
  const snapshot = { items: [tunnel], checkedAt: now, stale: false };
  let scan, tasks = [], sequence = 0, leaveRunning = false;
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => { window.__scanStreams = []; window.EventSource = class extends EventTarget { constructor(url) { super(); this.url = url; window.__scanStreams.push(this); } close() {} }; });
  const emit = () => view.evaluate(data => window.__scanStreams.filter(stream => stream.url === '/api/events').at(-1)?.dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare: authorization, accounts, tunnels: snapshot, update: {} });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() === 'GET') {
      if (path === 'auth/state') return send({ setupRequired: false });
      if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
      if (path === 'status') return send({ version: 'v0.11.0', port: 19119, startedAt: now });
      if (path === 'config') return send({ schemaVersion: 2, revision: 1, server: { bind: '0.0.0.0', port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto' } });
      if (path === 'cloudflared/status') return send({ installed: true, usable: true, currentVersion: '2026.12.0', platform: 'linux/amd64' });
      if (path === 'cloudflare/status') return send(authorization);
      if (path === 'cloudflare/accounts') return send({ items: accounts });
      if (path === 'tunnels') return send(snapshot);
      if (path === 'tasks') return send({ items: tasks });
      if (path === 'update/sources') return send({ items: [] });
      if (path.endsWith('/zones')) return send({ items: zones, page: 1, perPage: 20, totalPages: 1, totalCount: 4, checkedAt: now, stale: false });
      if (path === `tunnels/${id}/dns/scan`) return scan ? send(scan) : send({ error: { code: 'dns_scan_cursor', message: 'No scan' } }, 409);
      throw new Error(`Unexpected read: ${path}`);
    }
    const body = request.postData() ? request.postDataJSON() : {};
    writes.push({ path, body });
    if (path.startsWith('tasks/') && path.endsWith('/cancel')) {
      tasks[0] = { ...tasks[0], state: 'cancelled', canCancel: false, finishedAt: now, result: { ...tasks[0].result, reason: 'interrupted' } };
      scan = tasks[0].result;
      return send({ ok: true });
    }
    check(path === `tunnels/${id}/dns/scan`, `Unexpected write: ${path}`);
    if (!body.cursor && body.scope === 'selected') check(body.zoneIds.length === 4, 'Selection was truncated to three zones');
    if (body.cursor) check(body.cursor === scan.cursor && !body.scope && !body.zoneIds, 'Resume changed scope');
    const candidate = { accountId, zoneId: zones[0].id, zoneName: zones[0].name, recordId: 'c'.repeat(32), name: 'app.zone0.example', type: 'CNAME', target: `${id}.cfargotunnel.com`, proxied: true, checkedAt: now };
    const complete = !!body.cursor;
    scan = { scope: body.scope || scan.scope, complete, partial: !complete, reason: complete ? '' : 'request_limit', cursor: complete ? '' : 'f'.repeat(64), expiresAt: new Date(Date.now() + 1800000).toISOString(), zones: zones.map(zone => ({ zone, nextPage: 22, totalPages: complete ? 21 : 30, totalCount: 1500, complete })), zoneCount: 4, completedZones: complete ? 4 : 0, pages: complete ? 84 : 80, candidates: 1, requests: 200, zoneListingDone: true, items: [candidate] };
    const task = { taskId: (++sequence).toString(16).padStart(24, '0'), kind: 'tunnel.dns.discover', targetId: id, state: leaveRunning ? 'running' : complete ? 'succeeded' : 'partial', phase: 'scanning_selected_dns_zones', canCancel: leaveRunning, startedAt: now, changedAt: now, bytes: 0, total: 0, result: scan };
    tasks = [task, ...tasks];
    return send(task, 202);
  });
  try {
    await view.goto(`${baseURL}/tunnels`);
    await view.getByRole('button', { name: '查看隧道', exact: true }).click();
    let dialog = view.getByRole('dialog');
    await dialog.getByRole('button', { name: 'DNS', exact: true }).click();
    await dialog.getByLabel('扫描区域', { exact: true }).selectOption(zones.map(zone => zone.id));
    await dialog.getByRole('button', { name: '扫描旧 CNAME', exact: true }).click();
    await dialog.getByText('本轮请求额度已用完', { exact: false }).waitFor();
    check(await dialog.getByText('本次分页扫描已完成', { exact: false }).count() === 0, 'Partial scan displayed complete');
    await dialog.locator('summary').filter({ hasText: 'zone0.example' }).click();
    await dialog.getByText('app.zone0.example', { exact: true }).waitFor();
    const beforeReopen = writes.length;
    await dialog.getByRole('button', { name: '关闭', exact: true }).click();
    await view.getByRole('button', { name: '查看隧道', exact: true }).click();
    dialog = view.getByRole('dialog');
    await dialog.getByRole('button', { name: 'DNS', exact: true }).click();
    await dialog.getByRole('button', { name: '继续扫描', exact: true }).waitFor();
    check(writes.length === beforeReopen, 'Opening details restarted remote scanning');
    for (const width of [1440, 390]) {
      await view.setViewportSize({ width, height: 960 });
      await dialog.getByLabel('扫描范围', { exact: true }).evaluate(element => element.scrollIntoView({ block: 'start' }));
      check(await view.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `Overflow at ${width}`);
      await view.screenshot({ path: `${screenshotDir}/dns-scan-${width}.png`, fullPage: true });
    }
    await dialog.getByRole('button', { name: '继续扫描', exact: true }).click();
    await dialog.getByText('本次分页扫描已完成', { exact: false }).waitFor();
    check(await dialog.getByRole('button', { name: '继续扫描', exact: true }).count() === 0, 'Completed scan still resumable');
    await dialog.getByLabel('扫描范围', { exact: true }).selectOption('all');
    leaveRunning = true;
    await dialog.getByRole('button', { name: '重新扫描', exact: true }).click();
    await dialog.getByRole('button', { name: '取消扫描', exact: true }).click();
    await emit();
    await dialog.getByRole('button', { name: '继续扫描', exact: true }).waitFor();
    check(writes.at(-2).body.scope === 'all' && writes.at(-2).body.zoneIds === undefined, 'All-scope scan retained implicit zone filters');
    check(errors.length === 0, errors.join('; '));
    return { writes, errors, screenshots: `${screenshotDir}/dns-scan-{1440,390}.png` };
  } catch (error) { throw new Error(`${error.message}\nPage: ${await view.locator('body').innerText()}\nErrors: ${errors.join('; ')}`); }
  finally { await context.close(); }
}
