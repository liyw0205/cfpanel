export default async function createResume(page, { baseURL = 'http://127.0.0.1:19129', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage(), errors = [], expectedNetworkErrors = [], writes = [];
  const taskId = '0123456789abcdef01234567', id = '11111111-2222-4333-8444-555555555555';
  const startedAt = new Date().toISOString();
  const original = { taskId, kind: 'tunnel.create', targetId: 'tunnel:create:resume-fixture', state: 'partial', phase: 'creating_remote_tunnel', error: 'fixture lookup unavailable', canCancel: false, canResume: true, startedAt, finishedAt: startedAt, bytes: 0, total: 0, result: { name: 'resume-fixture-with-a-long-name-for-mobile-layout', creationUncertain: true } };
  const manual = { ...original, taskId: 'aaaaaaaaaaaaaaaaaaaaaaaa', canResume: false, result: { name: 'manual-fixture', manualReview: true } };
  const legacy = { ...original, taskId: 'bbbbbbbbbbbbbbbbbbbbbbbb', canResume: undefined };
  const cloudflare = { state: 'authorized', certificatePresent: true, checkedAt: startedAt, stale: false };
  const snapshot = { items: [{ id, name: 'existing-fixture', ownership: 'managed', revision: 1, originUrl: 'http://localhost:80', protocol: 'auto', localConfigState: 'valid', localRuntimeState: 'stopped', runtimeMode: 'process', remoteState: 'disconnected', connections: 0, autoStart: false, credentialsPresent: true }], checkedAt: startedAt, stale: false };
  let tasks = [original, manual, legacy], failNext = true, held;
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  view.on('pageerror', error => errors.push(error.message));
  view.on('console', message => {
    if (message.type() !== 'error') return;
    if (message.text() === 'Failed to load resource: the server responded with a status of 409 (Conflict)') expectedNetworkErrors.push(message.text());
    else errors.push(message.text());
  });
  await view.addInitScript(() => {
    window.__resumeStreams = [];
    window.EventSource = class extends EventTarget {
      constructor(url) { super(); this.url = url; window.__resumeStreams.push(this); }
      close() {}
    };
  });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      writes.push({ path, body: request.postDataJSON(), headers: request.headers() });
      check(path === `tasks/${taskId}/resume`, `Unexpected mutation: ${path}`);
      if (failNext) { failNext = false; return send({ error: { code: 'resume_unavailable', message: 'fixture recovery unavailable' } }, 409); }
      held(route);
      return;
    }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') return send({ version: 'v0.2.0', port: 19119, configuredPort: 19119, dataDir: '/fixture', startedAt });
    if (path === 'config') return send({ schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119, publicBaseUrl: '' }, cloudflared: { binaryMode: 'managed', checkIntervalHours: 24 }, runtime: { mode: 'process', systemdScope: 'user', autoStartDefault: false }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto', checkIntervalHours: 24 } });
    if (path === 'cloudflared/status') return send({ installed: true, usable: true, platform: 'linux/amd64', currentVersion: '2026.12.0', binaryMode: 'managed' });
    if (path === 'cloudflare/status') return send(cloudflare);
    if (path === 'tunnels') return send(snapshot);
    if (path === 'tasks') return send({ items: tasks });
    if (path === 'update/sources') return send({ items: [] });
    throw new Error(`Unexpected fixture API: ${path}`);
  });
  const emit = () => view.evaluate(data => window.__resumeStreams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare, tunnels: snapshot, update: {} });
  try {
    await view.goto(`${baseURL}/logs`);
    await view.getByRole('tab', { name: /^隧道/ }).click();
    const open = view.getByRole('button', { name: '核验并恢复', exact: true });
    await open.waitFor({ timeout: 10000 });
    check(await open.count() === 1 && await open.isEnabled(), 'Recovery missing or offered for legacy/manual-review task');
    await open.click();
    const submit = view.getByRole('button', { name: '确认恢复', exact: true });
    await view.getByText('恢复本机配置，可能继续原先选择的 DNS 和启动操作。不会重复创建隧道，也不会重试结果不确定的 DNS。', { exact: true }).waitFor();
    check(writes.length === 0, 'Opening confirmation started recovery');
    await view.getByRole('button', { name: '关闭', exact: true }).click();
    check(writes.length === 0, 'Cancelling confirmation sent a mutation');
    for (const kind of ['cloudflared.install', 'cloudflare.refresh', 'tunnel.stop', 'backup.restore']) {
      const blocker = { ...manual, taskId: 'cccccccccccccccccccccccc', kind, state: 'running', phase: 'preparing', targetId: kind === 'cloudflared.install' ? 'cloudflared' : id };
      tasks = [original, manual, legacy, { ...manual, taskId: 'dddddddddddddddddddddddd' }, { ...manual, taskId: 'eeeeeeeeeeeeeeeeeeeeeeee' }, blocker];
      await emit();
      check(await open.isDisabled(), `${kind} did not block recovery in filtered tunnel tasks`);
      await view.getByRole('tab', { name: /^全部/ }).click();
      check(await open.isDisabled(), `${kind} did not block recovery in all logs`);
      await view.getByRole('tab', { name: /^隧道/ }).click();
    }
    tasks = [original, manual, legacy]; await emit();
    await open.click();
    tasks = [{ ...original, canResume: false }, manual, legacy]; await emit();
    await view.getByText('任务状态已变化，当前不能恢复。', { exact: true }).waitFor();
    check(await submit.isDisabled() && writes.length === 0, 'Changed state can still be confirmed');
    await view.getByRole('button', { name: '关闭', exact: true }).click();
    tasks = [original, manual, legacy]; await emit();
    await open.click();
    const dimensions = [];
    for (const width of [320, 390, 768, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      dimensions.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialogScroll: document.querySelector('dialog').scrollWidth, dialogWidth: document.querySelector('dialog').clientWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/create-resume-${width}.png`, fullPage: true });
    }
    check(dimensions.every(size => size.scroll <= size.width && size.dialogScroll <= size.dialogWidth), 'Recovery dialog or tasks overflow');
    await submit.click();
    await view.getByRole('alert').getByText('当前任务没有可安全执行的恢复操作。', { exact: true }).waitFor();
    check(await submit.isEnabled(), 'Failure disabled retry or closed confirmation');
    let pending = new Promise(resolve => { held = resolve; });
    await submit.click();
    let route = await pending;
    check(await submit.isDisabled() && await view.getByRole('button', { name: '关闭', exact: true }).isDisabled(), 'Pending recovery allows repeated confirmation or close');
    const recovery = { taskId: 'ffffffffffffffffffffffff', kind: 'tunnel.create.recover', targetId: original.targetId, state: 'queued', phase: 'queued', startedAt, canCancel: true, bytes: 0, total: 0 };
    tasks = [recovery, original, manual, legacy];
    await route.fulfill({ status: 202, contentType: 'application/json', body: JSON.stringify(recovery) });
    await view.getByRole('status').getByText('创建恢复任务已提交', { exact: true }).waitFor();
    check(await view.locator('dialog').count() === 0, 'Accepted recovery left confirmation open');
    await view.getByText('恢复隧道创建', { exact: true }).waitFor();
    check(await open.isDisabled(), 'Accepted recovery did not gate recovery without SSE');
    await view.getByRole('button', { name: '隧道管理', exact: true }).click();
    check(await view.getByRole('button', { name: '启动隧道', exact: true }).isDisabled() && await view.getByRole('button', { name: '创建隧道', exact: true }).isDisabled(), 'Accepted recovery did not gate tunnel actions without SSE');
    await view.getByRole('button', { name: '日志', exact: true }).click();
    await view.getByRole('tab', { name: /^隧道/ }).click();
    tasks = [{ ...recovery, state: 'partial', phase: 'recovering_creation', canCancel: false, finishedAt: new Date().toISOString(), error: 'fixture lookup unavailable' }, original, manual, legacy]; await emit();
    check(await open.isEnabled(), 'Partial recovery lost original retry entry');
    await open.click();
    pending = new Promise(resolve => { held = resolve; });
    await submit.click(); route = await pending;
    const retry = { ...recovery, taskId: '999999999999999999999999' };
    tasks = [retry, original, manual, legacy];
    await route.fulfill({ status: 202, contentType: 'application/json', body: JSON.stringify(retry) });
    await view.getByRole('status').getByText('创建恢复任务已提交', { exact: true }).waitFor();
    tasks = [{ ...retry, state: 'succeeded', phase: 'recovering_creation', canCancel: false, finishedAt: new Date().toISOString(), result: { originalTaskId: taskId, originalState: 'succeeded' } }, { ...original, state: 'succeeded', phase: 'startup_recovery', canResume: false, error: undefined, result: { name: original.result.name, tunnelCreated: true, configReady: true, started: false } }, manual, legacy]; await emit();
    await view.getByText('远端已创建', { exact: true }).waitFor();
    check(await open.count() === 0, 'Completed original still resumable');
    await view.getByRole('button', { name: '隧道管理', exact: true }).click();
    check(await view.getByRole('button', { name: '启动隧道', exact: true }).isEnabled(), 'Completed recovery left actions blocked');
    check(writes.length === 3 && writes.every(write => JSON.stringify(write.body) === '{"confirm":true}' && write.headers['x-csrf-token'] === 'fixture-csrf' && /^[a-f0-9]{32}$/.test(write.headers['idempotency-key'])), 'Recovery lacks explicit confirmation, CSRF or HTTP-compatible request key');
    check(writes[0].headers['idempotency-key'] === writes[1].headers['idempotency-key'] && writes[1].headers['idempotency-key'] !== writes[2].headers['idempotency-key'], 'Transport retry changed key or new recovery reused previous attempt');
    check(errors.length === 0 && expectedNetworkErrors.length === 1, `Browser errors: ${JSON.stringify({ errors, expectedNetworkErrors })}`);
    return { confirmation: true, cancelledWithoutRequest: true, legacyAndManualReviewHidden: true, filteredTaskConflictGuards: true, changedStateGuard: true, failureRetry: true, newAttemptKey: true, immediateSyncWithoutSSE: true, completedEntryRemoved: true, dimensions, errors, expectedNetworkErrors };
  } catch (error) {
    throw new Error(`${error.message}\nPage: ${await view.locator('body').innerText()}\nErrors: ${JSON.stringify(errors)}`);
  } finally { await context.close(); }
}
