export default async function dnsAutoLoad(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir, inheritedToken = false } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 960 } });
  const view = await context.newPage(), errors = [], refreshes = [], reads = [], sizes = [];
  view.setDefaultTimeout(5000);
  const now = new Date().toISOString(), zoneA = 'b'.repeat(32), zoneB = 'c'.repeat(32);
  const accounts = ['legacy', 'other'].map(id => ({ id, name: id, revision: 1, state: 'authorized', accountId: id, certificatePresent: true, checkedAt: now, dnsToken: { configured: true, state: 'verified', revision: 1 } }));
  if (inheritedToken) for (const account of accounts) { account.dnsToken.state = 'unverified'; account.dnsToken.source = 'global'; }
  const zoneCaches = new Map(), recordCaches = new Map();
  let tasks = [], sequence = 0, failRecords = false, holdRecords = false, held, notesFailure = false, notesReads = 0, tokenReads = 0;
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  const zone = (account, index = 1) => ({ id: account === 'legacy' ? index === 1 ? zoneA : zoneB : 'd'.repeat(32), name: `${account}-${index}.example.com`, status: 'active', accountId: account });
  const zoneResult = (account, page, search) => ({ items: [zone(account, page)], page, search, perPage: 20, totalPages: 2, totalCount: 2, checkedAt: now, stale: false });
  const recordResult = (account, zoneId, page, search, type) => ({ items: [{ id: 'e'.repeat(32), name: `${account}-${page}${search ? '-filtered' : ''}.example.com`, type: type || 'A', content: type === 'TXT' ? 'fixture text' : '203.0.113.10', ttl: 300, proxied: false, fingerprint: 'f'.repeat(64) }], zoneId, accountId: account, page, search, type, totalPages: 2, totalCount: 2, checkedAt: now, stale: false });
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => { window.__streams = []; window.EventSource = class extends EventTarget { constructor() { super(); window.__streams.push(this); } close() {} }; });
  const snapshot = () => view.evaluate(data => window.__streams.forEach(stream => stream.dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) }))), { tasks, cloudflare: accounts[0], accounts, tunnels: { items: [], stale: false, checkedAt: now } });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0], method = request.method();
    const query = Object.fromEntries((request.url().split('?')[1] || '').split('&').filter(Boolean).map(part => part.split('=').map(decodeURIComponent)));
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (method === 'GET') {
      if (path === 'auth/state') return send({ setupRequired: false });
      if (path === 'auth/session') return send({ csrf: 'fixture' });
      if (path === 'status') return send({ instanceId: 'fixture', version: 'v0.12.4', port: 19119, startedAt: now });
      if (path === 'config') return send({ cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: {}, update: { channel: 'stable' } });
      if (path === 'cloudflared/status') return send({ installed: true, usable: true, platform: 'linux/arm64', currentVersion: '2026.12.0' });
      if (path === 'cloudflare/status') return send(accounts[0]);
      if (path === 'cloudflare/accounts') return send({ items: accounts });
      if (path === 'apps/accounts') { tokenReads++; return send({ items: accounts, global: { configured: true } }); }
      if (path === 'tasks') return send({ items: tasks });
      if (path === 'panel-update/history') return send({ items: [] });
      if (path === 'tunnels') return send({ items: [], checkedAt: now, stale: false });
      if (path === 'update/sources' || path === 'panel-update/sources') return send({ items: [{ id: 'direct', name: 'GitHub 直连' }] });
      if (path === 'panel-update') return send({ current: 'v0.12.4', latest: query.version || 'v0.12.5', target: 'linux-arm64', channel: 'stable', available: true, installable: true, checkedAt: now, stale: false });
      if (path === 'panel-update/state') return send({ phase: 'idle' });
      if (path === 'panel-update/releases') {
        notesReads++;
        return notesFailure ? send({ error: { message: 'fixture release error' } }, 503) : send({ items: [{ tag_name: 'v0.13.0-rc.1', body: '预发布说明 fixture' }, { tag_name: 'v0.12.5', body: '稳定版更新说明 fixture', published_at: now }, { tag_name: 'v0.12.3', body: '历史版本说明 fixture' }] });
      }
      const parts = path.split('/'), account = parts[2], pageNumber = Number(query.page || 1), search = query.search || '', type = query.type || '';
      if (path.endsWith('/dns-token')) return send(accounts.find(item => item.id === account).dnsToken);
      if (path.endsWith('/records/pending')) return send({ items: [] });
      if (parts[3] === 'zones' && parts.length === 4) { reads.push(path); return send(zoneCaches.get(JSON.stringify([account, pageNumber, search])) || { items: [], page: pageNumber, totalPages: 1, totalCount: 0, cacheMiss: true, stale: true }); }
      if (path.endsWith('/records')) { reads.push(path); return send(recordCaches.get(JSON.stringify([account, parts[4], pageNumber, search, type])) || { items: [], zoneId: parts[4], page: pageNumber, totalPages: 1, totalCount: 0, cacheMiss: true, stale: true }); }
      throw new Error(`Unexpected read ${path}`);
    }
    check(path.endsWith('/refresh') && path.startsWith('cloudflare/accounts/'), `Unexpected mutation ${path}`);
    const body = request.postDataJSON(), parts = path.split('/'), account = parts[2], records = parts[5] === 'records';
    refreshes.push({ path, body });
    const task = { taskId: String(++sequence), targetId: `account:${account}`, kind: records ? 'cloudflare.records.refresh' : 'cloudflare.zones.refresh', automatic: !!body.automatic, state: 'succeeded', phase: 'done', startedAt: now, finishedAt: now, result: { accountId: account, zoneId: records ? parts[4] : undefined } };
    if (records) {
      if (failRecords) { task.state = 'failed'; task.error = 'Cloudflare rate limited the DNS API request'; }
      else if (holdRecords) { task.state = 'running'; held = { task, account, zoneId: parts[4], body }; }
      else recordCaches.set(JSON.stringify([account, parts[4], body.page, body.search, body.type]), recordResult(account, parts[4], body.page, body.search, body.type));
    } else {
      zoneCaches.set(JSON.stringify([account, body.page, body.search]), zoneResult(account, body.page, body.search));
      accounts.find(item => item.id === account).dnsToken.state = 'verified';
    }
    tasks = [task, ...tasks];
    return send(task, 202);
  });
  const navigate = async name => {
    const toggle = view.getByRole('button', { name: '打开导航', exact: true }); if (await toggle.isVisible()) await toggle.click();
    await view.getByRole('navigation').getByRole('button', { name, exact: true }).click();
  };
  try {
    await view.goto(`${baseURL}/dns/`);
    await view.getByRole('heading', { name: 'DNS 管理', exact: true }).waitFor();
    await view.getByRole('cell', { name: '203.0.113.10', exact: true }).waitFor();
    check(refreshes.length === 2 && refreshes.every(item => item.body.automatic), `Initial refreshes: ${JSON.stringify(refreshes)}`);
    check(await view.locator('.toast').count() === 0, 'Automatic load produced toast noise');
    check(reads.filter(path => path.endsWith('/zones')).length === 2 && reads.filter(path => path.endsWith('/records')).length === 2, `Duplicate initial cache reads: ${JSON.stringify(reads)}`);
    check(tokenReads === 1, `DNS tasks triggered ${tokenReads} unnecessary Token settings loads`);
    const initialReads = reads.length;
    accounts[0].dnsToken.writeState = 'verified'; accounts[0].dnsToken.writeCheckedAt = now;
    await snapshot();
    await view.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    check(reads.length === initialReads && refreshes.length === 2, 'Write permission state triggered redundant DNS loads');
    check(tokenReads === 1, 'Unchanged Token settings were reloaded on a snapshot');
    await view.reload(); await view.getByRole('cell', { name: '203.0.113.10', exact: true }).waitFor();
    check(refreshes.length === 2, 'Fresh cache was refreshed unnecessarily');
    await view.getByLabel('按 DNS 类型筛选').selectOption('TXT');
    await view.getByRole('cell', { name: 'fixture text', exact: true }).waitFor();
    await view.getByLabel('搜索 DNS 名称').fill('www.example.com');
    await view.getByRole('button', { name: '筛选', exact: true }).click();
    await view.getByRole('cell', { name: 'legacy-1-filtered.example.com', exact: true }).waitFor();
    await view.getByRole('button', { name: '下一页', exact: true }).last().click();
    await view.getByRole('cell', { name: 'legacy-2-filtered.example.com', exact: true }).waitFor();
    failRecords = true;
    await view.getByRole('button', { name: '下一页', exact: true }).first().click();
    await view.getByText('DNS 记录暂未更新，可重试刷新。', { exact: true }).waitFor();
    const countAfterFailure = refreshes.length;
    await snapshot(); await snapshot();
    check(refreshes.length === countAfterFailure, 'Failed load caused a refresh loop');
    failRecords = false;
    await view.getByRole('button', { name: '刷新当前记录页', exact: true }).click();
    await view.getByRole('cell', { name: '203.0.113.10', exact: true }).waitFor();
    check(refreshes.at(-1).body.automatic === false, 'Manual retry lost its task identity');
    check(await view.locator('.toast').count() === 0, 'Manual DNS refresh produced toast noise');
    failRecords = true;
    await view.getByRole('button', { name: '刷新当前记录页', exact: true }).click();
    await view.getByText('DNS 记录暂未更新，可重试刷新。', { exact: true }).waitFor();
    await view.getByRole('cell', { name: '203.0.113.10', exact: true }).waitFor();
    check(await view.locator('.toast').count() === 0, 'DNS rate limit produced an intrusive toast');
    await navigate('日志');
    await view.locator('#log-tab-dns').click();
    await view.getByText('Cloudflare DNS API 请求过于频繁，请稍后重试。', { exact: true }).first().waitFor();
    failRecords = false;
    await navigate('DNS 管理');
    await view.getByRole('button', { name: '下一页', exact: true }).first().click();
    await view.getByRole('cell', { name: '203.0.113.10', exact: true }).waitFor();
    const closeToast = view.getByRole('button', { name: '关闭提示', exact: true }); if (await closeToast.count()) await closeToast.click();
    const stale = recordCaches.get(JSON.stringify(['legacy', zoneB, 1, '', ''])); stale.stale = true;
    holdRecords = true;
    const holding = view.waitForResponse(response => response.url().endsWith('/records/refresh'));
    await view.getByRole('button', { name: '刷新当前记录页', exact: true }).click();
    await holding;
    await view.getByText('正在加载 DNS 记录…', { exact: true }).waitFor();
    await view.getByLabel('选择 Cloudflare 账号').selectOption('other');
    holdRecords = false;
    if (held) { held.task.state = 'succeeded'; recordCaches.set(JSON.stringify([held.account, held.zoneId, held.body.page, held.body.search, held.body.type]), recordResult(held.account, held.zoneId, held.body.page, held.body.search, held.body.type)); await snapshot(); }
    await view.getByRole('cell', { name: '203.0.113.10', exact: true }).waitFor();
    check(await view.getByRole('cell', { name: 'legacy-1.example.com', exact: true }).count() === 0, 'Old account task replaced the new view');
    for (const width of [390, 1440]) {
      await view.setViewportSize({ width, height: 960 });
      sizes.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/dns-auto-${width}.png`, fullPage: true });
    }
    accounts[1].dnsToken = { configured: false, state: 'missing', revision: 2 };
    await snapshot();
    await view.getByRole('cell', { name: '203.0.113.10', exact: true }).waitFor({ state: 'detached' });
    check(await view.getByRole('button', { name: 'other-1.example.com', exact: true }).count() === 0, 'Cleared fixture token retained its zones');
    await navigate('面板更新');
    await view.getByText('稳定版更新说明 fixture', { exact: true }).waitFor();
    check(await view.getByText('预发布说明 fixture', { exact: true }).count() === 0, 'Stable channel showed prerelease notes');
    const notesBeforePicker = notesReads;
    await view.locator('.download-choices button').first().click();
    await view.getByRole('dialog').getByRole('button', { name: 'v0.12.3', exact: true }).click();
    await view.getByText('历史版本说明 fixture', { exact: true }).waitFor();
    check(notesReads === notesBeforePicker, 'Version picker refetched an already loaded list');
    await navigate('DNS 管理'); notesFailure = true; await navigate('面板更新');
    await view.getByRole('button', { name: '重试加载更新说明', exact: true }).waitFor();
    notesFailure = false; await view.getByRole('button', { name: '重试加载更新说明', exact: true }).click();
    await view.getByText('历史版本说明 fixture', { exact: true }).waitFor();
    check(errors.length === 0 && sizes.every(size => size.scroll <= size.width), JSON.stringify({ errors, sizes }));
    return { automaticZonesAndRecords: true, freshCacheReused: true, duplicateLoadsAvoided: true, manualRefreshSilent: true, rateLimitInDNSLogs: true, failurePreservesCache: true, filtersAndPagination: true, failureRetry: true, accountIsolation: true, clearedTokenClearsView: true, automaticReleaseNotes: true, refreshes: refreshes.length, notesReads, sizes, errors };
  } finally { await context.close(); }
}
