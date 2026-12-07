import test from 'node:test'
import assert from 'node:assert/strict'
import { encodeBytes, decodeBytes, moduleSize, guessModuleType, validateBundle } from '../src/workerBundle.mjs'

test('module encoding retains binary bytes, empty files and Unicode', () => {
  for (const bytes of [new Uint8Array(), new Uint8Array([0,255,128,1]), new TextEncoder().encode('export const value = "中文"'), new Uint8Array(20000).fill(255)]) {
    const encoded = encodeBytes(bytes)
    assert.deepEqual(decodeBytes(encoded), bytes)
    assert.equal(moduleSize(encoded), bytes.length)
  }
})

test('artifact preflight rejects missing entries, duplicates, path conflicts and unbuilt inputs', () => {
  const main = { name:'src/main.js', type:'esm', content:encodeBytes(new TextEncoder().encode('export default {}')) }
  const good = { mainModule:main.name, modules:[main, {name:'value.bin',type:'data',content:'/wAB'}] }
  assert.equal(validateBundle(good),'')
  for (const bad of [
    {...good,mainModule:'missing.js'}, {...good,modules:[main,main]},
    {...good,modules:[main,{name:'src',type:'data',content:''}]},
    {...good,modules:[{...main,name:'../main.js'}]},
    {...good,modules:[{...main,content:'/w=='}]},
    {...good,modules:[{...main,type:''}]},
  ]) assert.notEqual(validateBundle(bad),'')
  assert.equal(guessModuleType('main.ts'),'')
  assert.equal(guessModuleType('helper.cjs'),'commonjs')
  assert.equal(guessModuleType('kernel.wasm'),'wasm')
})
