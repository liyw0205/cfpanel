export default async function downloadBackups(page, { baseURL = 'http://127.0.0.1:19139', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage(), errors = [], writes = [], sizes = [];
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  const now = new Date().toISOString();
  const sources = ['direct', 'gh-proxy', 'ghfast', 'ghproxy-net', 'ghproxy-icu', 'ghproxy-imciel'].map(id => ({ id, name: id === 'direct' ? 'GitHub 直连' : id }));
  const config = { schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119, publicBaseUrl: '' }, cloudflared: { binaryMode: 'managed', checkIntervalHours: 24 }, runtime: { mode: 'process', systemdScope: 'user', autoStartDefault: false }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto', checkIntervalHours: 24 } };
  let items = [], tasks = [], active = 0, peak = 0, count = 0, restoreFail = false;
  const cloudflare = { state: 'authorized', certificatePresent: true, stale: false, checkedAt: now };
  const tunnels = { items: [], stale: false, checkedAt: now };
  const emit = () => view.evaluate(snapshot => window.__backupStreams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(snapshot) })), { tasks, cloudflare, tunnels, update: {} });
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => { window.__backupStreams = []; window.EventSource = class extends EventTarget { constructor(url) { super(); this.url = url; window.__backupStreams.push(this); } close() {} }; });
  const newItem = () => ({ id: `20261206T120000Z-${(++count).toString(16).padStart(12, '0')}`, name: `cfpanel-backup-${count}-long-file-name.zip`, size: 2048, createdAt: now });
  await view.route('**/api/**', async route => {
    const req = route.request(), path = req.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (req.method() === 'GET') {
      if (path === 'auth/state') return send({ setupRequired: false });
      if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
      if (path === 'status') return send({ version: 'v0.5.0', port: 19119, dataDir: '/fixture/backups', startedAt: now });
      if (path === 'config') return send(config);
      if (path === 'cloudflared/status') return send({ usable: true, installed: true, binaryMode: 'managed', currentVersion: '2026.12.0', platform: 'linux/amd64' });
      if (path === 'cloudflare/status') return send(cloudflare);
      if (path === 'tunnels') return send(tunnels);
      if (path === 'tasks') return send({ items: tasks });
      if (path.endsWith('/sources')) return send({ items: sources });
      if (path.endsWith('/releases')) return send({ items: [{ tag_name: path.startsWith('panel') ? 'v0.5.0' : '2026.12.1', published_at: now, body: '中文发布说明' }] });
      if (path === 'panel-update/state') return send({ phase: 'idle' });
      if (path === 'backups') return send({ items, limit: 5 });
      if (path === 'backups/browse') return send({ path: 'C:\\CFPanel\\backups', parent: 'C:\\CFPanel', roots: [{ name: 'C:', path: 'C:\\' }], items: [], files: [{ name: 'local.zip', path: 'C:\\CFPanel\\backups\\local.zip' }], truncated: false });
      throw new Error(`Unexpected GET ${path}`);
    }
    if (path.endsWith('/sources/test')) {
      const body = req.postDataJSON(); active++; peak = Math.max(peak, active);
      await new Promise(resolve => setTimeout(resolve, 80)); active--;
      return send({ id: body.source, ok: body.source !== 'ghproxy-icu', latencyMs: body.source === 'ghfast' ? 10 : 100, bytes: 1024, version: body.version || 'latest', ...(body.source === 'ghproxy-icu' ? { error: 'cannot reach release source' } : {}) });
    }
    writes.push({ path, method: req.method(), body: req.postData() });
    if (req.method() === 'DELETE') { items = items.filter(item => !path.endsWith(item.id)); return send({ deleted: true }); }
    const restoring = path.endsWith('/restore') || req.url().includes('?restore=true') || path === 'backups/import' && req.postDataJSON().restore;
    const task = { taskId: `00000000000000000000000${tasks.length}`, kind: restoring ? 'backup.restore' : path === 'backups' ? 'backup.create' : 'backup.upload', targetId: 'backups', state: 'queued', phase: 'queued', startedAt: now, canCancel: false, bytes: 0, total: 0 };
    tasks = [...tasks, task];
    await send(task, 202);
    setTimeout(async () => {
      if (restoring && restoreFail) { task.state = 'failed'; task.error = 'stop all managed tunnels and disable their automatic startup before restoring a backup'; restoreFail = false; }
      else { task.state = 'succeeded'; if (!restoring) items.push(newItem()); }
      task.finishedAt = new Date().toISOString(); task.changedAt = task.finishedAt;
      await emit();
    }, 150);
  });
  try {
    await view.goto(`${baseURL}/cloudflared`);
    await view.getByRole('heading', { level: 1, name: 'cloudflared', exact: true }).waitFor();
    check(await view.getByRole('button', { name: '旧脚本迁移' }).count() === 0, 'Migration navigation remains');
    for (const target of ['cloudflared', 'panel-update']) {
      if (target !== 'cloudflared') { await view.goto(`${baseURL}/${target}`); await view.getByRole('heading', { level: 1, name: '面板更新' }).waitFor(); }
      await view.locator('.download-choices button').first().click();
      const version = view.getByRole('dialog', { name: '选择版本', exact: true });
      await version.getByText(target === 'cloudflared' ? '2026.12.1' : 'v0.5.0', { exact: true }).waitFor();
      for (const width of [390, 1440]) { await view.setViewportSize({ width, height: 900 }); sizes.push(await view.evaluate(() => ({ view: 'version', width: innerWidth, scroll: document.documentElement.scrollWidth, dialogScroll: document.querySelector('dialog').scrollWidth, dialogWidth: document.querySelector('dialog').clientWidth }))); if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/${target}-version-${width}.png` }); }
      await version.getByText(target === 'cloudflared' ? '2026.12.1' : 'v0.5.0', { exact: true }).click();
      check(await version.count() === 0, 'Version selection did not dismiss dialog');
      await view.locator('.download-choices button').last().click();
      const source = view.getByRole('dialog', { name: '选择下载源', exact: true });
      await source.getByRole('button', { name: '测速 GitHub 直连', exact: true }).click();
      await source.locator('.source-row').filter({ hasText: 'GitHub 直连' }).getByText('100 ms', { exact: true }).waitFor();
      await source.getByRole('button', { name: '批量测速', exact: true }).click();
      await source.getByText('不可达', { exact: true }).waitFor();
      await view.waitForFunction(() => !document.querySelector('.source-list').textContent.includes('测速中'));
      check(peak <= 3 && peak > 1 && await source.locator('.source-row').count() === 6, 'Batch tests lack bounded concurrency/results');
      check((await source.locator('.source-select').first().innerText()).includes('ghfast'), 'Fastest source is not sorted first');
      for (const width of [390, 1440]) { await view.setViewportSize({ width, height: 900 }); sizes.push(await view.evaluate(() => ({ view: 'source', width: innerWidth, scroll: document.documentElement.scrollWidth, dialogScroll: document.querySelector('dialog').scrollWidth, dialogWidth: document.querySelector('dialog').clientWidth }))); if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/${target}-sources-${width}.png` }); }
      await source.getByRole('button', { name: 'ghfast', exact: true }).click();
      check(await source.count() === 0 && (await view.locator('.download-choices button').last().innerText()).includes('ghfast'), 'Source selection not retained');
      await view.locator('.download-choices button').last().click();
      await source.getByRole('button', { name: '批量测速', exact: true }).click();
      await source.getByRole('button', { name: '关闭', exact: true }).click();
      await view.waitForTimeout(250);
      await view.locator('.download-choices button').last().click();
      check(await source.getByText('测速中', { exact: true }).count() === 0 && await source.getByText('10 ms', { exact: true }).count() === 0, 'Closed tests mutated reopened dialog');
      await source.getByRole('button', { name: '关闭', exact: true }).click();
    }
    await view.goto(`${baseURL}/backups`); await view.getByRole('heading', { level: 1, name: '备份管理' }).waitFor();
    await view.getByRole('button', { name: '创建备份', exact: true }).click();
    await view.getByText('cfpanel-backup-1-long-file-name.zip', { exact: true }).waitFor();
    check(await view.locator('.backup-row a[download]').count() === 1, 'Download link missing');
    await view.getByRole('button', { name: '恢复此备份', exact: true }).click();
    await view.getByRole('dialog').getByRole('button', { name: '确认恢复', exact: true }).click();
    await view.getByRole('status').getByText('配置恢复完成', { exact: true }).waitFor();
    restoreFail = true;
    await view.getByRole('button', { name: '恢复此备份', exact: true }).click();
    await view.getByRole('dialog').getByRole('button', { name: '确认恢复', exact: true }).click();
    await view.getByRole('alert').getByText('恢复前请停止全部本机隧道并关闭其自动启动。', { exact: true }).first().waitFor();
    for (const mode of ['save', 'restore']) {
      const chooser = view.waitForEvent('filechooser');
      await view.getByRole('button', { name: mode === 'save' ? '上传压缩包' : '上传并恢复', exact: true }).click();
      await (await chooser).setFiles({ name: 'fixture.zip', mimeType: 'application/zip', buffer: Buffer.from('fixture') });
      await view.getByRole('dialog').getByRole('button', { name: mode === 'save' ? '保存备份' : '确认恢复', exact: true }).click();
      await view.getByRole('status').getByText(mode === 'save' ? '备份已保存' : '配置恢复完成', { exact: true }).waitFor();
    }
    await view.getByRole('button', { name: '选择本地备份', exact: true }).click();
    const chooser = view.getByRole('dialog', { name: '选择本地备份压缩包', exact: true });
    await chooser.getByRole('button', { name: 'local.zip', exact: true }).click();
    await view.getByRole('dialog').getByRole('button', { name: '保存备份', exact: true }).click();
    await view.getByText('cfpanel-backup-3-long-file-name.zip', { exact: true }).waitFor();
    await view.getByRole('button', { name: '选择本地备份', exact: true }).click();
    await chooser.getByRole('button', { name: 'local.zip', exact: true }).click();
    await view.getByRole('dialog').getByRole('button', { name: '恢复此压缩包', exact: true }).click();
    await view.getByRole('dialog').getByRole('button', { name: '确认恢复', exact: true }).click();
    await view.getByRole('status').getByText('配置恢复完成', { exact: true }).waitFor();
    check(writes.some(write => write.path === 'backups/import' && JSON.parse(write.body).restore === true), 'Local ZIP restore not submitted');
    for (let i = 0; i < 2; i++) { await view.getByRole('button', { name: '创建备份', exact: true }).click(); await view.getByText(`cfpanel-backup-${4+i}-long-file-name.zip`, { exact: true }).waitFor(); }
    check(await view.getByRole('button', { name: '创建备份', exact: true }).isDisabled() && await view.locator('.backup-row').count() === 5, 'Five-backup capacity not enforced');
    for (const width of [390, 1440]) { await view.setViewportSize({ width, height: 900 }); sizes.push(await view.evaluate(() => ({ view: 'backups', width: innerWidth, scroll: document.documentElement.scrollWidth }))); if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/backups-${width}.png`, fullPage: true }); }
    await view.getByRole('button', { name: '删除此备份', exact: true }).first().click();
    await view.getByRole('dialog').getByRole('button', { name: '确认删除', exact: true }).click();
    await view.getByRole('status').getByText('备份已删除', { exact: true }).waitFor();
    check(await view.locator('.backup-row').count() === 4 && await view.getByRole('button', { name: '创建备份', exact: true }).isEnabled(), 'Deletion failed to free capacity');
    check(errors.length === 0 && sizes.every(size => size.scroll <= size.width && (!size.dialogWidth || size.dialogScroll <= size.dialogWidth)), `Browser errors/overflow: ${JSON.stringify({ errors, sizes })}`);
    return { bothDownloadDialogs: true, singleSource: true, batchConcurrency: peak, sortedLatency: true, sourceFailures: true, staleResponsesIgnored: true, backupCreateDownload: true, uploadSaveRestore: true, localPickerSaveRestore: true, restoreSuccessFailure: true, fiveLimit: true, delete: true, migrationRemoved: true, sizes, errors };
  } finally { await context.close(); }
}
