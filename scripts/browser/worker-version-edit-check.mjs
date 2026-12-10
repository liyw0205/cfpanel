export default async function workerVersionEditCheck(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext(), view = await context.newPage();
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  const id = '11111111-1111-4111-8111-111111111111', errors = [], results = [];
  const encode = text => view.evaluate(value => btoa(value), text);
  const original = 'export default {fetch(){return new Response("original")}}';
  const bundle = { mainModule: 'src/worker.mjs', modules: [{ name: 'src/worker.mjs', type: 'esm', content: await encode(original) }, { name: 'data.bin', type: 'data', content: 'AP+A' }] };
  const map = { name: 'src/worker.mjs.map', type: 'sourcemap', content: await encode('{"version":3,"sources":["worker.ts"],"mappings":""}') };
  const worker = { name: 'fixture', hasModules: true, hasAssets: false, compatibilityDate: '2026-11-01', compatibilityFlags: [], bindings: [], scriptSettings: {}, fingerprint: '1'.repeat(64) };
  let scenario = '', reads = [], writes = [];
  view.setDefaultTimeout(6000);
  view.on('pageerror', error => errors.push(error.message));
  await view.route('**/__worker-version-edit*', route => route.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="zh-CN"><head><style>body{margin:0}#fixture{box-sizing:border-box;width:min(100%,1000px);margin:auto;padding:16px}</style></head><body><div id="fixture"></div><script type="module">
    import {createApp,h} from '/node_modules/.vite/deps/vue.js';
    import Worker from '/src/components/WorkerUpdatePane.vue';
    import '/src/style.css';
    window.finished=0;
    createApp({render:()=>h(Worker,{accountId:'legacy',workerName:'fixture',tasks:[],snapshotId:new URLSearchParams(location.search).get('snapshot')||'',onFinished:()=>window.finished++})}).mount('#fixture');
  </script></body></html>` }));
  await view.route('**/api/**', async route => {
    const request = route.request();
    const url = await view.evaluate(value => { const parsed = new URL(value); return { pathname: parsed.pathname, search: parsed.search }; }, request.url()), path = url.pathname;
    const send = (body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
    if (request.method() !== 'GET') {
      check(path.endsWith('/workers/fixture/update'), `Unexpected mutation ${path}`);
      writes.push(request.postDataJSON());
      return send({ taskId: 'fixture-task', state: scenario === 'unknown' ? 'partial' : 'succeeded', result: scenario === 'unknown' ? { verifyRequired: true } : {} }, 202);
    }
    if (path.endsWith('/workers/fixture/edit')) {
      reads.push(url.search);
      if (!url.search) {
        if (scenario === 'offline') return send({ error: { code: 'request_failed', message: 'fixture offline' } }, 503);
        if (scenario !== 'legacy') return send({ error: { code: 'worker_update_conflict', message: 'fixture active/latest conflict' } }, 409);
      }
      return send({ worker: { ...worker, hasModules: scenario !== 'legacy' }, source: original, moduleName: bundle.mainModule, bundle, bundleSha256: '2'.repeat(64), revision: 1, fingerprint: '3'.repeat(64), versionId: id, deploymentId: 'fixture-deployment', ...(url.search ? { versioned: true, versionNumber: 3, sourceMaps: [map] } : {}) });
    }
    if (path.endsWith('/workers/fixture/history/history')) return send({ schema: 4, entry: { versionId: 'old-version' }, bundle: { ...bundle, modules: [{ ...bundle.modules[0], content: await encode('export default {fetch(){return new Response("old")}}') }, bundle.modules[1]] }, settings: {}, version: { number: 2, createdAt: '2026-12-01T00:00:00Z', sourceMaps: [{ ...map, content: await encode('{"version":3,"sources":["old.ts"]}') }] } });
    // Every API read is mocked; this fixture cannot access the original backend.
    return send({ items: [], checkedAt: new Date().toISOString(), stale: false, cacheMiss: false });
  });
  try {
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 960 });
      for (scenario of ['remove', 'replace', 'history', 'unknown', 'legacy', 'offline']) {
        reads = []; writes = [];
        await view.goto(`${baseURL}/__worker-version-edit${scenario === 'history' ? '?snapshot=history' : ''}`);
        if (scenario === 'offline') {
          await view.getByRole('alert').waitFor();
          check(await view.getByRole('button', { name: '读取已部署版本', exact: true }).count() === 0 && reads.length === 1, 'Network failure silently changed edit mode');
          results.push({ width, scenario, writes: 0 }); continue;
        }
        if (scenario !== 'legacy') {
          await view.getByRole('button', { name: '读取已部署版本', exact: true }).click();
          await view.getByLabel('源码映射', { exact: true }).waitFor();
          check(reads.join(',') === ',?mode=version', 'Fixed edit was not explicitly selected');
          check(await view.getByRole('alert').count() === 0, 'Resolved read error remained visible');
        } else {
          await view.locator('.worker-bundle-editor textarea').waitFor();
          check(await view.locator('.worker-source-maps').count() === 0, 'Legacy editor exposed version maps');
        }
        const submit = view.getByRole('button', { name: '更新并部署', exact: true });
        await view.getByLabel('输入完整名称确认立即部署', { exact: true }).fill('fixture');
        if (scenario === 'replace') {
          await view.evaluate(() => { const input = document.querySelector('.worker-source-maps input[type=file]'), files = new DataTransfer(); files.items.add(new File(['{"version":3,"sources":["replacement.ts"]}'], 'worker.mjs.map', { type: 'application/json' })); input.files = files.files; input.dispatchEvent(new Event('change', { bubbles: true })); });
          await view.getByLabel('映射相对路径', { exact: true }).fill(map.name);
        } else if (scenario === 'history') {
          check(await view.getByLabel('源码映射', { exact: true }).inputValue() === 'replace', 'Version history omitted its map draft');
        } else {
          await view.locator('.worker-bundle-editor textarea').fill('export default {fetch(){return new Response("edited")}}');
          if (scenario !== 'legacy') {
            check(await submit.isDisabled(), 'Changed code accepted implicit old maps');
            await view.getByLabel('源码映射', { exact: true }).selectOption('remove');
          }
        }
        await submit.waitFor();
        check(await submit.isEnabled(), `Valid ${scenario} draft blocked`);
        const dimensions = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth }));
        check(dimensions.scroll <= dimensions.width, `Horizontal overflow at ${width}`);
        if (screenshotDir && ['remove', 'replace', 'history'].includes(scenario)) await view.screenshot({ path: `${screenshotDir}/worker-version-${scenario}-${width}.png`, fullPage: true });
        await submit.click();
        await view.waitForFunction(() => window.finished === 1);
        check(writes.length === 1, 'Update was duplicated');
        const body = writes[0];
        if (scenario === 'legacy') check(!('baseVersionId' in body) && !('sourceMaps' in body), 'Legacy update received fixed version fields');
        else {
          check(body.baseVersionId === id, 'Update did not pin the displayed version');
          check(Array.isArray(body.sourceMaps), 'Explicit map choice missing');
          if (scenario === 'replace') check(body.sourceMaps[0].name === map.name && !body.source && !body.bundle, 'Mapping-only edit changed runtime code');
          else {
            check(body.bundle.modules[1].content === 'AP+A', 'Binary module changed');
            check(body.sourceMaps.length === (scenario === 'history' ? 1 : 0), 'Map choice or history lost');
          }
        }
        results.push({ width, scenario, writes: writes.length, ...dimensions });
      }
    }
    check(errors.length === 0, `Browser errors: ${errors.join('; ')}`);
    return { scenarios: results, errors };
  } catch (cause) {
    const state = { scenario, reads, writes: writes.length, errors, alerts: await view.getByRole('alert').allTextContents(), maps: await view.locator('.worker-source-maps').count(), text: (await view.locator('body').innerText()).slice(0, 2500) };
    throw new Error(`${cause.message}\n${JSON.stringify(state)}`);
  } finally { await context.close(); }
}
