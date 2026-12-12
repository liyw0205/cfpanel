import test from 'node:test'
import assert from 'node:assert/strict'
import { accessTCPCommand, applyProxy, cloneIngress, copyIngressRule, newIngressRule, pathValue, proxyEndpoint, readPath, readService, serviceError, serviceValue } from '../src/ingressDraft.mjs'

test('service fields preserve explicit ports and IPv6 without guessing custom URLs', () => {
  for (const value of ['http://localhost:80', 'https://app.example.com:443', 'tcp://127.0.0.1:10801', 'tcp://[::1]:10801', 'ssh://host:22', 'unix:/run/app.sock', 'unix+tls:/run/app.sock']) {
    const draft = readService(value)
    assert.notEqual(draft.kind, 'custom', value)
    assert.equal(serviceError(draft), '')
    assert.equal(serviceValue(draft), value)
  }
  for (const value of ['http://host/', 'http://host/path?q=%2F', 'http://user:pass@host', 'tcp://host/no', 'socks5://host:1080']) {
    assert.equal(readService(value).kind, 'custom')
    assert.equal(serviceValue(readService(value)), value)
  }
  assert.equal(serviceValue(readService('http_status:404', true)), 'http_status:404')
  assert.equal(readService('http_status:404').kind, 'custom')
  assert.equal(serviceValue({ ...readService('tcp://host:22'), host: '::1' }), 'tcp://[::1]:22')
})

test('structured service validation rejects missing ports, credentials and invalid hosts', () => {
  const base = readService('tcp://host:10801')
  for (const change of [{ port: '' }, { port: '0' }, { port: '65536' }, { port: '1.5' }, { port: 'NaN' }, { host: '' }, { host: 'user@host' }, { host: 'host/path' }, { host: '[broken' }]) assert.notEqual(serviceError({ ...base, ...change }), '')
  assert.equal(serviceError({ ...base, kind: 'http', port: '' }), '')
})

test('path builders escape literals and enforce directory boundaries without rewriting custom regex', () => {
  for (const mode of ['exact', 'prefix']) {
    const raw = pathValue(mode, '/api.v1/[test]+')
    assert.deepEqual(readPath(raw), { mode, value: '/api.v1/[test]+' })
    const pattern = new RegExp(raw)
    assert.equal(pattern.test('/api.v1/[test]+'), true)
    assert.equal(pattern.test('/apiXv1/tttt'), false)
  }
  const pattern = new RegExp(pathValue('prefix', '/api/'))
  assert.equal(pattern.test('/api'), true)
  assert.equal(pattern.test('/api/users'), true)
  assert.equal(pattern.test('/apix'), false)
  assert.deepEqual(readPath('^/api/(v1|v2)/.*'), { mode: 'regex', value: '^/api/(v1|v2)/.*' })
  assert.deepEqual(readPath(''), { mode: 'any', value: '' })
  assert.equal(pathValue('regex', '^/a.+'), '^/a.+')
  assert.deepEqual(readPath(pathValue('prefix', '/')), { mode: 'prefix', value: '/' })
})

test('rule copying has distinct HTTP-safe IDs and independent origin settings', () => {
  const rule = { ...newIngressRule(), hostname: 'app.example.com', originRequest: { noTLSVerify: false } }, copy = copyIngressRule(rule)
  assert.notEqual(copy.id, rule.id)
  assert.match(copy.id, /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/)
  copy.originRequest.noTLSVerify = true
  assert.equal(rule.originRequest.noTLSVerify, false)
})

test('SOCKS5 and HTTP proxy drafts both generate TCP and preserve other rules', () => {
  const current = { rules: [{ id: 'web', hostname: 'app.example.com', service: 'http://localhost:80', originRequest: { noTLSVerify: false } }], fallback: { service: 'http_status:404' } }
  const before = JSON.stringify(current), draft = { host: '127.0.0.1', port: '10801', domain: 'socks.example.com', target: 'domain' }
  const next = applyProxy(current, draft)
  assert.equal(next.rules.length, 2)
  assert.equal(next.rules[1].service, 'tcp://127.0.0.1:10801')
  assert.equal(next.rules[1].path, '')
  assert.deepEqual(next.rules[0], current.rules[0])
  const changed = applyProxy(next, { ...draft, port: '8888' }, { ruleId: next.rules[1].id })
  assert.equal(changed.rules.length, 2)
  assert.equal(changed.rules[1].service, 'tcp://127.0.0.1:8888')
  const fallback = applyProxy(changed, { ...draft, target: 'fallback' }, { ruleId: next.rules[1].id })
  assert.equal(fallback.rules.length, 1)
  assert.equal(fallback.fallback.service, 'tcp://127.0.0.1:10801')
  assert.equal(JSON.stringify(current), before)
  assert.equal(cloneIngress(current).rules[0].originRequest.noTLSVerify, false)
  assert.throws(() => applyProxy(current, { ...draft, domain: '*.example.com' }), /域名/)
  assert.throws(() => applyProxy(current, { ...draft, port: '' }), /端口/)
})

test('fresh proxy and read-back support fallback-only ingress without classifying TCP protocol', () => {
  const current = { rules: [newIngressRule()], fallback: { service: 'http_status:404' } }
  const next = applyProxy(current, { host: '127.0.0.1', port: '10801', domain: '', target: 'fallback' }, { fresh: true })
  assert.equal(next.rules.length, 0)
  assert.equal(proxyEndpoint(next).target, 'fallback')
  assert.equal(proxyEndpoint(next).port, '10801')
  assert.equal(Object.hasOwn(proxyEndpoint(next), 'proxyType'), false)
  assert.equal(current.rules.length, 1)
  const many = { rules: Array.from({ length: 63 }, (_, i) => ({ id: `r${i}`, hostname: `a${i}.example.com`, service: 'http://localhost:80' })), fallback: { service: 'http_status:404' } }
  assert.throws(() => applyProxy(many, { host: '127.0.0.1', port: '10801', domain: 'socks.example.com', target: 'domain' }), /63/)
})

test('moving a proxy rule into fallback preserves its origin overrides and other rules', () => {
  const current = { rules: [{ id: 'web', hostname: 'app.example.com', service: 'http://localhost:80' }, { id: 'proxy', hostname: 'proxy.example.com', service: 'tcp://127.0.0.1:10801', originRequest: { connectTimeout: '7s' } }], fallback: { service: 'http_status:404' } }
  const next = applyProxy(current, { host: '127.0.0.1', port: '10801', domain: '', target: 'fallback' }, { ruleId: 'proxy' })
  assert.deepEqual(next.rules, cloneIngress(current).rules.slice(0, 1))
  assert.deepEqual(next.fallback, { service: 'tcp://127.0.0.1:10801', originRequest: { connectTimeout: '7s' } })
  next.fallback.originRequest.connectTimeout = '8s'
  assert.equal(current.rules[1].originRequest.connectTimeout, '7s')
})

test('access command requires an explicit valid domain and loopback client port', () => {
  assert.equal(accessTCPCommand('socks.example.com', '10802'), 'cloudflared access tcp --hostname socks.example.com --url 127.0.0.1:10802')
  for (const name of ['', '*.example.com', 'host; echo bad', 'a.example.com\n', '-a.example.com', 'http://a.example.com']) assert.equal(accessTCPCommand(name, 10802), '')
  for (const port of ['', 0, 65536, '10802;echo', 1.5]) assert.equal(accessTCPCommand('a.example.com', port), '')
})
