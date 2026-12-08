import { test } from 'node:test';
import assert from 'node:assert/strict';
import { pagesDomainDNSRequest } from '../src/pagesDomainDNS.mjs';

const preview = { action: 'attach', hostname: 'site.example.com', target: 'actual.pages.dev', projectFingerprint: 'p', revision: 3, fingerprint: 'f', createAllowed: true, keepAllowed: false, deletable: [], dns: { zone: { id: 'zone' }, pending: [], records: [] } };
const options = { hostname: preview.hostname, confirmation: preview.hostname, revision: 3, projectFingerprint: 'p', proxied: true };
test('combined Pages DNS requires current identity, zone and full hostname confirmation', () => {
  assert.deepEqual(pagesDomainDNSRequest(preview, 'attach', options), { operation: 'create', zoneId: 'zone', recordId: '', fingerprint: 'f', proxied: true });
  for (const changes of [{ confirmation: '' }, { hostname: 'another.example.com' }, { revision: 4 }, { projectFingerprint: 'new' }]) assert.equal(pagesDomainDNSRequest(preview, 'attach', { ...options, ...changes }), undefined);
  assert.equal(pagesDomainDNSRequest({ ...preview, dns: { ...preview.dns, zone: undefined } }, 'attach', options), undefined);
  assert.equal(pagesDomainDNSRequest({ ...preview, createAllowed: false }, 'attach', options), undefined);
});
test('keep does not overwrite a CNAME and deletion requires explicit eligible record', () => {
  assert.equal(pagesDomainDNSRequest({ ...preview, createAllowed: false, keepAllowed: true }, 'attach', options).operation, 'keep');
  const detached = { ...preview, action: 'detach', deletable: ['safe'] };
  assert.equal(pagesDomainDNSRequest(detached, 'detach', options), undefined);
  assert.equal(pagesDomainDNSRequest(detached, 'detach', { ...options, recordId: 'other' }), undefined);
  assert.equal(pagesDomainDNSRequest(detached, 'detach', { ...options, recordId: 'safe' }).operation, 'delete');
});
test('continue keeps original operation and deletion identity', () => {
  const continuing = { ...preview, action: 'continue', deletable: ['safe'] };
  assert.equal(pagesDomainDNSRequest(continuing, 'continue', { ...options, operation: 'delete', recordId: 'safe' }).recordId, 'safe');
  assert.equal(pagesDomainDNSRequest(continuing, 'continue', { ...options, operation: 'delete', recordId: 'changed' }), undefined);
  assert.equal(pagesDomainDNSRequest(continuing, 'continue', { ...options, operation: 'keep' }), undefined);
});
