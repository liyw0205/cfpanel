export default async function httpClipboard(page, { assetURL = 'http://127.0.0.1:19119', scenario = 'uuid', deny = false, screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 390, height: 844 } });
  const view = await context.newPage();
  const origin = 'http://cfpanel-copy.test:19119';
  const id = '11111111-2222-4333-8444-555555555555';
  const url = 'https://dash.cloudflare.com/argotunnel?token=fixture-copy';
  const lines = ['INF Starting fixture tunnel', 'INF Registered fixture connection'];
  const checkedAt = new Date().toISOString();
  const item = { id, name: 'copy-fixture', originUrl: 'http://localhost:80', protocol: 'auto', revision: 1, ownership: 'managed', localConfigState: 'valid', runtimeMode: 'process', localRuntimeState: 'running', remoteState: 'connected', connections: 1, autoStart: false, credentialsPresent: true };
  const task = { taskId: '0123456789abcdef01234567', kind: 'cloudflare.login', targetId: 'cloudflare', state: 'waiting_user', phase: 'waiting_user', canCancel: true, url, startedAt: checkedAt, bytes: 0, total: 0 };
  const errors = [], writes = [];
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  view.on('pageerror', error => errors.push(error.message));
  view.on('console', message => { if (message.type() === 'error') errors.push(message.text()); });
  await view.addInitScript(({ deny }) => {
    window.EventSource = class extends EventTarget { close() {} };
    window.__copies = [];
    window.__copyAccepted = false;
    document.addEventListener('copy', () => {
      const input = document.activeElement;
      window.__copies.push({ text: input instanceof HTMLTextAreaElement ? input.value : '', modal: !!input?.closest('dialog[open]') });
    });
    const exec = document.execCommand.bind(document);
    document.execCommand = (...args) => {
      window.__copyAccepted = deny ? false : exec(...args);
      return window.__copyAccepted;
    };
  }, { deny });
  await view.route(`${origin}/**`, async route => {
    const request = route.request(), path = request.url().slice(origin.length).split('?')[0];
    if (!path.startsWith('/api/')) return route.fulfill({ response: await route.fetch({ url: `${assetURL}${request.url().slice(origin.length)}` }) });
    if (request.method() !== 'GET') writes.push(path);
    check(request.method() === 'GET', `Unexpected API write: ${request.method()} ${path}`);
    const send = data => route.fulfill({ contentType: 'application/json', body: JSON.stringify(data) });
    if (path === '/api/auth/state') return send({ setupRequired: false });
    if (path === '/api/auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === '/api/status') return send({ version: 'v0.1.0', port: 19119, configuredPort: 19119, dataDir: '/fixture', startedAt: checkedAt });
    if (path === '/api/config') return send({ schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119, publicBaseUrl: '' }, cloudflared: { binaryMode: 'managed', checkIntervalHours: 24 }, runtime: { mode: 'process', systemdScope: 'user', autoStartDefault: false }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto', checkIntervalHours: 24 } });
    if (path === '/api/cloudflared/status') return send({ installed: true, usable: true, currentVersion: '2026.12.0', platform: 'linux/arm64', binaryMode: 'managed' });
    if (path === '/api/cloudflare/status') return send({ state: 'authorized', certificatePresent: true, checkedAt, stale: false });
    if (path === '/api/tunnels') return send({ items: [item], checkedAt, stale: false });
    if (path === '/api/tasks') return send({ items: scenario === 'authorization' ? [task] : [] });
    if (path === '/api/update/sources') return send({ items: [] });
    if (path === `/api/tunnels/${id}/logs`) return send({ lines });
    throw new Error(`Unexpected API: ${path}`);
  });
  try {
    await view.goto(`${origin}/${scenario === 'authorization' ? 'cloudflare' : 'tunnels'}`);
    const capability = await view.evaluate(() => ({ secure: isSecureContext, clipboard: typeof navigator.clipboard }));
    check(!capability.secure && capability.clipboard === 'undefined', 'Test must use the real nonsecure HTTP clipboard capability');
    if (scenario !== 'authorization') await view.getByRole('button', { name: '查看隧道', exact: true }).click();
    if (scenario === 'logs') {
      await view.getByRole('dialog').getByRole('button', { name: '日志', exact: true }).click();
      await view.getByText(lines.join('\n'), { exact: true }).waitFor();
    }
    const label = scenario === 'logs' ? '复制日志' : scenario === 'authorization' ? '复制授权链接' : '复制 UUID';
    const button = view.getByRole('button', { name: label, exact: true });
    await button.click();
    const result = await view.evaluate(() => ({ copies: window.__copies, accepted: window.__copyAccepted, leftover: document.querySelectorAll('textarea').length }));
    const expected = scenario === 'logs' ? lines.join('\n') : scenario === 'authorization' ? url : id;
    if (deny) {
      await view.getByText(scenario === 'logs' ? '复制日志失败' : '复制失败', { exact: true }).waitFor();
      check(result.copies.length === 0 && !result.accepted && await view.getByText(/^(UUID 已复制|日志已复制|授权链接已复制)$/).count() === 0, 'Denied copy reported success');
    } else {
      check(result.accepted && result.copies.length === 1 && result.copies[0].text === expected, `Copy was not accepted with the expected text: ${JSON.stringify(result)}`);
      check(result.copies[0].modal === (scenario !== 'authorization'), 'Copy selection was outside its active modal');
      await view.getByText(scenario === 'logs' ? '日志已复制' : scenario === 'authorization' ? '授权链接已复制' : 'UUID 已复制', { exact: true }).waitFor();
    }
    check(result.leftover === 0 && await button.evaluate(element => element === document.activeElement), 'Copy left an input or failed to restore focus');
    const dimensions = [];
    for (const width of [320, 390, 768, 1440]) {
      await view.setViewportSize({ width, height: 844 });
      dimensions.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir && [390, 1440].includes(width)) await view.screenshot({ path: `${screenshotDir}/copy-${scenario}-${deny ? 'denied-' : ''}${width}.png`, fullPage: true });
    }
    check(dimensions.every(size => size.scroll <= size.width) && errors.length === 0 && writes.length === 0, `Overflow or errors: ${JSON.stringify({ dimensions, errors, writes })}`);
    return { scenario, deny, capability, copiedExpectedSelection: !deny, commandAccepted: result.accepted, focusRestored: true, temporaryInputRemoved: true, dimensions, errors, writes };
  } finally { await context.close(); }
}
