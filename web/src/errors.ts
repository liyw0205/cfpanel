const messages: Record<string, string> = {
  unauthorized: 'Token 不正确或登录已过期，请重新登录。',
  csrf: '会话校验失败，请刷新页面后重试。',
  origin: '请求来源不匹配，请使用已配置的面板地址。',
  directory_unavailable: '目录不存在或无法访问，请检查后端路径与权限。',
  stream_unavailable: '日志流暂不可用，请稍后重新连接。',
  rate_limited: '请求过于频繁，请稍后重试。',
  already_configured: '面板已配置，请登录。',
  invalid_input: '提交内容不符合要求，请检查输入和确认项。',
  build_secrets: '构建 Secret 名称不能重复或覆盖执行器、Cloudflare 授权环境；每项密钥须为 8 至 4096 字节，最多 32 项、总计 32 KiB。',
  invalid_credentials: '证书或隧道凭据格式无效，请检查所选文件。',
  upload_too_large: '上传文件超过大小限制。',
  invalid_upload: '上传目录或文件无效，请检查所选文件。',
  invalid_backup: '无效的 CFPanel ZIP 备份，文件、配置或校验不匹配。',
  worker_history: 'Worker 历史快照无法保存或读取，请检查本机存储。',
  backup_full: '最多保留 5 份备份，请先删除一份再创建或上传。',
  restore_busy: '恢复前请停止全部本机隧道并关闭其自动启动。',
  content_type: '请求格式不正确。',
  invalid_json: '请求内容不是有效的 JSON。',
  revision_conflict: '配置已变化，请刷新后重新操作。',
  task_conflict: '任务冲突或状态已变化，请等待现有任务完成并核对状态。',
  cloudflare_not_ready: 'Cloudflare 授权或 cloudflared 尚未就绪，请检查状态。',
  authorization_exists: '本机已有 Cloudflare 证书，请先验证当前授权；如需重新授权，请在确认窗口中明确继续。',
  account_identity_unverified: '请先验证此 Cloudflare 账号的固定身份。',
  dns_token_required: '请在授权页启用全局 Token 的 DNS 范围，或在 DNS 页面启用独立 Token。',
  dns_token_invalid: 'DNS API Token 无效、已过期或未通过 Cloudflare 核验。',
  dns_forbidden: 'DNS API Token 无权读取此账号的区域，请检查 Token 的 Zone 权限。',
  dns_conflict: 'DNS 记录已变化或与其他记录冲突，请刷新后重新操作。',
  dns_record_exists: '完全相同的 DNS 记录已存在。',
  dns_write_review: '同名 DNS 写入尚待核验，请先处理待核验操作。',
  dns_write_rejected: 'Cloudflare 拒绝了 DNS 记录变更，请检查记录类型和区域规则。',
  dns_write_forbidden: 'DNS API Token 缺少目标区域的 DNS Edit 权限。',
  dns_scan_incomplete: 'DNS 扫描达到安全上限，结果不完整；请选择更少区域后重试。',
  dns_scan_cursor: '扫描续接状态已失效，请重新开始扫描。',
  dns_scan_partial: '扫描尚未完成，请查看覆盖范围后继续。',
  cloudflare_rate_limited: 'Cloudflare DNS API 请求过于频繁，请稍后重试。',
  tunnel_not_ready: '隧道配置或凭据尚未就绪，请检查本机配置。',
  upstream_timeout: '远端核验超时，授权是否有效尚不能确定，请检查网络。',
  upstream_failed: '远端操作未完成，请检查网络、账户权限和 cloudflared 兼容性。',
  not_found: '目标不存在或已被移除，请刷新状态。',
  no_release: '暂时无法取得可用的发布版本。',
  unsupported_platform: '当前平台不支持此操作。',
  external_binary: '外部 cloudflared 为只读模式，不能自动安装或更新。',
  package_managed: 'Termux 使用 pkg 候选版本，不支持选择 GitHub 版本。',
  resume_unavailable: '当前任务没有可安全执行的恢复操作。',
  cleanup_unavailable: '当前任务不能重试本地清理，请核对状态。',
  recovery_required: '本机恢复尚未完成，请先检查本机状态。',
  migration_preview_failed: '目录预览失败，请检查路径、文件格式和读取权限。',
  legacy_service_confirmation: '请确认旧隧道服务已停止并禁用自启。',
  updating: 'CFPanel 正在更新，请等待服务重新连接。',
  update_channel_changed: '更新渠道已变化，请重新检查更新。',
  update_conflict: '更新状态冲突，请等待现有操作完成并重新检查。',
  release_metadata: '无法取得官方发布信息，请检查网络。',
  release_check: '检查发布版本失败，请检查版本和网络。',
  restart_confirmation: '请确认更新后将重启 CFPanel。',
  internal_error: '操作未完成，请检查本机服务状态。',
}

