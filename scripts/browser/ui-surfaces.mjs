export default async function uiSurfaces(page, { baseURL = 'http://127.0.0.1:19119', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage(), errors = [], expectedNetworkErrors = [], writes = [], dimensions = [];
  const checkedAt = new Date().toISOString(), id = '11111111-2222-4333-8444-555555555555';
  const item = { id, name: 'edge-service-with-a-long-but-valid-name', originUrl: 'http://localhost:80', protocol: 'auto', revision: 1, ownership: 'managed', localConfigState: 'valid', runtimeMode: 'process', localRuntimeState: 'running', remoteState: 'connected', connections: 2, autoStart: false, credentialsPresent: true };
  const cloudflare = { state: 'authorized', certificatePresent: true, checkedAt, stale: false };
  const config = { schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119, publicBaseUrl: '' }, cloudflared: { binaryMode: 'managed', checkIntervalHours: 24 }, runtime: { mode: 'process', systemdScope: 'user', autoStartDefault: false }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto', checkIntervalHours: 24 } };
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  let releaseClear, signalClear, clearAttempts = 0, panelAutoStart = true, failPanelChange = false, panelSupported = true;
  const panelStatus = () => ({ supported: panelSupported, installed: panelSupported, available: panelSupported, enabled: panelAutoStart, bootReady: true, scope: 'system', unit: 'cfpanel.service', ...(!panelSupported ? { error: '当前环境不支持面板 systemd 服务' } : {}) });
  const pendingClear = new Promise(resolve => { releaseClear = resolve; });
  const clearStarted = new Promise(resolve => { signalClear = resolve; });
  view.on('pageerror', error => errors.push(error.message));
  view.on('console', message => {
    if (message.type() !== 'error') return;
    if (message.text() === 'Failed to load resource: the server responded with a status of 409 (Conflict)') expectedNetworkErrors.push(message.text());
    else errors.push(message.text());
  });
  await view.addInitScript(() => {
    window.__surfaceStreams = [];
    window.EventSource = class extends EventTarget {
      constructor(url) { super(); this.url = url; window.__surfaceStreams.push(this); }
      close() {}
    };
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async value => { window.__surfaceClipboard = value; } } });
  });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      if (path === 'panel-service') {
        writes.push(path);
        if (failPanelChange) {
          failPanelChange = false;
          return send({ error: { code: 'task_conflict', message: 'fixture service failure' } }, 409);
        }
        panelAutoStart = request.postDataJSON().enabled;
        return send(panelStatus());
      }
      writes.push(path);
      check(path === 'cloudflare/logout', `Unexpected write: ${path}`);
      if (++clearAttempts === 1) {
        signalClear();
        await pendingClear;
        return send({ error: { code: 'task_conflict', message: 'fixture clear failed' } }, 409);
      }
      return send({ taskId: '0123456789abcdef01234567', targetId: 'cloudflare', kind: 'cloudflare.clear', state: 'queued', phase: 'queued', canCancel: true, startedAt: checkedAt }, 202);
    }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') return send({ version: 'v0.1.0', port: 19119, configuredPort: 19119, dataDir: '/fixture', startedAt: checkedAt });
    if (path === 'config') return send(config);
    if (path === 'panel-service') return send(panelStatus());
    if (path === 'cloudflared/status') return send({ installed: true, usable: true, currentVersion: '2026.12.0', platform: 'linux/arm64', binaryMode: 'managed' });
    if (path === 'cloudflare/status') return send(cloudflare);
    if (path === 'tunnels') return send({ items: [item], checkedAt, stale: false });
    if (path === 'tasks') return send({ items: [] });
    if (path === 'backups') return send({ items: [], limit: 5 });
    if (path === 'update/sources' || path === 'panel-update/sources') return send({ items: [{ id: 'direct', name: '官方直连' }] });
    if (path === 'panel-update/state') return send({ phase: 'idle' });
    if (path === 'cloudflared/update') return send({ current: '2026.12.0', latest: '2026.12.1', available: true, installable: true, stale: false, checkedAt });
    if (path === `tunnels/${id}/logs`) return send({ lines: Array.from({ length: 20 }, (_, index) => `fixture log ${index}: tunnel connector ready`) });
    throw new Error(`Unexpected API: ${path}`);
  });
  const visit = async (path, title) => {
    await view.goto(`${baseURL}/${path}`);
    await view.getByRole('heading', { name: title, exact: true, level: 1 }).waitFor();
    await view.evaluate(data => window.__surfaceStreams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks: [], cloudflare, tunnels: { items: [item], checkedAt, stale: false }, update: {} });
  };
  try {
    const pages = { overview: '概览', tunnels: '隧道管理', cloudflare: 'Cloudflare 授权', cloudflared: 'cloudflared', 'panel-update': '面板更新', backups: '备份管理', settings: '设置', account: '管理认证' };
    for (const [path, title] of Object.entries(pages)) {
      for (const width of [320, 390, 768, 1440]) {
        await view.setViewportSize({ width, height: 900 });
        await visit(path, title);
        const size = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, frames: [...document.querySelectorAll('.tool-frame')].map(element => ({ radius: getComputedStyle(element).borderRadius, border: getComputedStyle(element).borderTopWidth, width: element.getBoundingClientRect().width, scroll: element.scrollWidth })), nested: document.querySelectorAll('.tool-frame .tool-frame').length }));
        check(size.scroll <= width && size.nested === 0 && size.frames.length > 0 && size.frames.every(frame => frame.radius === '8px' && frame.border === '1px' && frame.scroll <= frame.width), `Overflow or invalid tool frames on ${path}: ${JSON.stringify(size)}`);
        dimensions.push({ page: path, width, scroll: size.scroll });
        if (screenshotDir && [390, 1440].includes(width) && ['overview', 'tunnels', 'cloudflare', 'cloudflared', 'settings'].includes(path)) await view.screenshot({ path: `${screenshotDir}/${path}-${width}.png`, fullPage: true });
      }
    }
    await visit('overview', '概览');
    const theme = await view.evaluate(() => {
      const button = document.querySelector('button.primary'), style = getComputedStyle(button);
      const luminance = color => color.match(/[\d.]+/g).slice(0, 3).map(value => { const channel = Number(value) / 255; return channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4; }).reduce((total, value, index) => total + value * [0.2126, 0.7152, 0.0722][index], 0);
      const a = luminance(style.color), b = luminance(style.backgroundColor);
      return { accent: getComputedStyle(document.documentElement).getPropertyValue('--accent').trim(), contrast: (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05), metrics: document.querySelectorAll('.summary > div').length };
    });
    check(theme.accent === '#f6821f' && theme.contrast >= 4.5 && theme.metrics === 6, `Invalid brand theme/contrast: ${JSON.stringify(theme)}`);
    for (const width of [390, 1440]) {
      await view.setViewportSize({ width, height: width === 390 ? 640 : 900 });
      await visit('tunnels', '隧道管理');
      await view.getByRole('button', { name: '查看隧道', exact: true }).click();
      const dialog = view.getByRole('dialog', { name: item.name, exact: true });
      await dialog.getByRole('button', { name: '日志', exact: true }).click();
      await dialog.locator('.tunnel-log pre').getByText('fixture log 0:', { exact: false }).waitFor();
      await dialog.getByRole('button', { name: '复制日志', exact: true }).click();
      await dialog.getByRole('status').getByText('日志已复制', { exact: true }).waitFor();
      const geometry = await dialog.evaluate(element => {
        const toast = element.querySelector('.dialog-toast'), body = element.querySelector('.editor-body'), heading = element.querySelector('.editor-heading');
        const t = toast.getBoundingClientRect(), b = body.getBoundingClientRect(), h = heading.getBoundingClientRect();
        return { position: getComputedStyle(toast).position, toastVisible: toast.contains(document.elementFromPoint(t.x + t.width / 2, t.y + t.height / 2)), ordered: h.bottom <= t.top && t.bottom <= b.top, closeVisible: h.top >= 0 && h.bottom <= innerHeight, bodyScroll: body.scrollHeight, bodyHeight: body.clientHeight, width: innerWidth, scroll: document.documentElement.scrollWidth };
      });
      check(geometry.position === 'static' && geometry.toastVisible && geometry.ordered && geometry.closeVisible && geometry.scroll <= width && (width !== 390 || geometry.bodyScroll > geometry.bodyHeight), `Dialog/toast overlap: ${JSON.stringify(geometry)}`);
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/dialog-toast-${width}.png`, fullPage: true });
      await dialog.getByRole('button', { name: '关闭提示', exact: true }).click();
      await view.keyboard.press('Escape');
      check(await view.getByRole('dialog').count() === 0, 'Escape did not dismiss the idle dialog');
    }
    await visit('cloudflared', 'cloudflared');
    await view.getByRole('button', { name: '检查更新', exact: true }).click();
    await view.getByRole('button', { name: '更新 cloudflared', exact: true }).click();
    await view.getByRole('dialog', { name: '安装 cloudflared', exact: true }).waitFor();
    await view.keyboard.press('Escape');
    check(writes.length === 0, 'Cancelled installation issued a write');
    await visit('cloudflare', 'Cloudflare 授权');
    await view.getByRole('button', { name: '清除本机授权', exact: true }).click();
    const clearDialog = view.getByRole('dialog', { name: '清除本机 Cloudflare 授权', exact: true });
    await clearDialog.getByRole('button', { name: '确认清除', exact: true }).click();
    await clearStarted;
    await view.keyboard.press('Escape');
    check(await clearDialog.count() === 1 && await clearDialog.getByRole('button', { name: '关闭', exact: true }).isDisabled(), 'Busy dialog could be dismissed');
    releaseClear();
    await clearDialog.getByRole('alert').getByText('任务冲突或状态已变化，请等待现有任务完成并核对状态。', { exact: true }).waitFor();
    check(await clearDialog.getByRole('button', { name: '确认清除', exact: true }).isEnabled(), 'Inline dialog error left the action busy');
    await clearDialog.getByRole('button', { name: '确认清除', exact: true }).click();
    await view.getByRole('status').getByText('清除授权任务已创建', { exact: true }).waitFor();
    check(await clearDialog.count() === 0 && await view.locator('.toast:not(.dialog-toast)').count() === 1, 'Closed dialog swallowed the task-created toast');
    for (const width of [390, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      panelSupported = true;
      await visit('settings', '设置');
      const autoStart = view.getByRole('checkbox', { name: '面板开机自启', exact: true });
      await autoStart.uncheck();
      await view.getByRole('status').getByText('面板开机自启已关闭', { exact: true }).waitFor();
      check(!panelAutoStart, 'Disabling panel autostart did not update state');
      await autoStart.check();
      await view.getByRole('status').getByText('面板开机自启已开启', { exact: true }).waitFor();
      failPanelChange = true;
      await autoStart.uncheck();
      await view.getByRole('alert').getByText('任务冲突或状态已变化，请等待现有任务完成并核对状态。', { exact: true }).waitFor();
      await view.waitForFunction(() => { const input = [...document.querySelectorAll('input[type="checkbox"]')].find(element => element.parentElement.textContent.trim() === '面板开机自启'); return input?.checked && !input.disabled; });
      check(panelAutoStart, 'Failed panel change modified its actual state');
      await view.getByRole('button', { name: '刷新面板服务状态', exact: true }).click();
      await view.waitForFunction(() => document.querySelectorAll('[role="alert"]').length === 0);
      panelSupported = false;
      await view.getByRole('button', { name: '刷新面板服务状态', exact: true }).click();
      await view.getByText('当前环境不支持面板 systemd 服务', { exact: true }).waitFor();
      check(await autoStart.count() === 0, 'Unsupported environment exposed panel autostart');
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/panel-service-unsupported-${width}.png`, fullPage: true });
    }
    check(panelAutoStart && writes.filter(path => path === 'panel-service').length === 6 && writes.filter(path => path !== 'panel-service').join(',') === 'cloudflare/logout,cloudflare/logout' && errors.length === 0 && expectedNetworkErrors.length === 3, `Unexpected writes/errors: ${JSON.stringify({ writes, errors, expectedNetworkErrors })}`);
    return { theme, toolFrames: true, dialogToastUnobstructed: true, dialogScroll: true, escapeIdleAndBusy: true, cancellationWithoutWrite: true, dialogErrorVisible: true, taskToastAfterClose: true, panelAutostartEnableDisable: true, panelServiceFailureRecovery: true, unsupportedPanelService: true, dimensions, errors, expectedNetworkErrors };
  } catch (error) {
    throw new Error(`${error.message}\nErrors: ${JSON.stringify(errors)}\nPage: ${await view.locator('body').innerText()}`);
  } finally { releaseClear(); await context.close(); }
}
