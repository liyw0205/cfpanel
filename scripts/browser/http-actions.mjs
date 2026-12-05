export default async function httpActions(page, { assetURL = 'http://127.0.0.1:19119', scenario = 'authorization', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage();
  const origin = 'http://cfpanel-http.test:19119';
  const id = '11111111-2222-4333-8444-555555555555', taskId = '0123456789abcdef01234567';
  const errors = [], expectedNetworkErrors = [], writes = [];
  let tasks = [], items = [], failNext = true;
  const checkedAt = new Date().toISOString();
  const cloudflare = { state: scenario === 'authorization' ? 'missing' : 'authorized', certificatePresent: scenario !== 'authorization', checkedAt, stale: false };
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  view.on('pageerror', error => errors.push(error.message));
  view.on('console', message => {
    if (message.type() !== 'error') return;
    if (message.text() === 'Failed to load resource: the server responded with a status of 409 (Conflict)') expectedNetworkErrors.push(message.text());
    else errors.push(message.text());
  });
  await view.addInitScript(() => {
    window.__httpStreams = [];
    window.EventSource = class extends EventTarget {
      constructor(url) { super(); this.url = url; window.__httpStreams.push(this); }
      close() {}
    };
  });
  const emit = async () => view.evaluate(data => window.__httpStreams.find(stream => stream.url === '/api/events').dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare, tunnels: { items, checkedAt, stale: false }, update: {} });
  await view.route(`${origin}/**`, async route => {
    const request = route.request(), path = request.url().slice(origin.length).split('?')[0];
    if (!path.startsWith('/api/')) return route.fulfill({ response: await route.fetch({ url: `${assetURL}${request.url().slice(origin.length)}` }) });
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      writes.push({ path, method: request.method(), body: request.postData() ? request.postDataJSON() : undefined, headers: request.headers() });
      if (path === `/api/tasks/${taskId}/cancel`) {
        tasks = [{ ...tasks[0], state: 'cancelled', canCancel: false, url: undefined }];
        return send({ ok: true });
      }
      check(path === (scenario === 'authorization' ? '/api/cloudflare/login' : '/api/tunnels'), `Unexpected write: ${path}`);
      if (failNext) { failNext = false; return send({ error: { code: 'task_conflict', message: 'fixture task conflict' } }, 409); }
      const task = { taskId, kind: scenario === 'authorization' ? 'cloudflare.login' : 'tunnel.create', targetId: scenario === 'authorization' ? 'cloudflare' : id, state: scenario === 'authorization' ? 'waiting_user' : 'succeeded', phase: scenario === 'authorization' ? 'waiting_user' : 'saving_local_configuration', canCancel: scenario === 'authorization', startedAt: checkedAt, bytes: 0, total: 0 };
      if (scenario === 'authorization') task.url = 'https://dash.cloudflare.com/argotunnel?token=fixture';
      else {
        task.result = { id, tunnelCreated: true, configReady: true };
        items = [{ id, name: 'http-fixture', originUrl: 'http://localhost:80', protocol: 'auto', revision: 1, ownership: 'managed', localConfigState: 'valid', runtimeMode: 'process', localRuntimeState: 'stopped', remoteState: 'inactive', connections: 0, autoStart: false, credentialsPresent: true }];
      }
      tasks = [task];
      return send(task, 202);
    }
    if (path === '/api/auth/state') return send({ setupRequired: false });
    if (path === '/api/auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === '/api/status') return send({ version: 'v0.1.0', port: 19119, configuredPort: 19119, dataDir: '/fixture', startedAt: checkedAt });
    if (path === '/api/config') return send({ schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119, publicBaseUrl: '' }, cloudflared: { binaryMode: 'managed', checkIntervalHours: 24 }, runtime: { mode: 'process', systemdScope: 'user', autoStartDefault: false }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto', checkIntervalHours: 24 } });
    if (path === '/api/cloudflared/status') return send({ installed: true, usable: true, currentVersion: '2026.12.0', platform: 'linux/arm64', binaryMode: 'managed' });
    if (path === '/api/cloudflare/status') return send(cloudflare);
    if (path === '/api/tunnels') return send({ items, checkedAt, stale: false });
    if (path === '/api/tasks') return send({ items: tasks });
    if (path === '/api/update/sources') return send({ items: [] });
    throw new Error(`Unexpected API: ${path}`);
  });
  try {
    await view.goto(`${origin}/${scenario === 'authorization' ? 'cloudflare' : 'tunnels'}`);
    const capability = await view.evaluate(() => ({ secure: isSecureContext, randomUUID: typeof crypto.randomUUID, getRandomValues: typeof crypto.getRandomValues }));
    check(!capability.secure && capability.randomUUID === 'undefined' && capability.getRandomValues === 'function', `Not an ordinary HTTP context: ${JSON.stringify(capability)}`);
    let button;
    if (scenario === 'authorization') button = view.getByRole('button', { name: '开始授权', exact: true });
    else {
      await view.getByRole('button', { name: '创建隧道', exact: true }).click();
      await view.getByRole('textbox', { name: '远端名称', exact: true }).fill('http-fixture');
      button = view.getByRole('button', { name: '创建', exact: true });
    }
    await button.waitFor({ timeout: 10000 });
    const request = view.waitForRequest(request => request.method() === 'POST' && request.url().endsWith(scenario === 'authorization' ? '/api/cloudflare/login' : '/api/tunnels'), { timeout: 3000 });
    await button.click();
    await request;
    await view.getByText('fixture task conflict', { exact: true }).waitFor();
    check(await button.isEnabled(), 'Failed request left the action busy');
    const accepted = view.waitForResponse(response => response.status() === 202 && response.url().endsWith(scenario === 'authorization' ? '/api/cloudflare/login' : '/api/tunnels'));
    await button.click();
    await accepted;
    if (scenario === 'authorization') {
      await emit();
      const link = view.getByRole('link', { name: '打开 Cloudflare', exact: true });
      await link.waitFor();
      check(await link.getAttribute('href') === tasks[0].url && await button.isDisabled(), 'Authorization task did not show its URL or remain exclusive');
      const cancelled = view.waitForResponse(response => response.url().endsWith(`/api/tasks/${taskId}/cancel`));
      await view.getByRole('button', { name: '取消任务', exact: true }).click();
      await cancelled;
      await emit();
      await view.getByText('已取消', { exact: true }).waitFor();
      check(await button.isEnabled(), 'Cancelling authorization left the action disabled');
    } else {
      await view.getByText('任务已创建', { exact: true }).waitFor();
      await emit();
      await view.getByText('http-fixture', { exact: true }).waitFor();
      check(await view.locator('dialog').count() === 0 && items[0].localRuntimeState === 'stopped' && !items[0].autoStart, 'Create did not finish with stopped defaults');
      check(await view.getByRole('button', { name: '启动隧道', exact: true }).isEnabled() && await view.getByRole('button', { name: '停止隧道', exact: true }).isDisabled() && !await view.getByRole('checkbox', { name: 'http-fixture 自动启动', exact: true }).isChecked(), 'Created tunnel controls do not show stopped defaults');
    }
    const commands = writes.filter(write => write.path !== `/api/tasks/${taskId}/cancel`);
    check(commands.length === 2 && commands.every(write => write.headers['x-csrf-token'] === 'fixture-csrf' && /^[a-f0-9]{32}$/.test(write.headers['idempotency-key'])) && commands[0].headers['idempotency-key'] === commands[1].headers['idempotency-key'], 'HTTP action lost CSRF or retry idempotency');
    if (scenario !== 'authorization') check(commands.every(write => write.body.name === 'http-fixture' && !write.body.startAfterCreate && !write.body.autoStart), 'Create request changed defaults');
    const dimensions = [];
    for (const width of [320, 390, 768, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      dimensions.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/http-${scenario}-${width}.png`, fullPage: true });
    }
    check(dimensions.every(size => size.scroll <= size.width) && errors.length === 0 && expectedNetworkErrors.length === 1, `Overflow or errors: ${JSON.stringify({ dimensions, errors, expectedNetworkErrors })}`);
    return { scenario, capability, requestSent: true, failureReleasedBusy: true, retryKeyPreserved: true, taskDisplayed: true, dimensions, errors, expectedNetworkErrors };
  } catch (error) {
    throw new Error(`${scenario}: ${error.message}\nWrites: ${writes.length}\nErrors: ${JSON.stringify(errors)}\nPage: ${await view.locator('body').innerText()}`);
  } finally { await context.close(); }
}
