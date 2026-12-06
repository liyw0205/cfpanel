import { test } from 'node:test';
import assert from 'node:assert/strict';
import { savedDownloadSource, rememberDownloadSource } from '../src/downloadSource.ts';

const available = ['direct', 'ghfast', 'gh-proxy'];
const fixture = () => {
  const data = new Map();
  return { getItem: key => data.get(key) || null, setItem: (key, value) => data.set(key, value) };
};

test('panel and cloudflared remember their own last source across reads', () => {
  const storage = fixture();
  assert.equal(savedDownloadSource('panel', available, storage), 'direct');
  rememberDownloadSource('panel', 'ghfast', available, storage);
  rememberDownloadSource('cloudflared', 'gh-proxy', available, storage);
  assert.equal(savedDownloadSource('panel', available, storage), 'ghfast');
  assert.equal(savedDownloadSource('cloudflared', available, storage), 'gh-proxy');
});

test('invalid or removed sources cannot become download targets', () => {
  const storage = fixture();
  rememberDownloadSource('panel', 'ghfast', available, storage);
  rememberDownloadSource('panel', 'https://unknown.test/', available, storage);
  assert.equal(savedDownloadSource('panel', available, storage), 'ghfast');
  assert.equal(savedDownloadSource('panel', ['direct'], storage), 'direct');
});

test('blocked browser storage does not prevent selecting a source', () => {
  const storage = { getItem() { throw new Error('blocked'); }, setItem() { throw new Error('blocked'); } };
  assert.equal(savedDownloadSource('panel', available, storage), 'direct');
  assert.doesNotThrow(() => rememberDownloadSource('panel', 'ghfast', available, storage));
});
