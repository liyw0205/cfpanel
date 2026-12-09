export default async function applicationAccounts(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 960 } });
  const view = await context.newPage(), errors = [], calls = [], sizes = [];
  view.setDefaultTimeout(6000);
  view.on('pageerror', error => errors.push(error.message));
  const identity = 'a'.repeat(32), now = new Date().toISOString();
  const global = { configured: true, revision: 1, source: 'global', verifiedService: 'workers', accountId: identity, services: ['dns', 'pages', 'workers'] };
  const tokens = Object.fromEntries(['workers', 'pages'].map(service => [service, { configured: true, saved: false, enabled: false, revision: 0, effectiveRevision: 1, source: 'global' }]));
  const account = { id: 'legacy', name: '测试账号', accountId: identity, configured: true, revision: 0, source: 'global', override: false, tokens };
  let tasks = [], sequence = 0, caches = new Map(), failRefresh = false;
  const profile = () => ({ ...account, state: 'missing', certificatePresent: false, dnsToken: { configured: global.configured, source: 'global', state: 'unverified', revision: global.revision } });
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  await view.addInitScript(() => { window.__streams = []; window.EventSource = class extends EventTarget { constructor() { super(); window.__streams.push(this); } close() {} }; });
  const push = () => view.evaluate(data => window.__streams.forEach(stream => stream.dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) }))), { tasks, cloudflare: profile(), accounts: [profile()], tunnels: { items: [], stale: false, checkedAt: now } });
  const complete = (kind, result = {}, automatic = false, failed = false) => {
    const stamp = new Date().toISOString();
    const task = { taskId: String(++sequence), kind, state: failed ? 'failed' : 'succeeded', targetId: kind.startsWith('cloudflare.api-token.') ? 'cloudflare-api-token' : 'account:legacy', startedAt: stamp, finishedAt: stamp, automatic, result, error: failed ? 'fixture application failure' : undefined };
    tasks = [task, ...tasks]; return task;
  };
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0], method = request.method();
    const query = Object.fromEntries((request.url().split('?')[1] || '').split('&').filter(Boolean).map(part => part.split('=').map(decodeURIComponent)));
    const send = (body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
    if (method === 'GET') {
      if (path === 'auth/state') return send({ setupRequired: false });
      if (path === 'auth/session') return send({ csrf: 'fixture' });
      if (path === 'status') return send({ instanceId: 'apps-fixture', version: 'v0.30.0', port: 19119, startedAt: now });
      if (path === 'config') return send({ cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: {}, update: { channel: 'stable' } });
      if (path === 'cloudflared/status') return send({ usable: false });
      if (path === 'cloudflare/status') return send(profile());
      if (path === 'cloudflare/accounts') return send({ items: [profile()] });
      if (path === 'tasks') return send({ items: tasks });
      if (path === 'tunnels') return send({ items: [], stale: false, checkedAt: now });
      if (path === 'update/sources') return send({ items: [] });
      if (path === 'panel-update') return send({ current: 'v0.30.0', latest: 'v0.30.0', available: false, stale: false });
      if (path === 'panel-update/history') return send({ items: [] });
      if (path === 'apps/accounts') return send({ items: [account], global });
      if (path === 'apps/accounts/legacy/applications') return send(caches.get(query.provider) || { items: [], stale: true, cacheMiss: true });
      throw new Error(`Unexpected GET ${path}`);
    }
    const body = request.postDataJSON(); calls.push({ path, method, provider: body.provider, automatic: body.automatic });
    if (path === 'apps/accounts/legacy/refresh') {
      if (!failRefresh) caches.set(body.provider, { items: body.provider === 'workers'
        ? ['generic-worker', 'existing-classic-worker'].map(name => ({ name, provider: 'workers', createdAt: now, modifiedAt: now }))
        : Array.from({ length: 21 }, (_, i) => ({ name: i ? `existing-pages-${i}` : 'generic-pages', provider: 'pages', createdAt: now, domains: ['site.example.com'], url: 'https://example.pages.dev' })), checkedAt: now, stale: false });
      return send(complete('apps.refresh', { provider: body.provider }, body.automatic, failRefresh), 202);
    }
    if (path === 'apps/accounts/legacy/pages/token' && method === 'PUT') {
      check(body.enabled && body.revision === 0 && body.token === 'override-fixture-secret', 'Wrong Pages override submission');
      tokens.pages.saved = true; tokens.pages.enabled = true; tokens.pages.source = 'override'; tokens.pages.revision++; tokens.pages.effectiveRevision = tokens.pages.revision;
      return send(complete('apps.token.set'), 202);
    }
    if (path === 'apps/accounts/legacy/pages/token' && method === 'DELETE') {
      check(body.confirm && body.revision === 1, 'Override clear lacked revision/confirmation');
      tokens.pages.saved = false; tokens.pages.enabled = false; tokens.pages.source = 'global'; tokens.pages.revision++; tokens.pages.effectiveRevision = global.revision;
      return send(complete('apps.token.clear'), 202);
    }
    throw new Error(`Unexpected mutation ${method} ${path}`);
  });
  try {
    await view.goto(`${baseURL}/applications/`);
    await view.getByRole('cell', { name: 'generic-worker', exact: true }).waitFor();
    await view.getByRole('cell', { name: 'existing-classic-worker', exact: true }).waitFor();
    check(calls.length === 1 && calls[0].automatic, 'Initial list was not automatically loaded');
    await view.reload(); await view.getByRole('cell', { name: 'generic-worker', exact: true }).waitFor();
    check(calls.length === 1, 'Reload failed to reuse cached data');
    await view.getByRole('button', { name: 'Pages', exact: true }).click();
    await view.getByRole('cell', { name: 'generic-pages', exact: true }).waitFor();
    await view.getByRole('cell', { name: 'existing-pages-20', exact: true }).waitFor();
    check(await view.getByRole('link', { name: '访问 generic-pages', exact: true }).getAttribute('href') === 'https://example.pages.dev', 'Pages URL missing');
    await view.getByRole('button', { name: 'Token', exact: true }).click();
    await view.getByLabel('独立 API Token', { exact: true }).fill('override-fixture-secret');
    await view.getByRole('switch', { name: '启用独立 Token' }).check();
    await view.getByRole('button', { name: '保存', exact: true }).click();
    await view.getByRole('dialog').waitFor({ state: 'hidden' });
    await view.getByRole('button', { name: 'Token', exact: true }).click();
    await view.getByRole('dialog').locator('dd').filter({ hasText: /^独立 Token$/ }).waitFor();
    check(await view.getByLabel('独立 API Token', { exact: true }).inputValue() === '', 'Token was retained or echoed');
    await view.getByRole('button', { name: '清除 Token', exact: true }).click();
    await view.getByRole('button', { name: '确认清除', exact: true }).click();
    await view.getByRole('dialog').waitFor({ state: 'hidden' });
    await view.getByRole('button', { name: 'Token', exact: true }).click();
    await view.getByRole('dialog').getByText('全局 Token', { exact: true }).waitFor();
    await view.getByRole('button', { name: '关闭', exact: true }).click();
    failRefresh = true;
    await view.getByRole('button', { name: '刷新应用列表', exact: true }).click();
    await view.getByText('列表暂未更新，可重试刷新；详情见日志。', { exact: true }).waitFor();
    check(await view.getByRole('cell', { name: 'generic-pages', exact: true }).count() === 1, 'Failed refresh erased last good list');
    const count = calls.length; await push(); await push();
    check(count === calls.length, 'Failed refresh looped automatically');
    failRefresh = false;
    await view.getByRole('button', { name: '刷新应用列表', exact: true }).click();
    await view.getByText('列表暂未更新，可重试刷新；详情见日志。', { exact: true }).waitFor({ state: 'hidden' });
    for (const width of [390, 1440]) {
      await view.setViewportSize({ width, height: 960 });
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/application-list-${width}.png`, fullPage: true });
      await view.getByRole('button', { name: 'Token', exact: true }).click();
      sizes.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialog: document.querySelector('dialog')?.getBoundingClientRect().width })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/application-token-${width}.png`, fullPage: true });
      await view.getByRole('button', { name: '关闭', exact: true }).click();
    }
    check(sizes.every(size => size.scroll <= size.width && size.dialog <= size.width), 'Responsive overflow');
    check(errors.length === 0, `Page errors: ${errors.join('; ')}`);
    return { calls, sizes, errors };
  } finally { await context.close(); }
}