// Only translate fixed, safe application errors, never infer authorization from CLI logs.
const diagnostics: Record<string, string> = {
  'cannot reach release source': '无法连接下载源，请选择其他来源或重新测速。',
  'invalid CFPanel backup archive': messages.invalid_backup,
  'previous backup restore needs local recovery; restart CFPanel before changing configuration': '上次备份恢复尚未完成，请重启 CFPanel 完成本机回滚后再操作。',
  'backup limit reached; delete a backup before creating or uploading another': messages.backup_full,
  'stop all managed tunnels and disable their automatic startup before restoring a backup': messages.restore_busy,
  "certificate cannot read DNS records; authorize the domain's zone in Cloudflare": '证书没有该域名区域的 DNS 读取权限，请在 Cloudflare 重新选择区域授权。',
  'DNS query timed out or could not reach Cloudflare': '读取已有 DNS 超时或连接失败，已保留上次的域名记录。',
  'Cloudflare returned an invalid DNS response': 'Cloudflare DNS 响应无效，已保留上次的域名记录。',
  'invalid Cloudflare certificate or tunnel credentials': messages.invalid_credentials,
  'Cloudflare authorization is missing or invalid': 'Cloudflare 授权缺失或未通过核验，请检查证书。',
  'a Cloudflare certificate is already configured; verify it or explicitly confirm reauthorization': '本机已有 Cloudflare 证书，请先验证当前授权；如需重新授权，请在确认窗口中明确继续。',
  'a usable cloudflared binary is required': '需要可运行的 cloudflared，请先检查或安装。',
  'cloudflared command failed; verify account permissions and CLI compatibility': messages.upstream_failed,
  'context deadline exceeded': messages.upstream_timeout,
  'DNS record changed since it was read': messages.dns_conflict,
  'a verified DNS API token is required': messages.dns_token_required,
  "zone is not present in this account's verified zone list": '当前 DNS Token 无法访问所选区域，请检查区域范围和 Zone Read 权限。',
  'an identical DNS record already exists': messages.dns_record_exists,
  'a previous DNS write needs verification before another write': messages.dns_write_review,
  'Cloudflare rejected the DNS write request': messages.dns_write_rejected,
  'DNS API token cannot edit records in this zone': messages.dns_write_forbidden,
  'DNS record was not found in the selected zone': messages.not_found,
  'DNS record type or fields are not supported for editing': '仅支持 A、AAAA、CNAME、TXT、MX、CAA、SRV 和子域 NS 的有效字段；未知设置或区域根 NS 保持只读。',
  'DNS write result is uncertain; verify the remote record before retrying': 'DNS 写入结果暂时不能确认。系统没有重试，请先核验远端记录。',
  'DNS scan cursor expired or its identity changed; start a new scan': messages.dns_scan_cursor,
  'DNS scan is partial; inspect coverage before continuing': messages.dns_scan_partial,
  'Cloudflare rate limited the DNS API request': messages.cloudflare_rate_limited,
  'operation timed out': messages.upstream_timeout,
  'a conflicting task is already running': messages.task_conflict,
  'task is past its cancellable stage': '任务已进入不可取消阶段，请等待最终结果。',
  'idempotency key was reused with different parameters': '请求标识已用于其他参数，请核对任务状态后重新提交。',
  'stop the tunnel before replacing credentials': '更换凭据前请先停止本机隧道。',
  'explicit adoption confirmation required': '请确认将隧道接管到本机。',
  'Cloudflare local state is unavailable; check the data directory and permissions': 'Cloudflare 本机状态不可用，请检查数据目录和权限。',
  'certificate commit and restore failed; previous certificate is backed up': '证书保存与恢复失败，旧证书已备份，请检查本机文件。',
  'snapshot save and certificate restore failed; previous certificate is backed up': '状态保存与证书恢复失败，旧证书已备份，请检查本机文件。',
  'credential save and rollback failed; inspect local tunnel files': '凭据保存与回滚失败，请检查本机隧道文件。',
  'invalid tunnel name': '隧道名称格式无效。',
  'invalid tunnel protocol': '隧道连接协议无效。',
  'invalid DNS hostname': 'DNS 域名格式无效。',
  'confirmation name does not match tunnel': '确认名称与隧道名称不一致。',
}

export function errorMessage(message: string, code = ''): string {
  if (!code && message.startsWith('cloudflared command failed; verify account permissions and CLI compatibility (')) {
    const reason = message.split('\n', 1)[0]
    if (reason.endsWith('(permission)')) return 'Cloudflare 拒绝此操作，请检查 Token 权限和账号范围；详情见日志。'
    if (reason.endsWith('(network)')) return '无法连接 Cloudflare，请检查网络；详情见日志。'
    if (reason.endsWith('(conflict)')) return '远端资源存在冲突，请核对隧道或域名状态；详情见日志。'
    if (reason.endsWith('(rate_limit)')) return 'Cloudflare 请求过于频繁，请稍后重试；详情见日志。'
    return messages.upstream_failed
  }
  const known = diagnostics[message]
  if (code && messages[code]) {
    if (['invalid_input', 'cloudflare_not_ready', 'task_conflict'].includes(code) && known) return known
    if (['invalid_input', 'invalid_upload', 'upload_too_large'].includes(code) && /[\u3400-\u9fff]/.test(message)) return message
    return messages[code]
  }
  if (known) return known
  if (/[\u3400-\u9fff]/.test(message)) return message
  if (code) return '请求未完成，请核对当前状态。'
  return '操作未完成，请查看诊断详情并核对当前状态。'
}

export function presentError(reason: unknown): string {
  if (reason instanceof TypeError || (reason instanceof DOMException && reason.name === 'AbortError')) return '连接失败或请求超时，请检查网络后重试。'
  return errorMessage(reason instanceof Error ? reason.message : String(reason))
}
