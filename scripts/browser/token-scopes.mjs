export default async function tokenScopes(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1280, height: 900 } });
  const view = await context.newPage(), errors = [], calls = [], sizes = [];
  view.setDefaultTimeout(6000);
  view.on('pageerror', error => errors.push(error.message));
  const identity = 'a'.repeat(32), now = new Date().toISOString();
  const otherIdentity = 'b'.repeat(32), otherID = 'c'.repeat(32);
  const global = { configured: true, revision: 1, source: 'global', services: ['dns', 'pages', 'workers'], accountId: otherIdentity };
  const tokens = Object.fromEntries(['workers', 'pages'].map(service => [service, { configured: true, saved: false, enabled: false, revision: 0, effectiveRevision: 1, source: 'global' }]));
  const dns = { configured: true, source: 'global', state: 'unverified', revision: 1, localRevision: 0, saved: false, enabled: false, writeState: 'unknown' };
  const account = { id: 'legacy', name: '测试账号', accountId: identity, configured: true, revision: 0, source: 'global', override: false, tokens };
  const profile = () => ({ ...account, state: 'missing', certificatePresent: false, dnsToken: dns });
  const otherAccount = { ...account, id: otherID, name: '另一个账号', accountId: otherIdentity };
  const otherProfile = () => ({ ...otherAccount, state: 'missing', certificatePresent: false, dnsToken: dns });
  let tasks = [], sequence = 0;
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  await view.addInitScript(() => { window.EventSource = class extends EventTarget { close() {} }; });
  const complete = (kind, result = {}) => {
    const stamp = new Date().toISOString();
    const task = { taskId: String(++sequence), kind, state: 'succeeded', targetId: kind.startsWith('cloudflare.api-token.') ? 'cloudflare-api-token' : 'account:legacy', startedAt: stamp, finishedAt: stamp, result };
    tasks = [task, ...tasks]; return task;
  };
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0], method = request.method();
    const send = (body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
    if (method === 'GET') {
      if (path === 'auth/state') return send({ setupRequired: false });
      if (path === 'auth/session') return send({ csrf: 'fixture' });
      if (path === 'status') return send({ instanceId: 'tokens-fixture', version: 'v0.30.0', port: 19119, startedAt: now });
      if (path === 'config') return send({ cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: {}, update: { channel: 'stable' } });
      if (path === 'cloudflared/status') return send({ usable: false });
      if (path === 'cloudflare/status') return send(profile());
      if (path === 'cloudflare/accounts') return send({ items: [profile(), otherProfile()] });
      if (path === 'tasks') return send({ items: tasks });
      if (path === 'tunnels') return send({ items: [], stale: false, checkedAt: now });
      if (path === 'update/sources') return send({ items: [] });
      if (path === 'panel-update') return send({ current: 'v0.30.0', latest: 'v0.30.0', available: false, stale: false });
      if (path === 'panel-update/history') return send({ items: [] });
      if (path === 'apps/accounts') return send({ items: [account, otherAccount], global });
      if (path === 'apps/accounts/legacy/applications') return send({ items: [], stale: false, cacheMiss: false, checkedAt: now });
      if (path === 'cloudflare/accounts/legacy/dns-token') return send(dns);
      if (path === 'cloudflare/accounts/legacy/zones') return send({ items: [], stale: false, checkedAt: now, totalPages: 1, page: 1, totalCount: 0 });
      if (path === 'cloudflare/accounts/legacy/dns-writes') return send({ items: [] });
      throw new Error(`Unexpected GET ${path}`);
    }
    const body = request.postDataJSON();
    calls.push({ path, method, enabled: body.enabled, services: body.services, tokenEmpty: !body.token, revision: body.revision });
    if (path === 'apps/token') {
      check(body.revision === global.revision && body.accountId === identity && body.profileId === 'legacy', 'Global account or revision wrong');
      global.revision++; global.services = body.services; global.accountId = body.accountId;
      for (const service of ['workers', 'pages']) {
        tokens[service].configured = tokens[service].enabled || global.services.includes(service);
        tokens[service].source = tokens[service].enabled ? 'override' : global.services.includes(service) ? 'global' : 'missing';
      }
      return send(complete('cloudflare.api-token.set'), 202);
    }
    const service = path.includes('/workers/token') ? 'workers' : path.includes('/pages/token') ? 'pages' : path.endsWith('/dns-token') ? 'dns' : '';
    if (service) {
      const status = service === 'dns' ? dns : tokens[service];
      const revision = service === 'dns' ? status.localRevision : status.revision;
      check(body.revision === revision, 'Stale local revision');
      check(!body.enabled || body.token || status.saved, 'Empty token enabled');
      if (method === 'DELETE') { status.saved = false; status.enabled = false; } else { if (body.token) status.saved = true; status.enabled = body.enabled; }
      status.source = status.enabled ? 'override' : global.services.includes(service) ? 'global' : 'missing';
      status.configured = status.source !== 'missing';
      if (service === 'dns') { status.localRevision++; status.revision = status.enabled ? status.localRevision : global.revision; } else { status.revision++; status.effectiveRevision = status.enabled ? status.revision : global.revision; }
      return send(complete(service === 'dns' ? 'cloudflare.dns-token.set' : 'apps.token.set', { provider: service, enabled: status.enabled }), 202);
    }
    throw new Error(`Unexpected mutation ${method} ${path}`);
  });
  try {
    await view.goto(`${baseURL}/cloudflare/`);
    await view.getByRole('button', { name: '设置全局 Token', exact: true }).click();
    const globalDialog = view.getByRole('dialog');
    check(await globalDialog.getByRole('checkbox').count() === 3, 'Global scopes are not checkboxes');
    check(await globalDialog.getByLabel('Account ID', { exact: true }).inputValue() === identity, 'Global form used another account identity');
    await globalDialog.getByLabel('Token 账号').selectOption(otherID);
    check(await globalDialog.getByLabel('Account ID', { exact: true }).inputValue() === otherIdentity, 'Switching account kept old identity');
    await globalDialog.getByLabel('Token 账号').selectOption('legacy');
    check(await view.getByRole('heading', { name: 'DNS API Token', exact: true }).count() === 0, 'DNS override remains on authorization page');
    await globalDialog.getByRole('checkbox', { name: 'Workers', exact: true }).uncheck();
    await globalDialog.getByRole('button', { name: '保存', exact: true }).click();
    await globalDialog.waitFor({ state: 'hidden' });
    check(calls[0].tokenEmpty, 'Existing global token required reentry');
    check(global.services.join(',') === 'dns,pages', 'Global scopes wrong');
    await view.getByRole('button', { name: '设置全局 Token', exact: true }).click();
    for (const name of ['DNS', 'Pages']) await globalDialog.getByRole('checkbox', { name, exact: true }).uncheck();
    await globalDialog.getByRole('button', { name: '保存', exact: true }).click();
    await globalDialog.waitFor({ state: 'hidden' });
    await view.reload();
    await view.getByRole('button', { name: '设置全局 Token', exact: true }).click();
    check(await globalDialog.getByRole('checkbox', { checked: true }).count() === 0, 'Empty scopes came back checked after reload');
    await globalDialog.getByLabel('全局 API Token', { exact: true }).fill('replacement-fixture-token');
    check(await globalDialog.getByRole('button', { name: '保存', exact: true }).isDisabled(), 'New token allowed without any service');
    await globalDialog.getByLabel('全局 API Token', { exact: true }).fill('');
    for (const name of ['DNS', 'Pages']) await globalDialog.getByRole('checkbox', { name, exact: true }).check();
    await globalDialog.getByRole('button', { name: '保存', exact: true }).click();
    await globalDialog.waitFor({ state: 'hidden' });
    await view.goto(`${baseURL}/applications/`);
    await view.getByRole('button', { name: 'Token', exact: true }).click();
    let dialog = view.getByRole('dialog');
    check(await dialog.getByRole('switch', { name: '启用独立 Token' }).isDisabled(), 'Empty override switch enabled');
    await dialog.getByLabel('独立 API Token', { exact: true }).fill('fixture-worker-token');
    await dialog.getByRole('switch', { name: '启用独立 Token' }).check();
    await dialog.getByRole('button', { name: '保存', exact: true }).click();
    await dialog.waitFor({ state: 'hidden' });
    await view.getByRole('button', { name: 'Token', exact: true }).click();
    dialog = view.getByRole('dialog');
    check(await dialog.getByLabel('独立 API Token', { exact: true }).inputValue() === '', 'Token echoed back');
    check(await dialog.getByRole('switch').isChecked(), 'Enabled state forgotten');
    await dialog.getByRole('switch').uncheck();
    await dialog.getByRole('button', { name: '保存', exact: true }).click();
    await dialog.waitFor({ state: 'hidden' });
    check(tokens.workers.saved && !tokens.workers.enabled, 'Disabling discarded saved token');
    await view.getByRole('button', { name: 'Pages', exact: true }).click();
    await view.getByRole('button', { name: 'Token', exact: true }).click();
    dialog = view.getByRole('dialog');
    await dialog.getByLabel('独立 API Token', { exact: true }).fill('fixture-pages-token');
    await dialog.getByRole('switch').check();
    await dialog.getByRole('button', { name: '保存', exact: true }).click();
    await dialog.waitFor({ state: 'hidden' });
    check(tokens.pages.enabled && !tokens.workers.enabled, 'Pages overwrote Workers override');
    await view.goto(`${baseURL}/dns/`);
    await view.getByRole('button', { name: 'Token', exact: true }).click();
    dialog = view.getByRole('dialog');
    check(await dialog.getByRole('switch').isDisabled(), 'Empty DNS override switch enabled');
    await dialog.getByLabel('独立 API Token', { exact: true }).fill('fixture-dns-token');
    await dialog.getByRole('switch').check();
    await dialog.getByRole('button', { name: '保存', exact: true }).click();
    await dialog.waitFor({ state: 'hidden' });
    for (const width of [390, 1280]) {
      await view.setViewportSize({ width, height: 900 });
      await view.getByRole('button', { name: 'Token', exact: true }).click();
      dialog = view.getByRole('dialog');
      await dialog.waitFor();
      const size = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialog: document.querySelector('dialog')?.getBoundingClientRect().width }));
      sizes.push(size);
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/token-dns-${width}.png`, fullPage: true });
      check(size.scroll <= width && size.dialog <= width, 'Token dialog overflow');
      await dialog.getByRole('button', { name: '关闭', exact: true }).click();
      await view.goto(`${baseURL}/cloudflare/`);
      await view.getByRole('button', { name: '设置全局 Token', exact: true }).click();
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/token-global-${width}.png`, fullPage: true });
      await view.getByRole('dialog').getByRole('button', { name: '关闭', exact: true }).click();
      await view.goto(`${baseURL}/dns/`);
    }
    check(errors.length === 0, `Page errors: ${errors.join('; ')}`);
    return { calls, sizes, errors };
  } finally { await context.close(); }
}
