export type DNSAdvancedData = Record<string, string | number>
export interface DNSAdvancedField {
  key: string
  label: string
  kind: 'number' | 'text' | 'textarea' | 'select'
  initial: string | number
  min?: number
  max?: number
  maxLength?: number
  empty?: boolean
  placeholder?: string
  options?: { value: string | number; label: string }[]
}

const number = (key: string, label: string, initial = 0, max = 65535, min = 0): DNSAdvancedField => ({ key, label, kind: 'number', initial, min, max })
const text = (key: string, label: string, maxLength: number, empty = false, placeholder = '', initial = ''): DNSAdvancedField => ({ key, label, kind: 'text', initial, maxLength, empty, placeholder })
const select = (key: string, label: string, values: [string | number, string][], initial: string | number): DNSAdvancedField => ({ key, label, kind: 'select', initial, options: values.map(([value, label]) => ({ value, label })) })
const serviceFields: DNSAdvancedField[] = [number('priority', 'Priority', 1), text('target', 'Target', 253, false, 'svc.example.net 或 .', '.'), { ...text('value', '服务参数', 4096, true, 'alpn="h2,h3" port="443"'), kind: 'textarea' }]
export const dnsAdvancedForms: Record<string, DNSAdvancedField[]> = {
  TLSA: [
    select('usage', 'Usage', [[0, '0 · PKIX TA'], [1, '1 · PKIX EE'], [2, '2 · DANE TA'], [3, '3 · DANE EE']], 3),
    select('selector', 'Selector', [[0, '0 · 完整证书'], [1, '1 · 公钥 SPKI']], 1),
    select('matching_type', 'Matching Type', [[0, '0 · 原始数据'], [1, '1 · SHA256'], [2, '2 · SHA512']], 1),
    { ...text('certificate', '证书或摘要（十六进制）', 8192), kind: 'textarea' },
  ],
  SSHFP: [
    select('algorithm', 'Algorithm', [[1, '1 · RSA'], [2, '2 · DSA'], [3, '3 · ECDSA'], [4, '4 · Ed25519'], [6, '6 · Ed448']], 4),
    select('type', '指纹类型', [[1, '1 · SHA1'], [2, '2 · SHA256']], 2),
    { ...text('fingerprint', 'Fingerprint（十六进制）', 128), kind: 'textarea' },
  ],
  DS: [number('key_tag', 'Key Tag'), number('algorithm', 'Algorithm', 13, 255, 1), select('digest_type', 'Digest Type', [[1, '1 · SHA1'], [2, '2 · SHA256'], [4, '4 · SHA384']], 2), { ...text('digest', 'Digest（十六进制）', 96), kind: 'textarea' }],
  DNSKEY: [number('flags', 'Flags', 257), select('protocol', 'Protocol', [[3, '3 · DNSSEC']], 3), number('algorithm', 'Algorithm', 13, 255, 1), { ...text('public_key', 'Public Key（Base64）', 8192), kind: 'textarea' }],
  HTTPS: serviceFields,
  SVCB: serviceFields,
  NAPTR: [
    number('order', 'Order', 100), number('preference', 'Preference', 10),
    select('flags', 'Flags', [['', '无'], ['s', 's · SRV'], ['a', 'a · 地址'], ['u', 'u · URI'], ['p', 'p · 协议专用']], ''),
    text('service', 'Service', 255, true, 'SIP+D2U'),
    text('regex', 'Regexp', 255, true, '!^.*$!sip:info@example.com!'),
    text('replacement', 'Replacement', 253, false, 'target.example.net 或 .', '.'),
  ],
  URI: [number('weight', 'Weight'), text('target', 'URI 目标', 2048, false, 'https://example.net/path')],
}

export function dnsAdvancedDraft(type: string, data: Record<string, unknown> = {}): DNSAdvancedData {
  return Object.fromEntries((dnsAdvancedForms[type] || []).map(field => [field.key, typeof data[field.key] === typeof field.initial ? data[field.key] as string | number : field.initial]))
}

export function validateDNSAdvanced(type: string, name: string, data: DNSAdvancedData): string {
  for (const field of dnsAdvancedForms[type] || []) {
    const value = data[field.key]
    if (field.kind === 'number' && (!Number.isInteger(value) || Number(value) < field.min! || Number(value) > field.max!)) return `${field.label} 须为 ${field.min} 至 ${field.max} 的整数`
    if (field.kind === 'select' && !field.options?.some(option => option.value === value)) return `请选择有效的 ${field.label}`
    if (field.kind === 'text' || field.kind === 'textarea') {
      if (typeof value !== 'string' || (!field.empty && !value.trim()) || /[^\x20-\x7e]/.test(value) || value.length > field.maxLength!) return `${field.label} 为空、过长或包含不支持的字符`
    }
  }
  const validTarget = (value: unknown) => typeof value === 'string' && value.trim().replace(/\.$/, '').length > 0 && value.trim().replace(/\.$/, '').split('.').every(label => /^[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?$/i.test(label))
  const hex = (value: unknown, length?: number) => typeof value === 'string' && /^(?:[a-f0-9]{2})+$/i.test(value.trim()) && (!length || value.trim().length === length)
  if (type === 'TLSA') {
    if (!/^_[1-9][0-9]{0,4}\._(tcp|udp|sctp)\./.test(name) || Number(name.split('.')[0]?.slice(1)) > 65535) return 'TLSA 名称须以 _端口._tcp、_udp 或 _sctp 开头，端口为 1 至 65535'
    if (!hex(data.certificate, [0, 64, 128][Number(data.matching_type)])) return '证书须为十六进制，SHA256 摘要为 64 位，SHA512 为 128 位'
  }
  if (type === 'SSHFP' && !hex(data.fingerprint, data.type === 1 ? 40 : 64)) return 'SSHFP 指纹须为十六进制，SHA1 为 40 位，SHA256 为 64 位'
  if (type === 'DS' && !hex(data.digest, ({ 1: 40, 2: 64, 4: 96 } as Record<number, number>)[Number(data.digest_type)])) return 'DS 摘要长度须与 Digest Type 匹配'
  if (type === 'DNSKEY') {
    if ((Number(data.flags) & ~385) !== 0) return 'DNSKEY Flags 仅支持 ZONE、REVOKE 和 SEP 标志位'
    try {
      const key = String(data.public_key).trim()
      if (!key || btoa(atob(key)) !== key) return 'Public Key 须为有效的标准 Base64'
    } catch { return 'Public Key 须为有效的标准 Base64' }
  }
  if (type === 'HTTPS' || type === 'SVCB') {
    if (data.target !== '.' && !validTarget(data.target)) return '请输入有效的 Target 域名或 .'
    if (data.priority === 0 && (data.target === '.' || String(data.value).trim())) return 'AliasMode（Priority 0）须指定目标域名且服务参数为空'
  }
  if (type === 'NAPTR') {
    if (data.replacement !== '.' && !validTarget(data.replacement)) return '请输入有效的 Replacement 域名或 .'
    if (data.regex && data.replacement !== '.') return '设置 Regexp 时 Replacement 必须为 .'
  }
  if (type === 'URI' && (!/^[a-z][a-z0-9+.-]*:.+/i.test(String(data.target)) || /[ "<>]/.test(String(data.target)))) return '请输入带协议的完整 URI'
  return ''
}
