import test from 'node:test'
import assert from 'node:assert/strict'
import { tunnelCreatePayload, tunnelDraftKey } from '../src/tunnelDraft.mjs'

const ingress = { rules: [{ id: 'proxy', hostname: 'socks.example.com', path: '', service: 'tcp://127.0.0.1:10801', originRequest: {} }], fallback: { service: 'http_status:404' } }

test('create payload excludes validation-only form fields', () => {
  const body = tunnelCreatePayload({ accountId: 'acc', configSource: 'local', name: 'new', originUrl: 'http://localhost:80', configMode: 'simple', sampleUrl: 'https://app.example.com', autoStart: false, startAfterCreate: false, domain: '', overwriteDNS: false, confirmOverwriteDNS: false })
  assert.equal('sampleUrl' in body, false)
  assert.equal(body.originUrl, 'http://localhost:80')
  assert.equal('ingress' in body, false)
})

test('create payload keeps ingress routing for ingress mode', () => {
  const body = tunnelCreatePayload({ name: 'rules', configMode: 'ingress', ingress, originUrl: 'http://ignored', sampleUrl: 'https://socks.example.com' })
  assert.deepEqual(body.ingress, ingress)
  assert.equal(body.originUrl, '')
  assert.equal('sampleUrl' in body, false)
})

test('proxy save comparison ignores old origin URL, revision and temporary form fields', () => {
  const edit = { configMode: 'ingress', originUrl: 'http://localhost:80', ingress, revision: 1, sampleUrl: 'https://socks.example.com', confirmModeChange: true }
  const persisted = { configMode: 'ingress', ingress, revision: 2 }
  assert.equal(tunnelDraftKey(edit), tunnelDraftKey(persisted))
})

test('inactive ingress is not a change to a single-origin tunnel', () => {
  assert.equal(tunnelDraftKey({ originUrl: 'http://localhost:80', ingress }), tunnelDraftKey({ configMode: 'simple', originUrl: 'http://localhost:80' }))
})

test('omitted empty properties and origin key order do not create false changes', () => {
  const draft = { configMode: 'ingress', ingress, originRequest: { httpHostHeader: 'app.example.com', noTLSVerify: false, connectTimeout: '', tlsTimeout: '' } }
  const persisted = { ...draft, originRequest: { noTLSVerify: false, httpHostHeader: 'app.example.com' }, ingress: { rules: [{ service: 'tcp://127.0.0.1:10801', hostname: 'socks.example.com', id: 'proxy' }], fallback: { service: 'http_status:404', originRequest: {} } } }
  assert.equal(tunnelDraftKey(draft), tunnelDraftKey(persisted))
})

test('real changes and explicit origin resets remain unsaved', () => {
  const base = { configMode: 'ingress', ingress }
  for (const patch of [{ configMode: 'simple' }, { displayName: 'new name' }, { protocol: 'http2' }, { originRequest: { noTLSVerify: false } }, { originRequest: { httpHostHeader: '' } }, { originRequest: { caPem: '' } }, { ingress: { ...ingress, rules: [{ ...ingress.rules[0], service: 'tcp://127.0.0.1:10802' }] } }]) {
    assert.notEqual(tunnelDraftKey(base), tunnelDraftKey({ ...base, ...patch }))
  }
  const rules = [ingress.rules[0], { ...ingress.rules[0], id: 'other', hostname: 'other.example.com' }]
  assert.notEqual(tunnelDraftKey({ ...base, ingress: { ...ingress, rules } }), tunnelDraftKey({ ...base, ingress: { ...ingress, rules: rules.toReversed() } }))
})
