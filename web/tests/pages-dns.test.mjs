import test from 'node:test'
import assert from 'node:assert/strict'
import { pagesDNSRequest } from '../src/pagesDNS.mjs'

const fixture = () => ({ hostname: 'site.example.com', target: 'unique.pages.dev', fingerprint: 'f'.repeat(64), revision: 2, createAllowed: true, deletable: [], dns: { zone: { id: 'a'.repeat(32), status: 'active', paused: false }, records: [], pending: [] } })
test('Pages DNS creation derives target scope from a confirmed fresh preview', () => {
  const preview = fixture()
  assert.equal(pagesDNSRequest(preview, 'create', { confirmation: '' }), undefined)
  const request = pagesDNSRequest(preview, 'create', { confirmation: preview.hostname, proxied: false })
  assert.equal(request.zoneId, preview.dns.zone.id)
  assert.equal(request.fingerprint, preview.fingerprint)
  assert.equal(request.proxied, false)
  assert.equal('content' in request, false)
  preview.dns.pending.push({ id: 'unknown' })
  assert.equal(pagesDNSRequest(preview, 'create', { confirmation: preview.hostname }), undefined)
})
test('Pages DNS never enables conflicting, external or paused-zone writes', () => {
  for (const change of [p => { p.dns.zone = undefined }, p => { p.dns.zone.paused = true }, p => { p.createAllowed = false }, p => { p.dns.records.push({ type: 'TXT' }) }, p => { p.fingerprint = '' }]) {
    const preview = fixture(); change(preview)
    assert.equal(pagesDNSRequest(preview, 'create', { confirmation: preview.hostname }), undefined)
  }
})
test('Pages DNS deletion requires the explicitly selected matching CNAME', () => {
  const preview = fixture(), options = { confirmation: preview.hostname, recordId: 'selected' }
  preview.dns.records = [{ id: 'selected', type: 'CNAME', content: 'UNIQUE.pages.dev.' }]
  preview.deletable = ['selected']
  assert.ok(pagesDNSRequest(preview, 'delete', options))
  assert.equal(pagesDNSRequest(preview, 'delete', { ...options, recordId: 'other' }), undefined)
  preview.dns.records[0].content = 'other.pages.dev'
  assert.equal(pagesDNSRequest(preview, 'delete', options), undefined)
  preview.dns.records[0].content = preview.target; preview.dns.records[0].readOnly = true
  assert.equal(pagesDNSRequest(preview, 'delete', options), undefined)
})
