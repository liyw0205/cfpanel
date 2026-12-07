import { test } from 'node:test';
import assert from 'node:assert/strict';
import { dnsAdvancedDraft, validateDNSAdvanced } from '../src/dns-advanced.ts';

test('typed forms restore all API fields including empty strings and numeric zero', () => {
  const data = { order: 0, preference: 0, flags: '', service: '', regex: '', replacement: '.', future: true };
  assert.deepEqual(dnsAdvancedDraft('NAPTR', data), { order: 0, preference: 0, flags: '', service: '', regex: '', replacement: '.' });
  assert.deepEqual(dnsAdvancedDraft('URI', { weight: 0, target: 'mailto:ops@example.net' }), { weight: 0, target: 'mailto:ops@example.net' });
});

test('certificate fingerprints require the selected digest length', () => {
  const tlsa = { usage: 3, selector: 1, matching_type: 1, certificate: 'ab'.repeat(32) };
  assert.equal(validateDNSAdvanced('TLSA', '_443._tcp.example.com', tlsa), '');
  assert.notEqual(validateDNSAdvanced('TLSA', '443._tcp.example.com', tlsa), '');
  assert.notEqual(validateDNSAdvanced('TLSA', '_65536._tcp.example.com', tlsa), '');
  assert.notEqual(validateDNSAdvanced('TLSA', '_443._tcp.example.com', { ...tlsa, certificate: 'ab' }), '');
  assert.equal(validateDNSAdvanced('SSHFP', 'ssh.example.com', { algorithm: 4, type: 2, fingerprint: 'cd'.repeat(32) }), '');
  assert.notEqual(validateDNSAdvanced('DS', 'example.com', { key_tag: 10, algorithm: 13, digest_type: 2, digest: 'ab'.repeat(20) }), '');
});

test('advanced forms enforce key encoding, alias mode and NAPTR replacement constraints', () => {
  assert.equal(validateDNSAdvanced('DNSKEY', 'example.com', { flags: 257, protocol: 3, algorithm: 15, public_key: 'AAECAw==' }), '');
  assert.notEqual(validateDNSAdvanced('DNSKEY', 'example.com', { flags: 257, protocol: 3, algorithm: 15, public_key: '%%' }), '');
  assert.equal(validateDNSAdvanced('HTTPS', 'www.example.com', { priority: 0, target: 'svc.example.net', value: '' }), '');
  assert.notEqual(validateDNSAdvanced('SVCB', 'www.example.com', { priority: 0, target: '.', value: '' }), '');
  assert.notEqual(validateDNSAdvanced('SVCB', 'www.example.com', { priority: 0, target: 'svc.example.net', value: 'alpn=h2' }), '');
  const naptr = { order: 0, preference: 0, flags: 's', service: 'SIP+D2U', regex: '', replacement: '_sip._udp.example.net' };
  assert.equal(validateDNSAdvanced('NAPTR', 'sip.example.com', naptr), '');
  assert.notEqual(validateDNSAdvanced('NAPTR', 'sip.example.com', { ...naptr, regex: '!.*!sip:user@example.net!' }), '');
  assert.notEqual(validateDNSAdvanced('URI', '_https._tcp.example.com', { weight: 0, target: '/relative' }), '');
  assert.equal(validateDNSAdvanced('URI', '_https._tcp.example.com', { weight: 0, target: 'https://example.net/path' }), '');
});
