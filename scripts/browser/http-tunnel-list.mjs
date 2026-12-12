export default async function httpTunnelList(page, { assetURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 960 } });
  const view = await context.newPage(), errors = [], writes = [];
  const origin = 'http://cfpanel-http.test:19119', now = new Date().toISOString();
  const id = '11111111-2222-4333-8444-555555555555';
  const authorization = { state: 'authorized', certificatePresent: true, checkedAt: now, stale: false };
  const accounts = [{ ...authorization, id: 'legacy', name: 'Fixture', revision: 1 }];
  // Legacy snapshots omit accountId and ingress; opening their editor creates a new draft.
  const legacy = { id, name: 'legacy-http', originUrl: 'http://localhost:80', protocol: 'auto', revision: 1, ownership: 'managed', localConfigState: 'valid', runtimeMode: 'process', localRuntimeState: 'stopped', remoteState: 'disconnected', connections: 0, autoStart: false, credentialsPresent: true };
  const remote = { ...legacy, id: '22222222-2222-4333-8444-555555555555', name: 'remote-http', ownership: 'remote_only', localConfigState: 'missing_credentials', credentialsPresent: false };
  const existingRule = { id: 'existing-rule', hostname: 'existing.example.com', service: 'http://localhost:8080' };
  const multi = { ...legacy, id: '33333333-2222-4333-8444-555555555555', name: 'multi-http', configMode: 'ingress', ingress: { rules: [existingRule], fallback: { service: 'http_status:404' } } };
  const items = [legacy, remote, multi], tasks = [];
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  view.setDefaultTimeout(5000);
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => { window.EventSource = class extends EventTarget { close() {} }; });
  await view.route(`${origin}/**`, async route => {
    const request = route.request(), path = request.url().slice(origin.length).split('?')[0];
    if (!path.startsWith('/api/')) return route.fulfill({ response: await route.fetch({ url: `${assetURL}${request.url().slice(origin.length)}` }) });
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      const body = request.postDataJSON();
      check((path === '/api/tunnels' && request.method() === 'POST') || (path === `/api/tunnels/${multi.id}` && request.method() === 'PATCH'), `Unexpected mutation: ${path}`);
      writes.push({ path, body });
      const task = { taskId: writes.length.toString(16).padStart(24, '0'), kind: request.method() === 'PATCH' ? 'tunnel.configure' : 'tunnel.create', targetId: multi.id, state: 'succeeded', phase: 'completed', canCancel: false, startedAt: now, changedAt: now, finishedAt: now, bytes: 0, total: 0 };
      tasks.unshift(task);
      if (request.method() === 'PATCH') Object.assign(multi, body, { revision: multi.revision + 1 });
      return send(task, 202);
    }
    if (path === '/api/auth/state') return send({ setupRequired: false });
    if (path === '/api/auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === '/api/status') return send({ version: 'fixture', port: 19119, startedAt: now });
    if (path === '/api/config') return send({ schemaVersion: 2, revision: 1, server: { bind: '0.0.0.0', port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto' } });
    if (path === '/api/cloudflared/status') return send({ installed: true, usable: true, currentVersion: '2026.12.0', platform: 'linux/amd64' });
    if (path === '/api/cloudflare/status') return send(authorization);
    if (path === '/api/cloudflare/accounts') return send({ items: accounts });
    if (path === '/api/tunnels') return send({ items, checkedAt: now, stale: false });
    if (path === '/api/tasks') return send({ items: tasks });
    if (path === '/api/update/sources') return send({ items: [] });
    if (path === '/api/panel-update') return send({ current: 'fixture', latest: 'fixture', available: false, installable: false, checkedAt: now, stale: false });
    throw new Error(`Unexpected read: ${path}`);
  });
  try {
    await view.goto(`${origin}/tunnels`);
    const capability = await view.evaluate(() => ({ secure: isSecureContext, randomUUID: typeof crypto.randomUUID, getRandomValues: typeof crypto.getRandomValues }));
    check(!capability.secure && capability.randomUUID === 'undefined' && capability.getRandomValues === 'function', 'Expected an ordinary HTTP context');
    await view.getByRole('heading', { name: '隧道列表', exact: true }).waitFor();
    check(await view.getByRole('button', { name: '查看隧道', exact: true }).count() === 3, 'Legacy, remote and ingress tunnels must all remain visible');
    for (const name of ['legacy-http', 'remote-http']) {
      await view.getByRole('row').filter({ hasText: name }).getByRole('button', { name: '查看隧道', exact: true }).click();
      await view.getByRole('dialog').waitFor();
      await view.getByRole('dialog').getByRole('button', { name: '关闭', exact: true }).click();
    }
    await view.getByRole('button', { name: '创建隧道', exact: true }).click();
    let dialog = view.getByRole('dialog');
    await dialog.getByLabel('远端名称', { exact: true }).fill('new-http');
    await dialog.getByLabel('路由模式').selectOption('ingress');
    await dialog.getByRole('button', { name: '添加规则', exact: true }).click();
    await dialog.getByLabel('Hostname', { exact: true }).nth(0).fill('one.example.com');
    await dialog.getByLabel('Hostname', { exact: true }).nth(1).fill('two.example.com');
    const created = view.waitForResponse(response => response.url() === `${origin}/api/tunnels` && response.request().method() === 'POST');
    await dialog.getByRole('button', { name: '创建', exact: true }).click();
    await created;
    await dialog.waitFor({ state: 'hidden' });
    const createdIDs = writes[0].body.ingress.rules.map(rule => rule.id);
    check(createdIDs.length === 2 && new Set(createdIDs).size === 2 && createdIDs.every(value => /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(value)), 'HTTP rule IDs must be valid and distinct');
    check(!writes[0].body.autoStart && !writes[0].body.startAfterCreate, 'Creation defaults changed');
    await view.getByRole('row').filter({ hasText: 'multi-http' }).getByRole('button', { name: '查看隧道', exact: true }).click();
    dialog = view.getByRole('dialog');
    await dialog.getByRole('button', { name: '添加规则', exact: true }).click();
    await dialog.getByLabel('Hostname', { exact: true }).nth(1).fill('added.example.com');
    const saved = view.waitForResponse(response => response.url() === `${origin}/api/tunnels/${multi.id}` && response.request().method() === 'PATCH');
    await dialog.getByRole('button', { name: '保存', exact: true }).click();
    await saved;
    check(writes[1].body.ingress.rules[0].id === existingRule.id && !createdIDs.includes(writes[1].body.ingress.rules[1].id), 'Editing must preserve existing IDs and generate a distinct new ID');
    await dialog.getByRole('button', { name: '关闭', exact: true }).click();
    const dimensions = [];
    for (const width of [390, 1440]) {
      await view.setViewportSize({ width, height: 960 });
      dimensions.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/http-tunnel-list-${width}.png`, fullPage: true });
    }
    await view.reload();
    await view.getByRole('heading', { name: '隧道列表', exact: true }).waitFor();
    check(await view.getByRole('button', { name: '查看隧道', exact: true }).count() === 3, 'Reload lost tunnel rows');
    check(dimensions.every(size => size.scroll <= size.width) && errors.length === 0, `Overflow or runtime errors: ${JSON.stringify({ dimensions, errors })}`);
    return { capability, tunnels: 3, creationAndEditing: true, existingIDsPreserved: true, dimensions, errors };
  } catch (error) { throw new Error(`${error.message}\nRuntime errors: ${errors.join('; ')}`); }
  finally { await context.close(); }
}
