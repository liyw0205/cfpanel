export default async function deleteCleanup(page, { baseURL = 'http://127.0.0.1:19119', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage();
  const id = '11111111-2222-4333-8444-555555555555', taskId = '0123456789abcdef01234567';
  const name = 'cleanup-fixture-with-a-long-name';
  const original = { taskId, kind: 'tunnel.delete', targetId: id, state: 'partial', phase: 'cleaning_local_tunnel', error: 'local cleanup failed', canCancel: false, startedAt: new Date().toISOString(), bytes: 0, total: 0, result: { id, name, remoteDeleted: true, localCleaned: false, cleanupPending: true, localStateHash: 'a'.repeat(64), localRuntimeMode: 'process', dnsPreserved: true } };
  const legacy = { ...original, taskId: 'aaaaaaaaaaaaaaaaaaaaaaaa', result: { ...original.result, name: 'legacy-fixture', localStateHash: undefined } };
  const cloudflare = { state: 'missing', certificatePresent: false, stale: true };
  const snapshot = { items: [], stale: true, checkedAt: original.startedAt };
  const errors = [], expectedNetworkErrors = [], writes = [];
  let tasks = [original, legacy], failNext = true, held;
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  view.on('pageerror', error => errors.push(error.message));
  view.on('console', message => {
    if (message.type() !== 'error') return;
    if (message.text() === 'Failed to load resource: the server responded with a status of 409 (Conflict)') expectedNetworkErrors.push(message.text());
    else errors.push(message.text());
  });
  await view.addInitScript(({ tasks, cloudflare, snapshot }) => {
    window.__cleanupStreams = [];
    window.EventSource = class extends EventTarget {
      constructor(url) {
        super(); this.url = url; window.__cleanupStreams.push(this);
        if (url === '/api/events') setTimeout(() => this.dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify({ tasks, cloudflare, tunnels: snapshot, update: {} }) })), 0);
      }
      close() {}
    };
  }, { tasks, cloudflare, snapshot });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      writes.push({ path, body: request.postDataJSON(), headers: request.headers() });
      check(path === `tasks/${taskId}/cleanup`, `Unexpected mutation: ${path}`);
      if (failNext) { failNext = false; return send({ error: { code: 'cleanup_unavailable', message: 'fixture cleanup unavailable' } }, 409); }
      held(route);
      return;
    }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') return send({ version: 'v0.1.0', port: 19119, configuredPort: 19119, dataDir: '/fixture', startedAt: original.startedAt });
    if (path === 'config') return send({ schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119, publicBaseUrl: '' }, cloudflared: { binaryMode: 'managed', checkIntervalHours: 24 }, runtime: { mode: 'process', systemdScope: 'user', autoStartDefault: false }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto', checkIntervalHours: 24 } });
    if (path === 'cloudflared/status') return send({ installed: false, usable: false, platform: 'linux/arm64', binaryMode: 'managed' });
    if (path === 'cloudflare/status') return send(cloudflare);
    if (path === 'tunnels') return send(snapshot);
    if (path === 'tasks') return send({ items: tasks });
    if (path === 'update/sources') return send({ items: [] });
    throw new Error(`Unexpected fixture API: ${path}`);
  });
  try {
    await view.goto(`${baseURL}/logs`);
    await view.getByRole('tab', { name: /^隧道/ }).click();
    const open = view.getByRole('button', { name: '清理本地残留', exact: true });
    await open.waitFor({ timeout: 10000 });
    check(await open.count() === 1 && await open.isEnabled(), 'Legacy cleanup was offered or missing authorization blocked local cleanup');
    await open.click();
    const input = view.getByRole('textbox', { name: '输入隧道名称确认', exact: true });
    const submit = view.getByRole('button', { name: '确认清理', exact: true });
    check(await submit.isDisabled(), 'Empty confirmation was accepted');
    await input.fill('wrong-name');
    check(await submit.isDisabled(), 'Wrong confirmation was accepted');
    await view.getByRole('button', { name: '关闭', exact: true }).click();
    check(writes.length === 0, 'Cancelling cleanup sent a mutation');
    await open.click();
    await input.fill(name);
    const dimensions = [];
    for (const width of [320, 390, 768, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      dimensions.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialogScroll: document.querySelector('dialog').scrollWidth, dialogWidth: document.querySelector('dialog').clientWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/cleanup-${width}.png`, fullPage: true });
    }
    check(dimensions.every(size => size.scroll <= size.width && size.dialogScroll <= size.dialogWidth), 'Cleanup dialog or tasks overflow');
    await submit.click();
    await view.getByRole('alert').getByText('当前任务不能重试本地清理，请核对状态。', { exact: true }).waitFor();
    check(await input.inputValue() === name && await submit.isEnabled(), 'Failure lost confirmation or disabled retry');
    const pending = new Promise(resolve => { held = resolve; });
    await submit.click();
    const route = await pending;
    check(await submit.isDisabled() && await input.isDisabled(), 'Pending cleanup can be submitted twice');
    const cleanup = { ...original, taskId: 'bbbbbbbbbbbbbbbbbbbbbbbb', kind: 'tunnel.cleanup', state: 'queued', phase: 'queued', error: undefined, result: undefined };
    await route.fulfill({ status: 202, contentType: 'application/json', body: JSON.stringify(cleanup) });
    await view.getByText('本地清理任务已创建', { exact: true }).waitFor();
    check(await view.locator('dialog').count() === 0, 'Successful request left confirmation open');
    tasks = [{ ...cleanup, state: 'succeeded', result: { id, name, remoteDeleted: true, localCleaned: true, dnsPreserved: true } }, { ...original, state: 'succeeded', error: undefined, result: { ...original.result, cleanupPending: undefined, localCleaned: true, localCleanupRetried: true } }, legacy];
    await view.evaluate(({ tasks, cloudflare, snapshot }) => window.__cleanupStreams.find(stream => stream.url === '/api/events').dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify({ tasks, cloudflare, tunnels: snapshot, update: {} }) })), { tasks, cloudflare, snapshot });
    await view.getByText('清理隧道本地残留', { exact: true }).waitFor();
    check(await open.count() === 0, 'Resolved cleanup still has a retry entry');
    check(writes.length === 2 && writes.every(write => write.body.confirmName === name && write.headers['x-csrf-token'] === 'fixture-csrf' && write.headers['idempotency-key']) && writes[0].headers['idempotency-key'] === writes[1].headers['idempotency-key'], 'Cleanup request lacks confirmation, CSRF or stable idempotency key');
    check(errors.length === 0 && expectedNetworkErrors.length === 1, `Browser errors: ${JSON.stringify({ errors, expectedNetworkErrors })}`);
    return { localOnly: true, noAuthorizationRequired: true, legacyHidden: true, confirmationRequired: true, cancelledWithoutRequest: true, errorRetry: true, pendingProtected: true, completedEntryRemoved: true, dimensions, errors, expectedNetworkErrors };
  } catch (error) {
    throw new Error(`${error.message}\nPage: ${await view.locator('body').innerText()}\nErrors: ${JSON.stringify(errors)}`);
  } finally { await context.close(); }
}
