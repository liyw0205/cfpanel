# CFPanel API

本文对应 `v0.69.0` 的公开 HTTP 接口。默认监听 `0.0.0.0:19119`，请求地址为 `http://<server-ip>:19119`，其中 `<server-ip>` 为运行机器的地址；所有 `/api/` 响应禁止缓存。管理 Token 不是 Cloudflare API Token，也不是 Bearer Token。接口可能涉及真实资源操作；`202` 只表示请求已接受，不表示任务成功。

## 认证与请求约定

| 方法与路径 | 请求 | 成功响应 |
| --- | --- | --- |
| `GET /api/auth/state` | 无需登录 | `{ "setupRequired": true }` |
| `POST /api/auth/setup` | `{ "token": "example-token-123", "tokenConfirm": "example-token-123" }`；仅首次配置 | `{ "csrf": "...", "expires": "..." }`，并设置会话 Cookie |
| `POST /api/auth/login` | `{ "token": "example-token-123" }` | 同上 |
| `GET /api/auth/session` | 登录会话 | `{ "csrf": "...", "expires": "..." }` |
| `POST /api/auth/logout` | 无请求体，需 CSRF | `{ "ok": true }`，仅退出面板会话 |
| `PUT /api/auth/token` | `oldToken`、`newToken`、`newTokenConfirm` | `{ "ok": true }`，所有旧会话失效 |

Token 至少 8 个 Unicode 字符、最多 128 个 UTF-8 字节。会话 Cookie 名为 `cfpanel_session`，有效期 24 小时，`HttpOnly`、`SameSite=Strict`，路径为 `/api/`；HTTPS 部署使用 `Secure`。

除 `auth/state`、`auth/setup`、`auth/login` 外，接口需要会话 Cookie。登录后的非 GET/HEAD 请求还必须携带 `X-CSRF-Token`。浏览器写请求需同源，反向代理域名通过 `server.publicBaseUrl` 配置；不提供跨域 CORS。JSON 请求使用 `Content-Type: application/json`，最多 1 MiB，只接受一个 JSON 文档，拒绝未知字段。

任务写请求可携带 `Idempotency-Key`：同种操作、同目标、相同参数返回原任务；同键不同参数返回 `409 task_conflict`。不要对结果不确定的写操作自动生成新键重试。

在已登录的同源页面中提交只读刷新任务：

```js
const session = await fetch('/api/auth/session', { credentials: 'same-origin' }).then(r => r.json());
const response = await fetch('/api/tunnels/refresh', {
  method: 'POST', credentials: 'same-origin',
  headers: { 'X-CSRF-Token': session.csrf, 'Idempotency-Key': 'example-refresh-001' }
});
const result = await response.json();
if (!response.ok) throw new Error(result.error.code);
// result.taskId 用于查询最终状态，不能把 202 当成已成功。
```

本地控制接口 `/api/control/*` 仅供 CLI/helper 使用，不是浏览器管理接口，不应转发或暴露控制密钥。

## 概览

从 `v0.3.0` 开始提供 `GET /api/overview`。该接口只读，未登录返回 `401`。

在已登录的同源页面中读取：

```js
const response = await fetch('/api/overview', { credentials: 'same-origin' });
if (!response.ok) throw new Error(`HTTP ${response.status}`);
const overview = await response.json();
```

### 返回内容

| 字段 | 内容 |
| --- | --- |
| `status` | 与 `/api/status` 相同：版本、实例 ID、启动时间、实际监听端口、配置端口、是否需要重启及数据目录 |
| `cloudflare` | 与 `/api/cloudflare/status` 相同：授权状态、证书是否存在、账户 ID、观察时间、过期标记和错误 |
| `tunnels.total` | 远端缓存与本机记录合并后的隧道数 |
| `tunnels.managed` | 已由本机接管的隧道数 |
| `tunnels.localRunning` | 本机托管且实际运行状态为 `running` 的数量，不使用保存的运行标记代替实际进程状态 |
| `tunnels.remoteKnown` | 是否已有远端列表的有效观察时间 |
| `tunnels.remoteTotal` | 远端缓存中的隧道数；尚未观察时为 `null` |
| `tunnels.remoteConnections` | 远端缓存中的连接总数；尚未观察时为 `null` |
| `tunnels.checkedAt`、`stale`、`error` | 远端观察时间、过期或错误标记与可选错误摘要 |
| `tasks.total`、`active` | 全部保留任务的总数与活动数，不受 `/api/tasks` 的 100 条列表上限影响 |
| `tasks.recent` | 最近启动的五条任务，空时为 `[]` |

远端统计不包含仅存在于本机的记录。已观测到零隧道或零连接时返回 `0`，未观测时返回 `null`；过期或刷新失败时保留已观测值，并通过 `stale` 和 `error` 表明状态。时间使用 UTC，尚未观察的时间为 `0001-01-01T00:00:00Z`。

任务摘要只包含 `taskId`、`kind`、`targetId`、`state`、`phase`、`startedAt`、`changedAt` 和可选的 `finishedAt`、`deadlineAt`。活动状态包括 `queued`、`running`、`waiting_user`、`cancelling`；摘要不包含授权链接、凭据、任务结果、错误详情或请求摘要。

读取概览不会授权 Cloudflare、刷新远端列表、检查更新或安装程序。远端数据由现有授权与刷新流程维护；本机运行与远端连接是不同指标，进程存活不代表远端连接健康。概览页面仍使用已有模块快照和实时同步，不额外增加轮询。

## 配置与状态

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/status` | 返回 `version`、`instanceId`、`startedAt`、`port`、`configuredPort`、`restartRequired`、`dataDir` |
| `GET /api/config` | 返回完整公开配置；不返回外部二进制路径 |
| `PATCH /api/config` | 提交当前完整公开配置及其 `revision`，成功返回 `{ "config": {...}, "restartRequired": false }` |
| `GET /api/panel-service` | 返回 Linux 面板 systemd 服务的 `supported`、`installed`、`available`、`enabled`、`bootReady`、`scope`、`unit`、可选 `error` |
| `PATCH /api/panel-service` | `{ "enabled": true }`；只 enable/disable 已登记的面板 unit，不启停当前服务；返回新的服务状态 |

`/api/panel-service` 需要登录，`PATCH` 还需通过同源和 CSRF 校验。修改时若 systemd 不可用、unit 与安装身份不符或用户级 linger 不可用，会返回 `422 panel_service`，并附带当前 `status`；不会执行 sudo 或修改隧道服务。Windows/Termux 报告 `supported: false`。

配置包含 `schemaVersion`、`revision`、`server`（`bind`、`port`、`publicBaseUrl`）、`cloudflared`（`binaryMode`、`checkIntervalHours`）、`runtime`（`mode`、`systemdScope`、`autoStartDefault`）、`tunnelDefaults`（`originUrl`、`protocol`）、`update`（`channel`、`checkIntervalHours`）。修改监听配置可能需要重启，不会立即换端口。配置过期返回 `409 revision_conflict`。浏览器不能设置 `cloudflared.externalPath`。

## Cloudflare 授权

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/cloudflare/status` | 返回 `state`、`certificatePresent`、可选 `accountId`、`checkedAt`、`stale`、可选 `error` |
| `POST /api/cloudflare/login` | 无请求体；返回 `202 Task`，任务可携带官方授权 `url` |
| `GET /api/cloudflare/login/{taskId}` | 返回对应授权任务 |
| `POST /api/cloudflare/cert/import` | 单文件 multipart，字段 `file`，最多 64 KiB；返回 `202 Task` |
| `POST /api/cloudflare/logout` | `{ "confirm": true }`；返回清除本机授权的 `202 Task` |

授权状态为 `missing`、`invalid`、`unverified`、`authorized`、`unknown`。读取状态不触发远端核验。导入会校验文件并核验账户，成功才替换本机证书；失败保留旧授权。网络超时与授权无效不是同一回事，不能仅凭任务错误判定证书已失效。Cloudflare logout 只清除本机账户证书，保留隧道凭据与远端隧道，不撤销云端授权。

授权 `checkedAt` 是最近成功验证时间，不是证书到期时间；授权 `stale` 不受远端列表一分钟缓存 TTL 影响，只表示缺少验证或存在真实错误。远端列表仍独立标记 `stale`，证书变化会清空原证书的远端观察，不能复用旧授权状态。

## Cloudflare 账号与 DNS 管理

区域/记录的 GET 只返回缓存。两个刷新 POST 可带 `automatic: true`，任务将标记为自动读取并沿用现有互斥、鉴权和日志保留规则；省略时为手动任务。前端在进入页面或切换查询时自动刷新缺失/较旧的缓存，同一查询至少间隔一分钟自动尝试，任务完成后重新 GET 缓存；该间隔为浏览器节流，不是服务端定时任务。

`GET /api/cloudflare/accounts` 返回 `items`。每项包含本地 profile `id`、`name`、固定 Cloudflare `accountId`、授权状态和 `dnsToken` 状态；不会返回证书或 Token 明文。内置旧账号 ID 为 `legacy`，新 profile ID 为 32 位十六进制字符串。

| 方法与路径 | 请求与响应 |
| --- | --- |
| `POST /api/cloudflare/accounts` | `{ "name": "备用账号" }`；创建本地资料，不创建 Cloudflare 账号 |
| `PATCH /api/cloudflare/accounts/{accountId}` | `{ "name": "新名称", "revision": 1 }`；按 revision 重命名 |
| `DELETE /api/cloudflare/accounts/{accountId}` | `{ "confirm": true, "revision": 1 }`；仅移除本机资料，有本地隧道绑定、活动任务或待核验 DNS 写入时返回冲突 |
| `GET /api/cloudflare/accounts/{accountId}/status` | 该 profile 的证书状态与固定 Cloudflare Account ID |
| `POST /api/cloudflare/accounts/{accountId}/login` | 启动该账号的官方浏览器授权任务，返回 `202 Task` |
| `POST /api/cloudflare/accounts/{accountId}/cert/import` | 单文件 multipart `file`，最多 64 KiB；验证账号身份后返回 `202 Task` |
| `POST /api/cloudflare/accounts/{accountId}/logout` | `{ "confirm": true, "revision": 1 }`；只清除本地证书，不调用远端 revoke |
| `GET /api/cloudflare/accounts/{accountId}/dns-token` | 返回有效 `configured/state/revision/source` 及独立 `saved/enabled/localRevision`，不返回 Token |
| `PUT /api/cloudflare/accounts/{accountId}/dns-token` | `{ "token": "...", "enabled": true, "revision": 0 }`；revision 使用 localRevision；token 留空保留保存值，关闭保留值并回退全局。省略 enabled 兼容旧接口的有效 revision；返回 `202 Task` |
| `DELETE /api/cloudflare/accounts/{accountId}/dns-token` | `{ "confirm": true, "scoped": true, "revision": 1 }`；revision 使用 localRevision。只清除单独配置及 DNS 缓存，恢复已启用 DNS 的全局 Token；有待核验写入时拒绝。省略 scoped 兼容旧接口 |
| `GET /api/cloudflare/accounts/{accountId}/zones?page=1&search=example.com` | 返回本地缓存的可访问区域分页；search 是完整区域名 |
| `POST /api/cloudflare/accounts/{accountId}/zones/refresh` | `{ "page": 1, "search": "", "automatic": false }`；只读取当前区域页，返回 `202 Task`；automatic 可选 |
| `GET /api/cloudflare/accounts/{accountId}/zones/{zoneId}/records?page=1&type=A&search=www.example.com` | 返回本地缓存的 DNS 记录分页；筛选条件按当前 zone 校验 |
| `POST /api/cloudflare/accounts/{accountId}/zones/{zoneId}/records/refresh` | `{ "page": 1, "search": "", "type": "", "automatic": false }`；只读取当前记录页，返回 `202 Task`；automatic 可选 |
| `POST /api/cloudflare/accounts/{accountId}/zones/{zoneId}/records` | `{ "input": { "type": "A", "name": "www", "content": "203.0.113.10", "ttl": 1, "proxied": false }, "page": 1 }`；创建后只读核验，返回 `202 Task` |
| `PATCH /api/cloudflare/accounts/{accountId}/zones/{zoneId}/records/{recordId}` | `{ "input": { ... }, "expectedFingerprint": "...", "page": 1 }`；重新读取旧记录并比对指纹后更新，返回 `202 Task` |
| `DELETE /api/cloudflare/accounts/{accountId}/zones/{zoneId}/records/{recordId}` | `{ "expectedFingerprint": "...", "confirm": true, "page": 1 }`；确认删除并核验远端已不存在，返回 `202 Task` |
| `GET /api/cloudflare/accounts/{accountId}/zones/{zoneId}/records/pending` | 返回本区域需要核验的本地写入意图，不包含 DNS 内容 |
| `POST /api/cloudflare/accounts/{accountId}/zones/{zoneId}/records/pending/{intentId}/verify` | 发起只读核验任务；不会重放原写入 |
| `POST /api/cloudflare/accounts/{accountId}/zones/{zoneId}/records/pending/{intentId}/dismiss` | `{ "confirm": true }`；仅解除本地保护，不修改远端记录 |

账号 ID 必须属于 Token 所在的已核验 Cloudflare 账号。区域列表只表示该 Token 可访问的区域，不代表账号拥有的全部区域。DNS Token 与隧道 cert 分离；只读操作需要目标区域的 `Zone Read` 和 `DNS Read`，写入还需要 `DNS Edit`。Token 状态字段 `writeState` 为 `unknown`、`verified` 或 `forbidden`，只会由用户触发的真实写入响应更新，不创建测试记录探测权限。区域、记录查询需先配置并验证 DNS Token，缓存按账号、Token 指纹/修订号、区域及分页筛选隔离。状态中的 `stale` 表示需要刷新缓存，不表示授权过期。

区域与记录的有效缓存均为五分钟。`automatic: true` 的刷新复用有效缓存；手动刷新复用十五秒内取得的结果，重叠的同查询读取复用等待期间完成的结果。刷新仍返回正常任务并保留日志；普通 DNS 刷新在前端静默处理。上游返回 `429` 后，同一 Token 的 DNS 读取按 `Retry-After` 冷却，无该响应头时默认一分钟；冷却期间任务记录限流错误而不继续发起上游请求，不清空已有分页缓存。DNS 写入的冲突检查和写后核验仍实时读取，不使用列表缓存代替核验。

可写类型为 A、AAAA、CNAME、TXT、MX、CAA、SRV、子域委派 NS、PTR、TLSA、SSHFP、DS、DNSKEY、HTTPS、SVCB、NAPTR 和 URI。只有 A、AAAA、CNAME 支持代理。CAA 使用结构化 `data: { "flags": 0, "tag": "issue", "value": "letsencrypt.org" }`，Tag 接受 `issue`、`issuewild`、`iodef`。SRV 使用 `data: { "priority": 10, "weight": 5, "port": 5060, "target": "sip.example.net" }`，服务与协议从记录名的 `_service._proto` 标签读取。NS 将目标 nameserver 放在 `content`，仅允许子域委派；区域根 NS 保持只读。PTR 在 `content` 中传入目标域名，仅操作已授权的现有区域。

高级类型必须传入下列全部 `data` 字段，包括零和空字符串，不传 Cloudflare 派生的 `content`。域名和十六进制摘要按类型规范化，未知字段或未支持的枚举值保持只读。

| 类型 | `data` 字段与校验 |
| --- | --- |
| TLSA | `usage` 0–3、`selector` 0–1、`matching_type` 0–2、`certificate` 十六进制；匹配类型 1/2 分别要求 32/64 字节摘要，0 为原始数据；名称以 `_端口._tcp`、`_udp` 或 `_sctp` 开头，端口 1–65535 |
| SSHFP | `algorithm` 为 1/2/3/4/6，`type` 为 1/2，`fingerprint` 分别为 20/32 字节十六进制摘要 |
| DS | `key_tag` 0–65535、`algorithm` 1–255、`digest_type` 1/2/4、`digest` 分别为 20/32/48 字节十六进制摘要 |
| DNSKEY | `flags` 只允许 ZONE(256)、REVOKE(128)、SEP(1) 位的组合，`protocol` 固定 3、`algorithm` 1–255、`public_key` 为非空标准 Base64 |
| HTTPS / SVCB | `priority` 0–65535、`target` 域名或 `.`、`value` 为服务参数字符串；优先级 0 的 AliasMode 要求非根目标和空参数 |
| NAPTR | `order`、`preference` 0–65535；`flags` 为空或 s/a/u/p，`service`、`regex` 各最多 255 个可打印 ASCII 字符，`replacement` 为域名或 `.`；非空正则表达式要求分隔符格式和可选 `i` 标志，且 replacement 为 `.`，不会执行表达式 |
| URI | `weight` 0–65535、`target` 为带协议的绝对 URI（最多 2048 字符）；优先级必须另放在 **input 顶层的 `priority`**，范围 0–65535 |

HTTPS/SVCB 的 `value` 最多 4096 字符，支持 `mandatory`、`alpn`、`no-default-alpn`、`port`、`ipv4hint`、`ech`、`ipv6hint`、`dohpath`、`ohttp`。参数名不能重复，mandatory 列出的参数必须存在；no-default-alpn 要求 alpn；port 为 1–65535；dohpath 须以 `/` 开头且包含 `{?dns}` 或 `{&dns}`。未知参数暂不支持写入。参数顺序和表示形式会规范化，ALPN 值顺序保留。TLSA 原始十六进制与 DNSKEY Base64 字符串上限均为 8192 字符；只校验编码与字段范围，不验证证书或密钥的密码学有效性，也不启用或关闭区域 DNSSEC。

URI 请求示例：

```json
{"input":{"type":"URI","name":"_https._tcp","priority":10,"data":{"weight":20,"target":"https://example.net/path"},"ttl":300,"proxied":false},"page":1}
```

名称会按区域归一化；新增检查同名记录冲突，修改和删除要求旧指纹。指纹包含结构化数据、记录设置、Cloudflare 元数据、注释和标签；出现未知字段、无法安全表示的设置或超出展示上限的结构化字段时，该记录保持只读，列表中的其他记录仍可正常查看。写入后由只读 GET 核验，不自动重试。超时或中断会持久化待核验意图并锁住相关名称；可再次只读核验，或在人工确认远端状态后解除本地保护。待核验期间不能更换/清除该账号 DNS Token、删除账号或恢复备份。备份包含待核验意图，恢复不会静默清除它。

`cloudflare.dns-token.*`、`cloudflare.zones.refresh`、`cloudflare.records.*` 和 `tunnel.dns.*` 任务进入日志页的 DNS 分类。请求摘要不记录 TXT 内容，结果 JSON 不返回记录内容或 Token；记录列表本身会显示 Cloudflare 返回的内容。清除 Token 不会撤销 Cloudflare 上的 Token，也不影响隧道授权。

## API Token 与应用管理

所有账号复用 Cloudflare 本地 profile，不要求隧道证书。全局 Token 通过 `services` 选择 DNS、Pages、Workers 的适用范围，各账号各服务的独立 Token 启用后覆盖全局，关闭时保留值并回退。以下路径中的 `{id}` 是本地 profile ID，正文中的 `accountId` 是 32 位 Cloudflare Account ID。

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/apps/accounts` | `{ "items": [...], "global": {...} }`；账号项包含身份及 `tokens.workers/pages`，各含 `configured`、`saved`、`enabled`、`source`、独立 `revision`、`effectiveRevision`；兼容顶层应用状态表示 Workers |
| `GET /api/apps/token` | 全局 Token 状态：`configured`、`accountId`、`revision`、`services`、`verifiedService`、`checkedAt`；不返回明文 |
| `PUT /api/apps/token` | `profileId`、`accountId`、`token`、`services`（dns/pages/workers 数组）、当前全局 `revision`；token 留空保留已有值，可用空数组关闭全部范围。新值至少选一项并核验读取权限，返回 `202 Task`；旧 provider 参数继续兼容 |
| `DELETE /api/apps/token` | `{ "confirm": true, "revision": 1 }`；清除本机全局 Token，保留各单独配置，返回 `202 Task` |
| `PUT /api/apps/accounts/{id}/workers/token` | `accountId`、`token`、`enabled`、独立 `revision`；空 token 保留已保存值，未保存不得启用；返回 `202 Task` |
| `PUT /api/apps/accounts/{id}/pages/token` | 同上，仅覆盖 Pages，不改变 Workers 或 DNS |
| `DELETE /api/apps/accounts/{id}/{workers\|pages}/token` | `confirm: true`、独立 `revision`；清除该平台独立值并回退全局，返回 `202 Task` |
| `PUT /api/apps/accounts/{id}/token` | `accountId`、`token`、`provider`（workers/pages）、当前应用单独配置 `revision`；返回 `202 Task` |
| `DELETE /api/apps/accounts/{id}/token` | `{ "confirm": true, "revision": 1 }`；清除应用覆盖并回退全局，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/bind` | `accountId`、`provider`（dns/workers/pages）；使用有效应用 Token 或全局 Token 验证并固定身份，返回 `202 Task` |
| `GET /api/apps/accounts/{id}/applications?provider=workers` | provider 为 workers/pages；返回本地缓存 `{ "items": [...], "records": [...], "checkedAt": "...", "stale": false, "cacheMiss": false }`，`records` 包含所选平台的本机管理记录，即使远端缓存为空也返回；不触发云端请求 |
| `POST /api/apps/accounts/{id}/refresh` | `{ "provider": "workers", "automatic": false }`；读取所选平台的完整列表并更新缓存，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers` | `{ "name": "example-worker", "confirmName": "example-worker", "source": "export default {}", "compatibilityDate": "2026-12-01", "compatibilityFlags": ["nodejs_compat"], "bindings": [{ "name": "MODE", "type": "plain_text", "value": "production" }] }`；新建 ES Module Worker，支持用下述 `bundle` 替代 `source`，可使用 `plain_text`、`secret_text`、`json` 绑定，返回 `202 Task` |
| `POST /api/apps/worker-bundle/preview` | 已登录且通过 CSRF 的单文件 multipart，字段 `file`，最多 20 MiB ZIP；只在内存解析并返回 `WorkerBundle`，不保存文件或访问 Cloudflare |
| `GET /api/apps/accounts/{id}/resources?type=kv_namespace&provider=pages` | provider 为 workers/pages，省略默认 workers；使用对应平台的有效 Token。type 支持 `kv_namespace`、`d1`、`r2_bucket`；R2 可附加 `jurisdiction=eu/us/fedramp/fedramp-high`。返回 `{ "items": [{ "type": "kv_namespace", "id": "...", "name": "..." }], "checkedAt": "..." }`，不读取资源内容、不返回部分分页结果 |
| `GET /api/apps/accounts/{id}/resources/managed` | 只读本机资源归属清单 `{ "items": [...] }`，包含本机 24 位十六进制 id、provider、ownership、资源元数据、revision 和可选 deleteIntent，不访问云端 |
| `GET /api/apps/accounts/{id}/resources/managed/{entryId}/d1/tables` | revision、可选 offset（0至1000000），返回 items（name/type/sql）、offset、hasMore；每页50个表或视图，过滤内部表，使用资源对应平台有效 Token |
| `GET /api/apps/accounts/{id}/resources/managed/{entryId}/d1/rows` | revision、table、可选 offset；固定 SELECT，仅浏览已核验的表或视图，返回 table、columns、rows、offset、hasMore；每页50条，每个 cell 为保留上游精度的 JSON 文本字符串，无任意 SQL 入参 |
| `POST /api/apps/accounts/{id}/resources/managed/{entryId}/d1/export` | revision、confirmName、confirmImpact: true、options: {table: ""或单表名, mode: "full"/"schema"/"data"}；可选 resumeTaskId 只查询已有导出；返回202 Task，kind 为 apps.resources.d1.export，需 CSRF，建议 Idempotency-Key |
| `GET /api/apps/accounts/{id}/resources/managed/{entryId}/d1/download` | revision、已完成导出的 taskId；重新验证原账号/资源/Token，按已存 bookmark 查询同一导出后下载，不接受客户端 URL/bookmark。最多64MiB/两分钟，成功返回 SQL 附件及 X-Content-SHA256，无部分文件 |
| `POST /api/apps/accounts/{id}/resources/managed/{entryId}/d1/preview` | revision、purpose（write/initialize/migrate/restore）、label、sql；或 multipart request(JSON，不带sql)+file(SQL)。返回 fingerprint、sha256、bytes、repeated，不执行 SQL |
| `POST /api/apps/accounts/{id}/resources/managed/{entryId}/d1/apply` | 相同草稿及 fingerprint、confirmName、confirmImpact:true；repeated 时额外 confirmRepeat:true。返回 apps.resources.d1.execute Task；需要 CSRF，建议 Idempotency-Key |
| `POST /api/apps/accounts/{id}/resources/managed/{entryId}/d1/resolve` | revision、operationId、confirmName；只查询已有 bookmark；可 acceptUnchecked:true 明确解除未知结果的本地锁；uploading 阶段直接结束为未提交。不重新执行 SQL |
| `GET /api/apps/accounts/{id}/resources/managed/{entryId}/kv/keys` | 必填 revision；可选 prefix、cursor，返回 items 和下一页 cursor，每页100键；空 cursor 表示结束。使用资源记录对应平台的有效 Token，已有引用也可读取，未决删除拒绝读取 |
| `GET /api/apps/accounts/{id}/resources/managed/{entryId}/kv/value` | revision、key；返回 size、encoding（utf8/base64）、data、truncated、sha256、可选 expiration；原值最多25 MiB，预览最多64 KiB |
| `GET /api/apps/accounts/{id}/resources/managed/{entryId}/kv/download` | revision、key；附件下载完整原始值，固定 kv-value.bin，不根据键名生成文件路径 |
| `GET /api/apps/accounts/{id}/resources/managed/{entryId}/kv/export` | revision、可选 prefix；完整分页读取后返回 ZIP，最多1000键/64 MiB原始值/两分钟，不返回部分压缩包。manifest.json 保存原始元数据/过期时间/摘要及读取时间，values/ 保存原始字节；atomicSnapshot=false，最终一致性不保证原子快照。内容只读且不持久保存，不属于配置备份；同一面板同时仅处理一个值读取或导出，忙时429 |
| `GET /api/apps/accounts/{id}/resources/managed/{entryId}/kv/edit` | revision、key；返回完整 key、encoding、data、metadataJSON 字符串及可选 expiration，不使用截断预览，元数据数字不经过 JS Number 转换 |
| `POST /api/apps/accounts/{id}/resources/managed/{entryId}/kv/preview` | 只读预览 KVMutationRequest，返回 fingerprint、requestSha256、current、targets、skipped、overwrite、bytes；两分钟上限 |
| `POST /api/apps/accounts/{id}/resources/managed/{entryId}/kv/apply` | 同一草稿及预览 fingerprint、confirmName、confirmDataLoss: true；覆盖时另需 confirmOverwrite: true。返回 `202 Task`，kind 为 apps.resources.kv.write/delete/import |
| `POST /api/apps/accounts/{id}/resources/managed/{entryId}/kv/resolve` | revision、operationId、confirmName，可选 acceptUnchecked: true；只读核验所有目标或明确解除本地意图，返回 `202 Task`，kind 为 apps.resources.kv.resolve |
| `POST /api/apps/accounts/{id}/resources/register` | provider、type、resourceId、jurisdiction、confirmName；读取云端元数据后仅关联本机记录，ownership 为 referenced，不授予删除权，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/resources/managed/{entryId}/preview` | 当前 revision；核验身份并扫描引用，task.result.preview 包含 record、remote、references、blockers、scanComplete、fingerprint、checkedAt；只读云端，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/resources/managed/{entryId}/delete` | revision、confirmName、最新 preview 的 fingerprint、confirmDataLoss: true、confirmScope: true；重新预览通过后保存意图，仅一次 DELETE，完整列表核验不存在才成功，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/resources/managed/{entryId}/verify` | revision、confirmName，可选 acceptPresent: true；只读核验未决删除，明确接受仍存在后才解除意图，后续删除必须重新预览，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/resources/managed/{entryId}/forget` | revision、confirmName；仅解除本机记录，未决删除拒绝解除，不发送云请求，返回 `202 Task` |
| `GET /api/apps/accounts/{id}/workers/{name}` | 返回 Worker 的缓存详情、绑定摘要、配置指纹和可选本地接管记录；不含 Secret 原值或 JSON 绑定内容 |
| `GET /api/apps/accounts/{id}/worker-services?provider=workers或pages` | 使用当前账号对应服务的有效 Token 完整读取目标 Worker 列表；省略 provider 默认 workers，返回 `{ "items": [...] }`，需登录且禁止缓存；Pages 不借用 Workers 独立 Token，不调用目标业务接口 |
| `GET /api/apps/accounts/{id}/worker-durable-objects` | 使用当前账号 Workers 有效 Token 完整读取已有 DO 命名空间，返回 `{ "items": [{ "id": "32位ID", "name": "命名空间名称", "class": "ChatRoom", "script": "rooms" }] }`；需登录且禁止缓存，不读写 DO 数据 |
| `GET /api/apps/accounts/{id}/workers/{name}/edit` | 实时读取已管理 Worker 的完整产物、配置、线上版本和部署 ID，返回 `worker`、入口 `source`、`moduleName`、`bundle`、`bundleSha256`、`versionId`、`deploymentId`、编辑 `fingerprint`、本机 `revision`、源码/设置摘要；不返回绑定 Secret 原值 |
| `GET /api/apps/accounts/{id}/workers/{name}/edit?mode=version` | 明确读取当前单版本100%部署的固定 ES Module 版本，额外返回 `versioned: true`、`versionNumber` 与 `sourceMaps`；默认接口不自动切换，其他 mode 为 `400 invalid_input` |
| `GET /api/apps/accounts/{id}/worker-history` | 本机历史索引列表，返回 `{ "items": [{ "name": "worker-name", "count": 1, "latest": {...} }] }`，包括已删除/解除管理的 Worker；按固定账号过滤，不需要云端 Token，需面板登录 |
| `GET /api/apps/accounts/{id}/workers/{name}/history` | 本机修改/删除前快照，返回 `{ "items": [...], "limit": 10 }`；列表仅含用途、身份、时间、版本/部署、模块数、大小与摘要，不调用 Cloudflare |
| `POST /api/apps/accounts/{id}/workers/{name}/history` | `confirmName`、当前管理记录 `revision`；读取代码/配置、Cron、域名/路由与 workers.dev 后保存本机组合快照，返回 `202 Task`，kind 为 `apps.worker.history.save`；需要登录、CSRF，建议 Idempotency-Key，不修改 Cloudflare |
| `GET /api/apps/accounts/{id}/workers/{name}/history/{snapshotId}` | 返回 `entry`、`schema`、`id`、`accountId`、`name`、完整 `bundle` 和可回读 `settings`；删除快照还含 `scriptType`、`deletion`，Cron 快照含真实 `scriptType` 和 `crons` 数组。Secret 绑定仅保留名称和类型，需面板登录 |
| `GET /api/apps/accounts/{id}/workers/{name}/history/{snapshotId}/download` | 下载私有 ZIP，包含 `manifest.json`、`settings.json`、`modules/` 原始模块文件，Cron 快照另含 `crons.json`，禁止缓存 |
| `GET /api/apps/accounts/{id}/workers/{name}/history/{snapshotId}/preview` | 按需读取组合快照与当前远端状态的安全差异，90秒超时；需登录、已接管且无待核验操作，不写云端、历史、管理记录或刷新缓存 |
| `GET /api/apps/accounts/{id}/workers/{name}/deployments` | 实时读取云端近期部署，返回 `items`、当前 `workerTag`、部署 `fingerprint`、`latestVersionId`、本机 `record` 和 `checkedAt`；首项为当前部署，版本流量使用 `version_id`、`percentage`。不返回版本资源或 Secret |
| `POST /api/apps/accounts/{id}/workers/{name}/deployments/refresh` | `{ "automatic": false }`；只读核验近期部署及未决回滚，返回 `202 Task`，不重发回滚 |
| `POST /api/apps/accounts/{id}/workers/{name}/deployments/rollback` | `confirmName`、本机 `revision`、最新部署 `fingerprint`、`targetVersionId`、可选 `confirmSecrets`。目标须来自近期部署且不是当前单版本 100% 部署；返回 `202 Task`。首次不得强制，只有此前收到同目标 Secret 不兼容拒绝后才接受 `confirmSecrets: true` |
| `POST /api/apps/accounts/{id}/workers/{name}/deployments/acknowledge` | `confirmName`、本机 `revision`、最新部署 `fingerprint`；仅接受当前同身份 Worker 的部署，解除未决回滚锁，不调用部署写接口 |
| `POST /api/apps/accounts/{id}/workers/{name}/update` | `confirmName`、编辑接口的 `fingerprint` 和 `revision`、可选且互斥的 `source`/`bundle`、`bindings` 变量变更数组、可选 `resources` 资源绑定变更数组、`services` 服务绑定变更数组、`queues` 队列生产者绑定变更数组、`compatibility` 兼容配置及 `scriptSettings` 脚本设置；固定模式另传 `baseVersionId` 与可选 `sourceMaps`，核对后上传并验证，返回 `202 Task`，kind 为 `apps.worker.update` |
| `POST /api/apps/accounts/{id}/workers/{name}/refresh` | `{ "automatic": false }`；重新读取脚本列表和 Worker 设置，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers/{name}/adopt` | `{ "confirmName": "worker-name", "fingerprint": "..." }`；完整名称和最新配置指纹核验通过后，仅保存本机接管记录，返回 `202 Task`，不修改 Cloudflare 资源 |
| `POST /api/apps/accounts/{id}/workers/{name}/forget` | `{ "confirmName": "worker-name", "revision": 1 }`；解除本机管理，保留远端资源，返回 `202 Task`；待核验记录须先明确接管，或经完整远端列表确认不存在 |
| `GET /api/apps/accounts/{id}/worker-zones` | 返回应用有效 Token 的区域缓存 `{ "items": [...], "checkedAt": "...", "cacheMiss": false, "stale": false }` |
| `POST /api/apps/accounts/{id}/worker-zones/refresh` | `{ "automatic": false }`；读取此账号下可访问的区域，返回 `202 Task` |
| `GET /api/apps/accounts/{id}/workers/{name}/domains` | 返回域名缓存、当前本机 `record`、`checkedAt`、`cacheMiss`、`stale` |
| `POST /api/apps/accounts/{id}/workers/{name}/domains/refresh` | `{ "automatic": false }`；完整列举域名并核验未确定操作，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers/{name}/domains/attach` | `{ "confirmName": "worker-name", "revision": 1, "hostname": "app.example.com", "zoneId": "..." }`；确认区域身份与冲突后绑定并回读核验，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers/{name}/domains/detach` | `confirmName`、当前记录 `revision`、`hostname`、`zoneId`、`domainId`、当前域名 `fingerprint`；核对绑定身份后解除并回读，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers/{name}/domains/acknowledge` | `{ "confirmName": "worker-name", "revision": 1 }`；重新读取远端后接受当前状态，结束待核验记录，不重放原操作，返回 `202 Task` |
| `GET /api/apps/accounts/{id}/workers/{name}/access/{scope}` | scope 为 32 位 Zone ID 或 `workers-dev`；返回缓存 `scope`、`items`、可选 `zone`/`dev`、`record`、整体 `fingerprint`、`checkedAt`、`cacheMiss`、`stale` |
| `POST /api/apps/accounts/{id}/workers/{name}/access/{scope}/refresh` | `{ "automatic": false }`；读取所选区域路由或 workers.dev 设置，并核验相同 scope 的待核验操作，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers/{name}/access/{zoneId}/create` | `confirmName`、当前记录 `revision`、区域路由整体 `fingerprint`、`pattern`；新增绑定到当前 Worker 的路由，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers/{name}/access/{zoneId}/update` | `confirmName`、`revision`、`routeId`、此条路由的 `fingerprint`、新 `pattern`；仅修改当前 Worker 的匹配规则，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers/{name}/access/{zoneId}/delete` | `confirmName`、`revision`、`routeId`、此条路由的 `fingerprint`；删除路由，保留 Worker、DNS 和资源，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers/{name}/access/workers-dev/configure` | `confirmName`、`revision`、当前设置的 `fingerprint`、必填布尔值 `enabled` 与 `previews`；分别设置 workers.dev 与版本预览访问，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers/{name}/access/{scope}/acknowledge` | `confirmName`、`revision`；重新读取并接受对应 scope 的当前状态，不重新写入远端，返回 `202 Task` |
| `GET /api/apps/accounts/{id}/workers/{name}/routing` | 仅读本机完整域名/路由缓存，返回可选 `state`、本机 `record`、`checkedAt`、`cacheMiss`、`stale`；不调用 Cloudflare，不返回 Token |
| `POST /api/apps/accounts/{id}/workers/{name}/routing/refresh` | `{ "automatic": false }`；读取单 production 服务的完整域名、全部服务路由及 workers.dev 设置，返回 `202 Task`，kind 为 `apps.worker.routing.refresh`；可取消，最长90秒，无云端写入 |

完整路由缓存的 `state` 含 `name`、Worker `tag`、`domains`、`routes`、`dev` 和整体 `fingerprint`。域名保持独立域名接口的字段，增加 `editable`；路由保持独立区域接口的字段，增加 `zoneId`、`zoneName`。未知字段原值不返回，但参与一致性摘要并使关联只读；当前编辑器不支持的旧路由规则也只读。

刷新先读取服务完整路由索引，再逐区域核对账号与同ID关联，两次完整读取摘要一致才保存；区域发现列表不是完整路由范围的证明。缺权限、未完整读取、多个服务环境或读取中身份变化均不能形成成功基线。workers.dev 账号地址不可读时，仍返回已核实的开关与 `addressError`，不推定地址不存在。自动刷新一分钟内命中缓存，手动刷新重新读取；失败保留旧结果与原验证时间，账号或有效 Token 变化使缓存失效。任务结果仅含数量、摘要及 `remoteChanged: false`，详情通过缓存接口读取。所有接口需要面板登录，POST需同源及CSRF；此接口只提供完整只读基线，不执行快照恢复或代替独立域名/路由管理。

账号项的 `revision` 对应应用单独配置，未配置为 0；`global.revision` 独立用于全局配置。DNS Token 接口中的 revision 对应当前有效凭据。配置失败不替换原 Token，revision 冲突需重读后再提交。全局 Token 的 `accountId` 表示最近验证账号，不限制其他已绑定账号使用；各账号是否可访问仍由 Cloudflare 权限决定。

资源删除独立于应用删除，仅允许有确证创建归属、身份未变且无引用的资源。扫描使用当前账号 Workers 和 Pages 两套有效 Token，包含 Worker 设置及全部可读版本、Pages 双环境配置；公开 API 不能证明 Functions 历史绑定完整时阻止删除。confirmScope 要求用户确认 Token 覆盖账号全部应用、没有其他使用方或并行发布，列表不能自行证明权限全范围。R2 以名称、管辖区域和原始创建时间核对代际，不清空非空桶。缺权限、未读完分页、身份漂移及未决应用操作均阻止写入。

删除结果包含 entryId、verifyRequired，可包含 resourceDeleted、outcome（absent/present/replaced）及 acceptedPresent。响应丢失、404、重启或核验失败保留 deleteIntent，不重放 DELETE。本机解除结果为 forgotten: true；资源新建成功移除原意图与新增归属是同次原子写入，最多 256 条资源记录，首次写入升级 config schema 28 / 资源清单 schema 2。配置备份包含清单和意图，不包含资源数据；当前未决资源删除拒绝恢复覆盖。旧版创建记录不追溯认定归属，没有原始 R2 创建时间的记录不授予删除权。

D1 数据通过固定 `/raw` 查询读取，名称先参数化查询结构，再整体双引号转义；不按 SQL 前缀猜测是否只读。浏览结果单次受16MiB云端响应上限保护，分页不保证跨请求快照。示例整数 cell 为字符串 `"9007199254740993"`，SQL NULL 为 `"null"`，文本 cell 包含 JSON 引号，前端只对文本反序列化。

D1 导出只使用官方 polling + d1 compatibility。任务 result.d1Export 保存 entryId、revision、账号/数据库身份、provider、有效Token指纹、options、startedAt、bookmark、status，不包含数据、上游消息或 signed_url。每轮五分钟，active标记可从中断或失败任务通过resumeTaskId继续查询，范围/身份/Token必须保持一致；第一次响应缺少标记不能自动重发。complete后可下载，首次发起后一小时拒绝续查/下载；云端终态错误不冒充成功。导出可能短暂阻塞数据库查询，必须明确确认；已发起后不能取消云端导出。下载不携带Bearer/Cookie、不跟随重定向，文件名由数据库ID生成。任务记录不属于配置ZIP，也不构成数据库恢复能力；SQL写入与导入必须通过独立确认接口。

D1 SQL 文本最多1MiB，文件最多64MiB，必须为非空UTF-8；label最多128字节，migrate要求非空标签。preview核对身份、有效Token及本机最近十条执行记录，指纹包含用途、标签和脚本SHA256。apply重新预览核对；在官方import init之前持久化config30/资源清单4的d1Intent。init可能直接启动已有文件导入，不能自动重发；需要上传时PUT原字节、校验官方MD5 ETag、保存ingesting阶段后单次ingest。每轮五分钟，bookmark持久化后只poll；不拆分或猜测SQL，不建立数据库迁移表。

资源记录的d1Intent保存taskId、purpose、label、sha256、bytes、createdAt、stage及可选bookmark；d1History保留最近十条终态记录和语句/读取/写入数量。结果d1Outcome为complete/error/not_started/unchecked，verifyRequired表示仍未决；unchecked只解除本地锁。上传阶段未提交可明确结束；无bookmark的starting/ingesting未知结果不能推定失败。配置ZIP保存摘要/历史及意图，不含SQL原文、上传文件/URL或数据库数据；恢复不自动执行。未决意图阻止删除、解除、覆盖恢复，以及同一云端数据库在其他本机账号记录上的新写入/导出。原有固定表读取仍可用于核对数据。

`KVMutationRequest` 必填 revision、mode。write 传单个 `values: [{key, encoding: "utf8"或"base64", data, metadataJSON, expiration?}]`；delete 传单个 `keys: ["key"]`；import 用 multipart 的 request 字段传 JSON 参数、file 字段传 CFPanel KV 导出 ZIP，预览及提交均上传同一文件。import 可传 skipExpired: true 跳过已过期或剩余不足60秒的键；所有键都跳过时拒绝空操作。其他模式不得附带导入文件或 skipExpired。

单值25MiB、元数据1024字节；import 最多1000键/64MiB原始值/72MiB ZIP。写前校验内容和Token指纹，保存 config29/资源清单3 的 kvIntent，随后只发一个bulk请求，不重放或自动分批。持久意图只有任务ID、模式、键名、目标摘要和过期时间；请求身份仅保存散列。成功结果 kvVerified: true；未知 verifyRequired: true，可有 matched 数量；明确接受返回 acceptedUnchecked: true，不表示成功。KV最终一致且bulk非事务，当前内容全部匹配才清除意图。资源清单单文件上限1MiB，备份其他文件限制不变；未决kvIntent阻止删除、解除和恢复覆盖，恢复后只读核验。

带 `services` 的全局保存任务结果包含 `saved`、实际可用的 `services`、`invalidToken`、`checks`、`readAccessVerified` 与 `writeAccessVerified: false`。`checks` 逐项记录 `service`、`state`（`verified` / `denied` / `invalid` / `unavailable`）及去敏 `message`。新 Token 验证全部所选范围；留空保存只核验新启用范围或变更后的验证账号。明确拒绝某些服务而其他服务可用时任务成功，只保存可用范围。所有服务拒绝、Token 无效或任何服务暂时无法验证时任务失败，`saved: false`，原配置不变；失败结果里的 `services` 只是本次确认可用的候选，不是已保存范围。网络、限流、资源不存在及不完整响应不自动认定为权限不足。

核验只读取所选账号、平台的资源，不推定其他服务或写入权限；继承的 DNS Token 首次读取区域前为 `unverified`。全局 Token 改变后旧应用/DNS 缓存及权限证据失效；已有单独配置继续有效。存在待核验 DNS 写入时拒绝全局 Token 变更。

Workers Token 保存、账号绑定与应用刷新采用同一发现策略。当前列表首个结构化 `404`，或首个结构化 `403` 且错误码含 `10000` 时，使用同一账号与同一 Token 尝试旧 Scripts 列表，只有完整读取成功才返回兼容结果；无效 Token、其他错误及后页失败不回退。旧接口失败仍按其真实错误分类，临时故障或无效 Token 不作为缺权限保存。应用缓存与刷新任务包含 `discoverySource`（`workers` / `scripts` / `pages`）和 `discoveryLimited`；`scripts` 为有限的已部署脚本列表，不代表完整当前应用索引。全局保存的相应 `checks` 可含 `discoveryLimited: true` 及兼容说明，不改变单独 Token 覆盖规则或推定写权限。

应用列表项包含 `name`、`provider` 及可选 `createdAt`、`modifiedAt`、`domains`、`url`、`deployment`、`source` 和 Workers 的 `etag`、`tag`、模块/资源标记。读取失败保留已有列表，不能把部分分页当完整成功。Worker 详情包含兼容配置、普通 `plain_text` 变量和已识别资源 ID；Secret、JSON 与未知绑定只返回名称/类型及敏感标记。配置指纹排除 Secret/JSON 原值，供接管时检测远端变化。单文件新建限 16 MiB UTF-8 JavaScript，实际部署还受 Cloudflare 套餐限制。普通变量与 Secret 随代码一次上传；创建前核对同名应用，创建后回读列表、设置和代码摘要，成功结果包含 `sourceVerified: true`。写入结果不确定时保留本机待核验记录并阻止重复部署。含 Secret 且未收到上传成功响应的任务不能仅靠回读自动确认，须明确接受当前远端配置并接管。此接口不支持覆盖已有 Worker。

域名返回 `id`、`hostname`、`service`、`environment`、`zone_id`、`zone_name`、可选 `cert_id`、`enabled`、`previews_enabled` 和 `fingerprint`。写入只允许已管理且部署核验完成的 Worker；域名操作使用应用有效 Token，不读取 DNS 单独 Token。新绑定拒绝占用域名和已有 DNS 记录；解除不删除 Worker、数据资源或关联证书。成功结果 `verified: true` 仅证明远端关联符合操作目标，不能等同公网访问或证书签发成功。未知结果返回 `partial` 与 `verifyRequired: true`，`record.domainIntent` 持久保存并阻止重放；刷新或明确接受当前状态后才解除限制。

`WorkerBundle` 格式为 `{ "mainModule": "src/main.mjs", "modules": [{ "name": "src/main.mjs", "type": "esm", "content": "ZXhwb3J0IGRlZmF1bHQge30=" }] }`。`content` 是文件原始字节的标准 base64，空文件用空字符串；类型支持 `esm`、`commonjs`、`wasm`、`text`、`data`，代码/文本需为 UTF-8，入口必须为非空 `esm`。最多 128 个文件，总原始字节不超过 16 MiB；名称需为相对路径，禁止重复、越界和文件/目录冲突。ZIP 预览保留包内路径，按扩展名推测类型和入口；未知类型为空，需要提交前选择，不运行编译或依赖安装。产物摘要覆盖入口及每个模块的路径、类型与内容，不受文件顺序影响。

更新数组中的设置项为 `{ "name": "MODE", "action": "set", "type": "plain_text", "value": "production" }`，类型支持 `plain_text`/`secret_text`/`json`，文本允许空字符串；JSON 的 value 是有效 JSON 原始文本字符串，最多16 KiB，数值精度不经浮点转换。删除项为 `{ "name": "OLD_KEY", "action": "delete" }`，不能再携带类型或值。未列出的绑定按名称继承，资源和未知类型不能由变量接口替换或删除。已有 JSON 仅允许字段完整的已知绑定明确替换或删除，扩展 JSON 只读，不允许隐式转为文本；公开绑定原值隐藏，通过 `variableEditable` 表示编辑能力。JSON 变更纳入指纹，Secret-only原值变化不影响公开指纹。省略 `source` 和 `bundle` 保留当前产物；仅传 `source` 替换入口代码并保留辅助文件；传 `bundle` 替换完整产物，可改变入口并新增或移除模块。代码与配置一次上传，默认保留兼容配置和静态资源。编辑指纹覆盖完整设置摘要、所有模块和部署身份，与只读详情指纹不同。

`compatibility` 为可选 `{ "date": "2024-02-29", "flags": ["nodejs_compat"] }`；省略或 null 保留当前兼容配置，传入对象则显式设置日期及完整标记集合，flags 为空、null 或省略表示清空标记。日期必须为有效 `20xx-MM-DD`，标记最多 32 项、不能重复，且每项为 1 至 64 位字母、数字或下划线。允许仅修改兼容配置；其他配置保持当前值。仍要求当前上传版本 100% 部署，写前保存快照和意图，成功需核对配置摘要。

`scriptSettings` 可选，支持 `logpush` 布尔值、`tags` 字符串数组、`tailConsumers` 和 `streamingTailConsumers` 对象数组，以及 `observability`。省略或将整个 `scriptSettings` 设为 null 保留当前值；`tags: []`、`tailConsumers: []` 和 `streamingTailConsumers: []` 明确清空。`observability: null` 为明确重置，不表示保留。标签最多 10 项，面板单项限制 100 个 UTF-8 字节，不接受空白或重复项。Tail Consumer 每项含必需 `service` 和可选 `environment`、`namespace`，最多 100 项；现有项含未知字段时拒绝替换，未编辑时原样保留。

`streamingTailConsumers` 每项仅含 `service`，不接受普通 Tail 的 `environment`、`namespace`；名称须匹配 `[A-Za-z0-9_][A-Za-z0-9_-]{0,62}`，最多 100 项，不能重复。当前远端含未知字段时拒绝明确替换，但未修改的原配置完整保留。经典更新随脚本配置保留，固定版本更新只通过独立 `script-settings` PATCH 写入，不进入 JSON 版本上传；终态按完整设置摘要核验，未知响应仅只读恢复。涉及该配置的更新与保存使用 Config50 / Worker27，写快照及意图前执行格式保护，旧格式仍可读取；更新备份与回退保留格式及提交阶段证据，不重放云写入。

`observability` 支持以下字段，输入采用 camelCase，递归按字段合并，省略保留原值：

| 对象 | 支持字段 |
| --- | --- |
| 根对象 | `enabled`、`headSamplingRate`、`redactQueryString` |
| `agents` | `enabled`、`headSamplingRate`、`persist` |
| `issues` | `enabled` |
| `logs` | `enabled`、`invocationLogs`、`headSamplingRate`、`persist`、`destinations` |
| `traces` | `enabled`、`headSamplingRate`、`persist`、`destinations`、`propagationPolicy` |

开关必须为布尔值；所有 `headSamplingRate` 支持 0 到 1 或 null；`propagationPolicy` 支持 `authenticated`、`accept` 或 null。`destinations` 为字符串数组，可明确传 `[]` 清空，不允许 null、空白项或换行。根对象和四个子对象可明确传 null；null 与省略、false、0 不同，不能用默认值替代。空设置对象、未知字段和其他不支持的 null 拒绝。新建或从 null 设置根对象须提供 `enabled`；新建或从 null 设置 logs 须提供 `enabled` 与 `invocationLogs`，已有完整配置允许仅修改部分字段。

远端 Observability 含未知字段时整个对象只读，明确修改或重置拒绝；无关更新保留完整原配置。经典更新合并设置，固定版本更新使用独立 `script-settings` PATCH，不进入 JSON 版本上传；完成以完整配置回读为准，null被云端改成默认值或省略时不直接确认成功。扩展/可空配置在写快照及意图前使用 Config51 / Worker28，配置恢复拒绝新记录搭配旧配置；更新备份/回退保留意图和阶段证据，未知结果只读核验，不重放写入。可以仅修改脚本设置，strict inherit、active/latest 守卫及不透明 Secret 的回执限制保持不变。

读取 `worker.scriptSettings` 返回 `logpush`、`tags`、`tail_consumers`、`streaming_tail_consumers`、`observability` 的安全投影，保留 Cloudflare 字段命名（`head_sampling_rate`、`redact_query_string`、`invocation_logs`、`propagation_policy`）及省略/null/值状态；`tailConsumersEditable`、`streamingTailConsumersEditable` 和 `observabilityEditable` 分别表示可安全替换。未知字段和绑定 Secret 原值不进入投影。历史草稿可明确载入全部已支持 Observability 字段，未知对象不部分重放。设置核验按集合处理标签及两类 Tail Consumer，同时兼容旧待核验摘要。

新建的 `bindings` 也支持 `{ "name": "DB", "type": "d1", "resource": "数据库 UUID" }`、`kv_namespace` 的 namespace ID、`r2_bucket` 的 bucket 名称及可选 `jurisdiction`，不得同时携带变量值。更新通过独立 `resources` 数组表达意图：添加/更换为 `{ "name": "DB", "type": "d1", "action": "set", "resource": "数据库 UUID" }`，解除为 `{ "name": "DB", "type": "d1", "action": "delete" }`，解除时不得携带 resource 或 jurisdiction。类型必须与已有绑定相同，名称不能与本次变量操作重复，不能覆盖其他类型或带未知扩展设置的绑定。新建时绑定总数、更新时变更总数均最多 100。

新建 `bindings` 可传 `{ "name": "API", "type": "service", "service": "internal-api", "entrypoint": "Api" }`，不得携带 value/resource/jurisdiction。`entrypoint` 可省略或为空，使用默认入口。更新通过 `services` 传 `{ "name": "API", "action": "set", "service": "internal-api", "entrypoint": "Api" }`，解除为 `{ "name": "API", "action": "delete" }`，解除项不得携带目标或入口。名称须为1至64位字母、数字或下划线，不能以数字开头；入口使用相同规则。变量、资源、服务及 Assets 名称不可重复，更新变更合计最多100项。

服务目标在当前账号的完整 Workers 列表中验证，仅读取元数据；解除不删除目标。旧式非空 environment、未知扩展或其他类型拒绝改写，未提交时按 strict inherit 原样保留。`worker.bindings` 返回 service、可选 entrypoint 和 serviceEditable，不返回扩展字段。服务变化纳入创建幂等身份、写前意图和设置摘要；首次写入至少 config32 / Worker13，旧格式备份携带新记录拒绝，未知结果只读核验不重放。目标无效或无法安全编辑为 `422 worker_service_invalid`（任务内失败归应用日志）。Pages 使用下文的独立环境配置接口；Wrangler 服务默认值通过源码构建接口识别，由前端明确选择后转换为原部署参数。

Durable Objects 新建绑定使用 `{ "name": "ROOM", "type": "durable_object_namespace", "namespaceId": "32位ID", "className": "ChatRoom", "scriptName": "rooms" }`；更新使用 `durableObjects` 数组，设置项为上述字段去掉 type 并增加 `action: "set"`，解除仅 `{ "name": "ROOM", "action": "delete" }`。scriptName 省略表示当前 Worker。后端完整核对账号命名空间的 ID、class 和 script，不根据类名创建或猜测新命名空间。云端上传仅 class_name/script_name，namespace_id 为回读核验字段。详情绑定返回 namespaceId、className、scriptName 和 durableObjectEditable；未知字段或非空旧环境只读继承。首次保存使用 config34 / Worker15，update.durableObjects 保存非敏感引用，旧格式备份携带新记录拒绝。无效引用为 `422 worker_durable_object_invalid`，任务失败归应用日志。历史载入只生成引用草稿，不迁移或恢复 DO 数据；未修改的 Secret 与扩展继续 strict inherit，active/latest 守卫不变。

`className` 使用独立规则 `[A-Za-z_$][A-Za-z0-9_$]{0,127}`，完整匹配且不接受尾随换行；`name` 仍使用最多64字符的绑定变量名规则，不扩展为DO类名规则。此修正不新增字段或改变config34 / Worker15格式。

新建 Worker 可附加 `durableObjectClasses: [{ "name": "ROOM", "className": "ChatRoom" }]`，表示新 SQLite 类和本机绑定；不附带 namespaceId/scriptName/storage/migrations，不作为已有命名空间引用。代码需导出对应类；支持 source 或 bundle，以及原有 bindings、Assets 和可信构建来源。全部绑定（含 Assets）合计最多100项；绑定与类名各自不能重复，绑定不可与其他配置冲突。无效输入在创建任务前返回400。已有 Worker 的更新使用同名参数，见下文。

任务参数包含完整类名和绑定名，幂等键对应的类或绑定改变返回409。写前持久化 config35 / Worker16 的 `intent.durableObjectClasses`，通过单次带 `If-None-Match: *` 的脚本上传提交 `metadata.exports`（type为durable-object、storage为sqlite），不使用versions upload或旧migrations。先完整读取命名空间并拒绝仍属于新Worker名称的旧命名空间；写后核对官方九数组回执、created精确匹配且无迁移/删除、代码与本机绑定、ID/class/script及use_sqlite。

成功结果增加 `durableObjectsVerified: true`、`durableObjectClasses` 和 `exportsReconciliation`，有界去敏回执也保存于意图；warnings突出提醒，info进入低优先级提醒，完整结果在应用日志。缺少/异常回执、响应丢失或回读失败返回partial/verifyRequired并阻止重放；刷新仅验证当前最终状态，不补造原回执。新格式备份不能携带旧config版本。此创建接口不用于已有Worker的类新增、迁移/重命名/转移/删除及DO数据恢复，原严格继承、active/latest守卫和Worker删除保护不变。

已有 Worker 的 `/edit` 返回安全的 `liveExports` 映射：`{ "Room": { "type": "durable-object", "storage": "sqlite", "state": "created" }, "default": { "type": "worker", "cache": { "enabled": false } } }`。DO 的 state 可省略，storage 支持 sqlite 或已有 legacy-kv；Worker 入口只可带 cache.enabled。最多100条，名称沿用128位ASCII标识符规则。容器、tombstone、transfer及未知字段拒绝编辑，不能从GET重放write-only目标。

`/update` 不接受 exports 修改参数，保留本次读取的完整声明，使用原单次脚本上传和strict inherit。每个live DO类写前必须找到唯一的已有命名空间且存储相符，config36 / Worker17 的 `update.liveExports` 保存声明、原 namespaceId/className/storage 和去敏回执，不包含源码或Secret。成功结果增加 `liveExportsPreserved: true`、`liveExports`、`liveNamespaces`、`exportsReconciliation`；created/updated/deleted/renamed/transferred/transfer_pending/removable_entries 必须全空，九数组必须存在。完整源码/设置摘要及原命名空间ID和存储联合核验，不能隐式接管或新建类。异常返回partial并只读恢复；可读状态完全一致时允许核验恢复，但原缺失回执保持缺失，不可读Secret/Assets接受保护不放宽。新格式记录拒绝混入config35及更早备份。

`/update` 可通过 `durableObjectClasses: [{ "name": "NEW_ROOM", "className": "NewRoom" }]` 明确新增 SQLite 类及本机绑定，也可只提交该参数和原确认名称、revision、fingerprint。绑定不得与本次变量/资源/服务/DO/Assets操作同名，不能覆盖任何原绑定；类名不能与原导出或本机绑定的类重复。合并声明与最终绑定各最多100项。写前完整检查原类 ID/存储及新类在当前 Worker 下不存在，Assets上传后重复此检查。

新增使用 config37 / Worker18 的 `update.liveExports.addedClasses` 保存新类，`exports` 为完整合并声明，`namespaces` 仅记录原类身份；成功及partial日志增加 `durableObjectClasses`。回执 created 精确匹配新增类，updated/deleted/renamed/transferred/transfer_pending/removable_entries 全空且九数组完整。回读完整代码/设置和新 SQLite 类、绑定namespaceId及原ID/存储，只有指定新绑定的namespace_id和本机script_name别名作局部规范化，不放宽共享摘要。响应未知只读恢复，不补造回执、不放宽Secret/Assets接受保护。旧config36或Worker17携带新增意图拒绝；不执行破坏性生命周期或DO数据恢复。

详情绑定新增 `jurisdiction` 和 `resourceEditable`；可编辑资源仍需通过资源接口选择，并在提交前重新验证元数据。D1 `database_id` 与旧 `id` 兼容核验，R2 默认区域与显式受限区域分别核对。提交只改变 Worker 绑定，不创建/删除资源或操作数据；未知结果沿用只读核验。现有未修改绑定按名称继承，不要求额外资源读取权限。

默认编辑和更新要求最近上传版本正以 100% 流量部署；可明确选择下述固定部署版本模式，不依赖未部署的较新版本。分流或不支持的代码/设置仍返回冲突或不可编辑错误。更新前持久化 `record.update`，包含修改前云端版本引用、预期摘要及是否收到上传成功响应；不保存代码或 Secret。成功需确认新线上版本、代码及设置，返回 `sourceVerified`、`settingsVerified` 和 `versionId`。失败后的刷新只读核验；未知结果禁止重放，涉及不可读绑定且未收到成功响应时须明确接受当前配置。前置检查不是 Cloudflare 原子条件写入，不保证排除其他控制台在提交瞬间的并发修改。

固定模式先调用 `edit?mode=version`，更新时提交该响应的完整 UUID `baseVersionId`、`fingerprint` 和 `revision`；不接受 latest、前缀或其他版本代替。`sourceMaps` 为 `{name,type:"sourcemap",content}` 数组，content 使用 Base64；省略或 null 保留当前映射，`[]` 明确移除全部映射，非空数组完整替换。修改代码且已有映射时必须提供该字段，不能隐式保留；仅提供映射也可更新，无需重发 source/bundle。映射必须是 UTF-8 JSON 对象，路径不得与模块重复或发生文件/目录冲突，模块与映射共享128个文件和16 MiB限制。

固定更新使用指定版本继承的JSON上传与分阶段独立 `script-settings` 写入。持久意图使用Config49 / Worker26，在 `record.update.version` 保存指定基线、明确上传ID/版本号/时间、产物/运行设置/独立设置摘要及设置提交阶段，不保存源码、Secret或设置patch原值。必须精确回读指定上传版本及单版本100%部署，必要设置核验通过才ready；未知上传或设置结果只读恢复，刷新不重放任何云写入。Assets配置回读接受默认根路径 `/`；非根 `base_path`、未知配置字段或支持字段漂移保留为待核验，不继续独立设置写入或误报成功。已有Assets而未提供完整替换产物时写前拒绝，尚不承诺旧Assets无损保留、完整非版本化设置或域名路由组合恢复。

固定版本更新前保存 `schema: 4` / `purpose: version` 本地快照；明确下载的ZIP包含 `sourcemaps/`、`version-metadata.json`、`script-settings.json` 和相应manifest字段，普通历史JSON不返回完整私有基线。旧schema1-3仍可读取。前端载入schema4历史草稿时，在主动固定模式下同时载入其映射；不会自动部署或恢复未知Secret、资产文件和域名路由。

手动组合快照使用 `schema: 5` / `purpose: configuration`，首次保存前升级 Config52。仅允许已接管、ready 且无待核验操作的 Worker；两次完整读取必须一致，保存前再次核对账号、有效 Token 和管理记录 revision，不使用旧缓存作为保存基线。ES Module 保存单版本100%部署的固定内容、源码映射及独立脚本设置，较新的未部署版本不代替线上版本；经典 Service Worker 保留其真实脚本格式。两次核对不构成云端原子锁，读取失败、漂移、格式保护或存储失败不产生有效历史条目，不写云端。

条目额外包含 `domainCount`、`routeCount`、`cronCount`（零值可省略），普通详情的 `configuration` 包含 `workerFingerprint`、`contentFingerprint`、`routing` 和 `crons`。routing 绑定固定账号/Worker，包含域名、带区域身份的路由、workers.dev、opaque `sourceFingerprint` 及本地可重算 `digest`；Cron 包含安全 `items`、`editable`、opaque `sourceFingerprint` 和本地 `digest`。未知字段参与源摘要但不返回、不重放，未知Cron或旧路由保持只读；这些摘要不能互相替代。ZIP另含 `routing.json`、`cron-state.json`，固定Module仍含源码映射和私有基线。组合快照复用原历史目录及合计最近10份保留，与配置ZIP备份独立；更新备份只保护小索引，不复制大payload。当前可保存、查看、下载、对比及使用既有代码草稿入口，不自动恢复Cron或域名路由，完整组合恢复尚未开放。

`preview` 仅接受 schema5 组合快照，返回 `accountId`、`name`、`snapshotId`、管理记录 `revision`、当前组合 `fingerprint`、`checkedAt`、`changes` 和 `issues`。changes 包含 `section`、`key`、`action`（same/change/add/remove）、安全 `current` / `snapshot` 摘要及 `readOnly`，不会返回源码、普通变量值、Secret 或未知配置原值。代码与源码映射使用独立摘要；Secret 类型相同不代表值相同，未知绑定、嵌套脚本配置、Cron 与旧规则保持只读。

预览独立读取两次当前组合状态并核对账号、有效 Token 和管理记录；读取中漂移、身份或凭据变化不返回有效预览。历史区域、路由占用及缺失域名的账号绑定和 DNS 冲突额外只读核对，失败在安全 issues 中标明；同名 Worker 重建、管理记录漂移、静态资产文件缺失也会提示。预览不包含 `canRestore`，不是写入授权，不承诺所有资源权限已核验；返回禁止浏览器缓存，不保存完整结果到日志。后续实际恢复仍需新的读写核验与确认流程。

代码/变量/资源绑定更新还会先独立保存完整模块和可回读配置快照，保存失败不写远端。`history` 列表按新到旧返回，`id` 等于关联更新任务 ID；条目包含 `accountId`、`name`、`createdAt`、`versionId`、`deploymentId`、`fingerprint`、`bundleSha256`、`settingsSha256`、`moduleCount`、`hasAssets`、存储 JSON 的 `size` 和 `sha256`。该 SHA256 校验本机原始快照 JSON，不是导出 ZIP 的摘要。历史记录表示修改前状态，不等同任务成功。更新成功结果新增 `snapshotId`。

历史详情含源码和普通/JSON 等可回读配置，仅 `secret_text`/`secret_key` 绑定移除原值；不得放入任务/SSE或浏览器持久缓存。ZIP 含模块类型/入口清单和配置，不包含 Secret 原值、静态资产文件或资源数据；删除快照另外包含关联预览。删除条目 `purpose: delete`、versionId/deploymentId 为空，document schema 2，`scriptType: modules/service_worker` 明确保留原脚本格式，不转换原始 Service Worker。快照独立于配置 ZIP 备份，按固定账号身份和 Worker 名称合并保留最近 10 份。恢复 ES Module 历史代码使用现有 `/edit` + `/update`：重新取得当前 revision/fingerprint，将历史 bundle 作为草稿并明确确认。默认不恢复配置；用户可选择同时载入历史普通变量、服务绑定、兼容配置及支持的脚本设置，按名称生成普通变量与服务绑定的新增、替换和删除项，类型冲突保留当前值并提示。Secret、资源绑定、JSON、未支持的非版本化设置及域名路由不自动修改。文件损坏返回 `422 worker_history`，已轮换快照返回 `404 not_found`。

云端原生回滚使用 `POST /accounts/{account_id}/workers/scripts/{name}/deployments`，单目标版本、100% 流量及 `strategy: percentage`。成功结果含 `deploymentVerified: true`、`versionId`、`deploymentId`；未知结果为 `partial` / `verifyRequired: true`，`record.rollback.status: unknown`。明确拒绝为 `rejected`；代码 10220 单独返回 `requiresSecretsConfirmation: true`，不回显上游错误文本。刷新只按固定 Worker Tag、新部署 ID 和目标 100% 流量核验，接收过部署 ID 时必须匹配该 ID；不同身份同名应用不自动认领。回滚意图需要 config schema 24 / Worker record 10，ZIP 恢复不重放写云端。任务为 `apps.worker.deployments.*`，归应用日志。回滚不恢复资源数据、域名路由或非版本化设置；当前部署不同于最新上传版本时，默认 `/edit` 保持拒绝有损继承，需主动使用 `mode=version`。

路由缓存返回所选区域全部路由，每条包含 `id`、`pattern`、`script`、`fingerprint`、`editable`；其他 Worker、空 script 排除规则及未知扩展设置不可修改。Route API 使用区域级 Workers Routes 权限，区域归属校验需 Zone Read；不会写 DNS。workers.dev 的 `dev` 返回 `enabled`、`previews_enabled`、`fingerprint` 和可选 `hostname`/`addressError`，只需 Workers Scripts 权限；账号地址不可读不会将访问状态误报为关闭。设置开关不代表 Worker 的总启停。

路由或访问设置变更持久化 `record.accessIntent`（scope、action、目标及 taskId），只有相同 scope 的完整回读可解除待核验状态。未处理前阻止其他写入和解除管理；未知响应不重放。新建核对完整列表指纹，修改/删除核对目标路由的身份与指纹。其他控制台并发写入仍不受本机锁控制。

| 接口 | 行为 |
| --- | --- |
| `GET /api/apps/accounts/{id}/workers/{name}/deletion` | 删除缓存，含可选 `preview`、`record`、`outcome`（present/absent/replaced）、`checkedAt`、`cacheMiss`、`stale` |
| `POST /api/apps/accounts/{id}/workers/{name}/deletion/refresh` | `{ "automatic": false, "detachAssociations": true }`；只读预览与核验，返回 `202 Task`；完整列表确认 Worker 不存在且计划步骤已核验才清理本机记录。已有计划使用其原范围 |
| `POST /api/apps/accounts/{id}/workers/{name}/deletion/delete` | `confirmName`、当前记录 `revision`、删除预览 `fingerprint`、可选 `detachAssociations`；先保存快照与意图，再按明确范围解除域名/路由并执行 `force=false` 删除，返回 `202 Task`。省略解除范围保留旧 API 行为 |
| `POST /api/apps/accounts/{id}/workers/{name}/deletion/continue` | 同上名称/revision/最新预览 fingerprint；只执行原计划内确定未提交的步骤，复用原 snapshotId。存在已提交未知步骤或漂移时拒绝，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers/{name}/deletion/acknowledge` | 同上三个字段；接受当前状态并放弃剩余步骤，不重发删除、不恢复已解除关联，返回 `202 Task`。Worker 已不存在可用 intent fingerprint；未确认关联保留并返回 associationsUnverified |

删除 `preview` 包含 `name`、`tag`、`etag`、`modifiedAt`、`hasAssets`、`fingerprint`、`domains`、`routes`、`namespaces`、`preserved`、可选 `dev` 和 `blockers`，新增 `cleanup`、`identityFingerprint`、带明确 `zoneId` 的 `detachRoutes`。只有已管理、核验完成且没有其他未决操作的 Worker 可提交。关闭解除范围时关联域名/路由阻止删除；依赖、自有 Durable Object、多环境、未支持的绑定或未完整读取的保护范围始终阻止提交。KV/D1/R2 保留；保存源码及去敏设置快照失败不写云端。

`record.deleteIntent.plan` 保存 detach、snapshotId、Worker/凭据摘要、stage（ready/submitted）与最多 100 个具体步骤，每步为 ready/submitted/verified；写前核对并持久化状态，域名→路由→Worker，明确拒绝可确认继续，未知结果不重放。部分完成返回 `partial`、`verifyRequired: true`、snapshotId、关联进度；其他修改和解除本机管理被锁定。只读核验不会按名称删除新建的同名 Worker。成功删除并完整列表核验返回 `deleted: true`、`verified: true`、snapshotId；刷新/接受返回 `remoteChanged: false`，其中 `deleted: true` 仅表示远端不存在且本机记录已清理。接受未确认关联返回 `associationsUnverified: true`，不声称关联清理成功。

全局配置任务为 `cloudflare.api-token.*`，归授权日志；应用配置、绑定和刷新为 `apps.*`，归应用日志。路由任务为 `apps.worker.routes.*`，访问开关为 `apps.worker.dev.*`，删除为 `apps.worker.delete`，预览/继续/接受为 `apps.worker.deletion.*`。任务结果不含 Token、源码、完整产物或 Secret 原值。清除操作不撤销 Cloudflare Token。新凭据纳入 ZIP 配置备份；单文件创建或接管 Worker 记录时本地配置至少为 schema 4，域名变更至少为 schema 5，多模块创建或 Worker 更新至少为 schema 7 / record 4。资源绑定至少为 schema 8 / record 5，路由/访问开关至少为 schema 9 / record 6，旧远端删除至少为 schema 10 / record 7；删除快照及分步计划至少为 config schema 23 / Worker record 9，兼容读取旧记录。配置 ZIP 保存计划而不包含完整快照文件，恢复只改变本地状态，不重放写云端。资源新建、独立删除及 KV/D1/R2 内容管理见对应章节，配置备份不包含资源数据。

### Worker Cron 触发器

使用当前账号 Workers 有效 Token，兼容经典脚本和 ES Module Worker；所有接口需登录，POST 需同源和 CSRF。`202` 返回任务，建议变更请求携带 `Idempotency-Key`。Cron 与代码/部署版本分开，不因代码更新或回滚自动写入。

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/apps/accounts/{id}/workers/{name}/crons` | 只读本机缓存，返回 `items`（cron、可选 created_on/modified_on、editable）、整体 `fingerprint`、本机 `record`、`checkedAt`、`cacheMiss`、`stale`、`editable`；不调用 Cloudflare，不返回 Token |
| `POST /api/apps/accounts/{id}/workers/{name}/crons/refresh` | `{ "automatic": false }`；只读刷新并核验未决意图，返回 `202 Task`，kind 为 `apps.worker.crons.refresh`，不重发 PUT |
| `POST /api/apps/accounts/{id}/workers/{name}/crons/configure` | `confirmName`、当前记录 `revision`、最新 Cron `fingerprint`、必填 `crons` 字符串数组；完整名称、代码身份和远端指纹一致后保存快照与意图，按整套列表写入并回读；返回 `202 Task` |
| `POST /api/apps/accounts/{id}/workers/{name}/crons/acknowledge` | `confirmName`、当前记录 `revision`、最新 Cron `fingerprint`；读取并明确接受当前状态，仅结束本机未决意图，不写入远端，不证明原修改成功；返回 `202 Task` |

`crons: []`明确清空，缺失/null拒绝；最多1000项，单项最多128字符，五字段、ASCII字符范围、规范化空白/大写与排序后不得重复。语义和套餐配额由Cloudflare验证，不运行本机Cron引擎。配置使用UTC，传播最多可能需要15分钟。

成功缓存五分钟，手动十五秒内复用；待核验意图不复用缓存，失败保留原结果，账号/有效凭据变化使缓存失效。读取包含未知远端字段时 `editable: false`，禁止整套覆盖且不能据此自动证明待核验PUT成功。

写前保存 `purpose: "cron"`、`hasCronSnapshot: true`、schema3历史，经典/Module保留真实scriptType，versionId/deploymentId为空；ZIP的 `crons.json` 为 `{ "triggers": { "crons": [...] } }`。与普通修改/删除合计保留十份，旧用途校验不放宽，历史读取不自动配置云端。

意图为 `record.cronIntent: { fingerprint, taskId, createdAt }`，使用config47 / Worker25；未知结果返回partial及 `verifyRequired`，保护编辑、域名/访问、回滚、删除、接管和解除管理。刷新只读，远端可安全编辑且指纹匹配时结束意图；明确接受不会重放PUT。备份恢复保存意图而不执行云端操作。任务阶段为 `reading_worker_crons`、`checking_worker_crons`、`writing_worker_crons`、`verifying_worker_crons`、`acknowledging_worker_crons`；结果在应用日志。

输入无效为 `422 worker_cron_invalid`，未知扩展为 `409 worker_cron_read_only`，未决操作为 `409 worker_cron_pending`；名称/revision/fingerprint基础缺失为400，漂移与账号/版本冲突沿用现有409错误。

### Cloudflare Queues

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/apps/accounts/{id}/queues` | `provider=workers`（默认）或 `pages`；返回 `{ items, checkedAt }`，完整读取账号队列，最多 100 页/10,000 项 |
| `GET /api/apps/accounts/{id}/queues/{queueId}` | 同上 provider；返回单队列 `{ items: [queue], checkedAt }`，Queue ID 为官方32位标识符 |
| `GET /api/apps/accounts/{id}/queues/operations` | 返回 `{ schema, profileId, accountId, items, owned }`，每账号最多32条持久操作与512条创建归属 |
| `POST /api/apps/accounts/{id}/queues` | `{ provider, name, confirmName, jurisdiction, settings }`；新建队列，返回 `202 Task`，kind 为 `apps.queues.create` |
| `POST /api/apps/accounts/{id}/queues/{queueId}/update` | `{ provider, confirmName, fingerprint, settings, confirmRetentionLoss }`；局部调整设置，返回 `202 Task`，kind 为 `apps.queues.update` |
| `GET /api/apps/accounts/{id}/queues/{queueId}/delete-preview` | 同上 provider；返回 `{ queue, references, blockers, scanComplete, fingerprint, checkedAt }` |
| `POST /api/apps/accounts/{id}/queues/{queueId}/delete` | `{ provider, confirmName, fingerprint, confirmDataLoss: true }`；重新核对预览后删除，返回 `202 Task`，kind 为 `apps.queues.delete` |
| `POST /api/apps/accounts/{id}/queues/operations/resolve` | `{ intentId, confirmName, candidateId?, abandon? }`；仅查询或明确接受同名候选/放弃本地核验，返回 `202 Task`，kind 为 `apps.queues.resolve` |
| `GET /api/apps/accounts/{id}/queues/consumer-targets` | provider 及 `type=worker` 或 `http_pull`；返回 `{ workers, queues }`，读取同账号队列和可选已部署 Worker，不调用 Worker |
| `GET /api/apps/accounts/{id}/queues/{queueId}/consumers` | provider；返回 `{ queue, items, checkedAt }`，完整独立消费者列表 |
| `GET /api/apps/accounts/{id}/queues/{queueId}/consumers/{consumerId}` | provider；同上返回单消费者，包含 `fingerprint`、`editable` 和已知配置 |
| `POST /api/apps/accounts/{id}/queues/{queueId}/consumers` | QueueConsumerRequest；创建，返回 `202 Task`，kind 为 `apps.queues.consumer.create` |
| `POST /api/apps/accounts/{id}/queues/{queueId}/consumers/{consumerId}/update` | QueueConsumerRequest 及消费者 fingerprint；完整替换，kind 为 `apps.queues.consumer.update` |
| `POST /api/apps/accounts/{id}/queues/{queueId}/consumers/{consumerId}/delete` | provider、confirmName、queueFingerprint、fingerprint、confirmImpact:true；不带 configuration/deadLetterId，kind 为 `apps.queues.consumer.delete` |

`queue` 保留 `queue_id`、`queue_name`、区域、创建/修改时间、已知投递 `settings`、`producers`/`consumers` 及可选总数。消费者仅返回已知的身份、类型、目标、死信队列和设置，不转发未知扩展字段。缺失总数不是零，详情关联可能部分返回；列表中缺失/重复身份、错误分页或未读完整均失败。

需要登录；复用所选平台的有效 Token 并核实响应时账号/凭据身份未变，需要 Queues 读取权限，写入另需 Queues Edit。GET 不创建任务、不读取或消费消息、不改变 Token。写接口复用 CSRF/Origin/幂等任务，结果 JSON 归应用日志。

`settings` 支持 `delivery_delay`（0至86400）、`message_retention_period`（60至1209600）及更新时的 `delivery_paused`，零值和 false 保留；新建不能发送暂停字段。`jurisdiction` 支持空值、`eu`、`us`、`fedramp`。更新仅写 settings 并合并保留当前已支持值；未知扩展或漂移拒绝，缩短/原值未知的保留时间必须 `confirmRetentionLoss: true`。不改名、不变更区域。`queue` 增加 `fingerprint` 和 `settingsEditable`。

删除仅适用于面板确证创建且ID/名称/区域/创建时间未变的队列，关联数量明确为零、引用扫描完整且没有阻断、预览指纹匹配、完整名称与消息损失确认均满足。扫描需要 Workers/Pages 全范围读取和 Queues 权限；未决应用、历史 Functions 不可完整回读或死信引用均阻断，不自动解绑或清空。每次云写入前落盘独立记录并升级 config39，未知结果保持 pending，不重放；创建无ID时仅返回同名 `candidates`，接受后不授予删除权。成功核验返回 `queueVerified`/`queueDeleted` 及 `verifyRequired: false`，未知返回 `intentId`/`verifyRequired: true`。记录纳入配置备份和面板更新保护，恢复拒绝旧schema及账号不匹配。

QueueConsumerRequest 包含 `provider`、`confirmName`、`queueFingerprint`、`confirmImpact:true`、`configuration`、可选 `deadLetterId` 和 `confirmMessageLoss`；更新还需 `fingerprint`。configuration 使用官方 `type`、`script_name`、`dead_letter_queue`（名称）及完整 `settings`。Worker 并发字段缺失使用默认，显式 null 为自动，数值为固定上限；HTTP 不接受 Worker 专用设置。范围见使用说明。死信名称与 ID 必须配套，同账号且非自身；无死信、更换死信或减少重试须确认消息损失，未知配置不编辑。消费者原始响应规范化后的完整摘要防止扩展字段被意外覆盖。

首次消费者写入升级 config40，queue-operations schema2 保存 consumer_create/update/delete 的独立意图，不授队列归属。消费者成功返回 `consumerVerified`/`consumerDeleted`，未知沿用 `intentId`/`verifyRequired`；未取得创建 ID 时只读 resolve 返回 `consumerCandidates`，明确 candidateId 接受后仍不重放。未决死信引用阻断相关队列写入和删除。解除只删除消费者关联，不删除 Worker、队列或消息；不调用 pull/ack/purge。PUT 无原子条件更新保证，需停止其他并行配置修改。

Worker 新建的 `bindings` 支持 `{ "name": "JOBS", "type": "queue", "queueName": "jobs", "queueId": "32位队列ID", "deliveryDelay": 60 }`，不得携带普通变量值、资源、服务或 DO 字段。Worker 更新通过 `queues` 数组添加或修改：`{ "name": "JOBS", "action": "set", "queueName": "jobs", "queueId": "32位队列ID", "deliveryDelay": 60 }`；解除只提交 `{ "name": "JOBS", "action": "delete" }`。`deliveryDelay` 可选，支持0至86400整数，省略使用队列默认值，显式0保留；null、字符串、小数、越界、非queue或解除携带延迟均拒绝。各类绑定名称不能重复，更新变更合计最多100项，未提交的绑定严格继承。`worker.bindings` 返回安全的 `queueName`、可选 `deliveryDelay` 和 `queueEditable`，其他扩展字段保持只读。

上传前按所选 ID 核实当前账号及队列名称，云端使用官方 `queue_name` 及可选JSON数字 `delivery_delay`，不发送本机核验 ID。绑定随 Worker 部署生效，不修改队列settings、不删除队列或消息。需要当前 Workers 有效 Token 的 Workers 编辑及 Queues 读取权限；队列改名、身份不符或扩展绑定修改为 `422 worker_queue_invalid`，任务内失败归应用日志。代码或其他配置更新未修改队列时，不增加队列查询权限要求。

创建幂等身份包含队列名称、ID及可选延迟，省略与0不共用身份；首次保存队列变更或带队列默认值的构建来源升级 config38 / Worker19，新增延迟意图或来源升级 config43 / Worker21。`update.queues` 保存非敏感的明确意图，写前快照、strict inherit 和 active/latest 守卫保持。成功前核对部署、完整设置、队列身份及延迟；未知只读恢复也重新核对 ID，不自动重放。配置备份不包含消息，旧格式备份携带新状态拒绝。

源码构建 `params.queues` 为 `{ name, queueName, deliveryDelay? }` 数组，从所选 Wrangler 环境的 `queues.producers` 中 `binding`/`queue`/可选 `delivery_delay` 识别，命名环境不继承顶层。构建重新读取可信源码配置，覆盖客户端生产者参数；生产者未知字段阻止自动载入。默认值不参与代码摘要、不代表线上绑定；前端明确勾选后转换为上述 Worker 参数，并从当前账号列表取得核验 ID。服务、队列及 Assets 名称冲突拒绝整套载入，不自动创建队列。

`params.queueConsumers` 为 `{ queueName, deadLetterQueue?, settings }` 数组，从所选环境 `queues.consumers` 读取，最多100项且队列名称不重复。支持 `queue`、可选 `type:"worker"`、`dead_letter_queue`、`max_batch_size`、`max_batch_timeout`、`max_retries`、`retry_delay` 和 `max_concurrency`；等待秒数转换为 `max_wait_time_ms`，并发保留缺失、null、整数三态。未知字段、HTTP类型、无效值或自指死信列入 blocked，不静默省略。构建重新读取所选源码环境，以实际识别值覆盖客户端消费者参数；回执保留草稿，不参与代码/Assets摘要，不增加云写。

Worker详情明确载入时复用消费者接口，核实当前账号、已部署 Worker、精确队列和死信名称及ID；已有其他Worker/HTTP消费者、多个消费者或不支持扩展时拒绝覆盖。载入只替换表单，名称、投递影响与必要的消息损失确认仍必需。含非空消费者来源首次保存使用 config41 / Worker20，旧格式备份拒绝，不降级；部署与备份恢复不应用消费者或消费消息。

### Worker 监控

`GET /api/apps/accounts/{id}/workers/{name}/analytics?range=24h`，需要面板登录。`range` 仅接受 `1h`、`24h`、`7d`，默认 `24h`。后端调用固定只读 GraphQL 查询，使用对应 Workers 的有效 Token 和目标账号，需要 `Account Analytics Read`；不接受自定义查询或云端写入参数。

返回 `name`、`range`、`start`、`end`、`bucketSeconds`、`totals`、`series`、`statuses`、`checkedAt`、`cached`。时间为 UTC RFC3339，结束时间截到分钟，范围为 `[start,end)`。三种范围分别按 60/3600/21600 秒分组。`totals` 包含 `requests`、`errors`、`subrequests`、`cpuTimeP50Ms`、`cpuTimeP99Ms`；无数据时为 `null`。`series` 为 `{time,requests,errors}`，仅返回实际存在的分组；`statuses` 为 `{status,requests,errors}`，状态为 Workers 调用状态，不是 HTTP 状态码。

汇总不按时间或调用状态分组，CPU 分位数直接读取云端并从微秒换算为毫秒，不平均分组分位数。查询排除 dispatch namespace。账号不匹配、部分 GraphQL 错误、缺失字段、重复或越界时段和达到行数上限均拒绝返回部分统计。合法空数组与未授权、无账号响应分开处理；采样后的分组不要求与独立汇总精确相等。

内存缓存最多128项、同时两次云端查询，同查询合并；成功和普通失败缓存一分钟，检测到限流后统一退避五分钟。缓存绑定本地账号、云端账号、Worker、范围和有效 Token，换 Token 后失效；查询途中身份变化返回409。失败不返回新的 `checkedAt`，前端保留当前窗口旧数据；响应 `Cache-Control: no-store`。没有自动重试、持久监控缓存或配置格式升级。

GraphQL 数据或权限错误及上游 HTTP 403 返回 `worker_analytics_unavailable`（502，提示核对 `Account Analytics Read`）；本机查询繁忙/退避返回 `worker_analytics_busy`（429）。其他上游 HTTP 鉴权、限流和网络错误沿用标准 Cloudflare API 错误映射。原始上游错误不会回显。没有云端修改任务，也不把监控统计当成资源账单或配额。

### 源码 ZIP 与独立构建

所有接口需要面板登录，POST 需要同源和 CSRF 校验；无需 Cloudflare Token。导入、识别和构建不部署应用、不创建云资源。

| 接口 | 行为 |
| --- | --- |
| `GET /api/apps/source-build/status` | 返回 `ready`、`message`、实际镜像 `image` 和 `wrangler` 版本；只检查本机 Docker 镜像，不自动下载 |
| `POST /api/apps/source-build/import` | 单文件 multipart `file`，源码 ZIP 最多 16 MiB；返回 `sourceId`（ZIP SHA256）、`files`、`bytes`、候选 `roots` 和 `configs` |
| `POST /api/apps/source-build/github` | `repository` 为公开 `owner/repo` 或规范 GitHub HTTPS URL，`ref` 可为分支、Tag、完整 SHA 或空；返回 `202 Task`，支持 `Idempotency-Key` |
| `POST /api/apps/source-build/updates` | `{ origin: { type: "github", repository, ref, commit }, force?: boolean }`，只读检查固定来源的上游；无需构建执行器或 Cloudflare Token，不创建部署任务 |
| `POST /api/apps/source-build/inspect` | `sourceId`、`target`（workers/pages）、`root`、`config`、`environment`；返回建议 `params`、`name`、`environments`、可选实际 `variables`、待核对 `review` 和阻止构建的 `blocked`，不运行源码 |
| `POST /api/apps/source-build/build` | 完整构建参数及可选 `secrets: [{name, value}]`，返回 `202 Task`；支持 `Idempotency-Key`，不会自动重跑重启前任务 |
| `GET /api/apps/source-build/results/{taskId}` | 仅成功且 `artifactReady: true` 的源码构建任务可读取；返回 `receipt` 及 Worker `bundle`、可选 `assets`，或 Pages `artifact`，可附实际 `variables`；重新校验完整产物及变量摘要 |

完整参数包括 `sourceId`、`target`、`root`、`config`、`environment`、显式 `command`、`install`、Worker `entry` 或 Pages `output`、`compatibilityDate`、`compatibilityFlags`。路径相对源码目录，Worker 入口相对配置文件所在目录；构建命令最多 2048 字符，常见凭据明文赋值会被拒绝，应使用独立 `secrets`。Wrangler 配置支持 TOML/JSON/JSONC。

`params.variables` 和回执只接受 `{name,type,valueSha256}`，type为 `plain_text`/`json`，不接受null、未知扩展或原值。`Inspection.variables`、独立 `Result.variables` 为 `{name,type,value}`，字符串值是文本或原始JSON；最多100项、单值16 KiB、总值128 KiB。Wrangler `vars` 字符串为文本，其他JSON值保留类型和大整数精度；命名环境不继承顶层。构建重读可信源码覆盖客户端及执行器变量，结果回读校验变量摘要，变量不改变代码/Assets摘要；任务日志遮罩已知原值，任务和应用来源不保存原值。

Worker `params.cronTriggers` 及回执可为 `{ "crons": ["*/5 * * * *"] }`，对应 Wrangler `triggers.crons`；明确空数组与缺失字段分开，拒绝未知字段、null、未规范化或重复表达式。所选环境未声明triggers则继承顶层，明确声明则整对象覆盖。Build重读可信源码覆盖客户端触发器，不改变代码/Assets产物摘要；Pages拒绝Worker触发器参数。构建结果只预览，代码部署不应用Cron，源码或独立历史草稿在Cron页明确载入后另行确认。保存带触发器来源使用config47 / Worker25，ZIP只保存元数据，恢复不云写。

Worker `params.durableObjects` 及回执为 `[{name,className,scriptName?,environment?}]`，对应 Wrangler `durable_objects.bindings` 的 `name/class_name/script_name/environment`，不接受 `namespace_id`、null 或未知字段。名称、类和脚本沿用现有DO规则，所有来源绑定合计最多100项且不得同名；命名环境不继承顶层DO。Build重读可信源码，覆盖客户端DO参数，不改变代码/Assets摘要。旧式目标environment保留并列入review，不与构建environment混淆；Pages仅提示未自动应用，不增加DO配置写入。

Worker前端默认不勾选DO来源，明确载入后只读当前账号完整命名空间，按脚本和类精确匹配唯一ID；可匹配已明确配置的新本机SQLite类，不自动创建类或迁移。缺失、歧义、只读/未知类型、旧式目标environment或其他绑定冲突均拒绝整套草稿。请求限10秒，账号/名称变化或组件卸载不得载入旧结果；之后仍需原部署确认。非空DO来源首次保存使用config46 / Worker24；空来源兼容旧格式，旧config45或Worker23携带新状态拒绝。ZIP只保存来源元数据，不包含DO数据，恢复不云写；已有strict inherit与缺接受回执时的unknown保护保持。

Worker 前端必须明确勾选才合并变量草稿，Secret、其他绑定、不同类型或未知JSON冲突整套拒绝。Pages配置草稿需匹配部署来源的生产/预览环境、sourceId/target/root/config/命名环境及回执；主动读取结果缓存后另行确认保存，含JSON的来源整体拒绝，不转为文本。保存变量来源或JSON意图升级config45 / Worker23 / Pages20，旧格式携带新状态拒绝；配置ZIP只保留来源摘要，恢复不自动构建或云写。

Worker 和 Pages 参数可增加 `services: [{ name, service, entrypoint? }]`，最多100项；名称、目标及入口规则与服务部署接口相同，名称不能重复或与 Worker Assets 绑定冲突。识别器将 Wrangler `services` 的 `binding` 转为 `name`；命名环境不继承顶层服务，目标环境必须填写完整 Worker 名称。非数组、非法值、旧式 `environment` 或未知字段列入 `blocked`，不丢弃字段后继续构建。Pages 构建重读可信源码中的服务，覆盖客户端服务参数。构建回执保留服务默认值，服务不参与代码/Assets/Pages 产物摘要，也不表示已部署。Worker 前端明确勾选后合并为原新建 `bindings` 或更新 `services`；Pages 部署只保存来源，随后在匹配部署环境的配置页明确载入服务草稿，另行确认保存，不随构建、上传、刷新或备份恢复写云端服务。两者均保留未列出的绑定，冲突时整套草稿不变。

Worker 和 Pages 参数及回执可包含 `resources: [{ name, type, resource, jurisdiction? }]`，type 为 `kv_namespace`、`d1`、`r2_bucket`。识别对应 Wrangler 的 `binding` 与 `id`、`database_id`、`bucket_name`，仅 R2 使用 jurisdiction。名称必须有效且不重复，与服务、队列生产者、Assets 合计最多100项，不得同名；未知资源字段、null、无效引用或缺少生产资源标识列入 blocked。命名环境不继承顶层三类资源；preview 标识、remote、D1 迁移参数和创建区域只列入 review，不自动创建资源或执行迁移。Build 重读可信源码并覆盖客户端资源参数，资源不参与产物摘要。Worker 明确勾选后转换为原部署资源参数；Pages 在来源匹配环境明确载入配置草稿，另行确认保存，不随构建、部署或恢复自动配置。

`updates` 返回原 `origin`、`attemptedAt`、成功结果时间 `checkedAt`、`nextCheckAt`、手动最早重试 `retryAfter`、`candidates` 和 `noRelease`。候选为原 ref（原 ref 是完整 SHA 时改查默认分支）及最新正式 Release，各含 `kind/ref/commit/comparison/aheadBy/behindBy`，发布候选另含 `name/body/bodyTruncated/publishedAt`。`comparison` 是 GitHub commit 比较的 `ahead/behind/identical/diverged`，不按版本字符串判断新旧；无法比较的候选含 `error`，不能当作已最新。全局请求失败返回 `error` 并保留上次成功结果及其 `checkedAt`；没有历史结果时省略 `checkedAt`。

上游检查只访问 GitHub 公共 API，不附 Token/Cookie、不跟随重定向、不下载源码或补丁。正式 Release 的 404 表示暂无发布；仓库、ref、基准提交不可读和限流分别保留未知状态。成功缓存六小时，手动至少间隔一分钟，失败至少五分钟；403/429 遵循限流响应头并对所有来源冷却。本机进程最多缓存 128 个来源、两路检查、每小时最多 48 次上游 HTTP 请求，单次检查限 45 秒。浏览器保留最近 24 个来源结果，不包含 Secret、源码或部署权限；结果不是线上版本证明，后续仍通过原构建和部署接口明确提交。检查缓存不改变配置格式或配置备份。

Worker 参数可增加 `assets: { directory, binding, config: { html_handling, not_found_handling, run_worker_first } }`；`directory` 相对配置文件目录且在项目根内，`binding` 可为空，路由设置与已构建 Assets 接口一致。识别器读取默认/所选环境的 Wrangler `assets` 并补齐默认值；不支持的字段或 `run_worker_first` 路径数组列入 `blocked`。省略 `assets` 明确构建纯代码，Pages 不接受此参数。资源按 `.assetsignore` gitignore 规则和不可覆盖的敏感文件过滤处理；空产物、链接、超限或特殊文件拒绝整个构建。完整结果含 `bundle` 和 `assets: { artifact: { files }, binding, config }`，不能缺少其中一套。

完整 Worker 产物 `artifactSha256` 为结构化 JSON `{ bundleSha256, assets: { sha256, binding, config } }` 的 SHA256，`assets.sha256` 为静态资源文件摘要。纯代码继续使用原 `WorkerBundleHash`；Pages 算法不变。来源校验覆盖文件内容和设置，完整构建部署缺失/修改资源时在任何云请求前拒绝；旧纯代码构建可附手工资源，其来源只对应代码。

`secrets` 最多 32 项，名称须为 `[A-Za-z_][A-Za-z0-9_]{0,63}` 且不重复；值为非空有效 UTF-8、8 至 4096 字节、不得包含 NUL，合计最多 32 KiB。禁止覆盖 PATH/HOME/CI、Node/加载器/npm 执行器配置及 Cloudflare 授权环境；非法输入返回 `400 build_secrets`，不创建任务。`inspect` 不接受 Secret。值仅在当前任务内存和容器 stdin/临时目录传递，进入 npm ci 和显式构建命令，不进入 Wrangler 环境、Params、Receipt、任务结果、配置或备份。当前执行器需使用 v3 镜像，旧 v1/v2 不会被误认为支持完整 Assets 构建。

`apps.source.github` 阶段为 `resolving_github_source`、`downloading_github_source`、`validating_github_source`，可使用任务取消接口。成功结果 `{ source, deployed: false }`；`source.origin` 为 `{ type: "github", repository, ref, commit }`，ZIP 导入为 `{ type: "zip" }`。后端固定完整 40 位 commit 后下载 ZIP，仅访问 `api.github.com`/`codeload.github.com`，禁止重定向，不发送 Cloudflare 凭据；两分钟总限时，沿用源码大小及文件校验。公开仓库解析、下载或限流失败使任务失败，重新导入需明确操作。

Worker 新建/更新及 Pages `/deploy` 请求可附带 `sourceBuildId`。后端从成功构建任务及缓存读取回执，完整产物摘要和目标类型不匹配、缓存缺失或构建失败时拒绝云端访问；前端不能直接提交来源回执。来源随写前应用记录持久保存为 `record.buildSource`，包含 `receipt`、部署 `taskId`、`environment`、可选 `branch` 和 `recordedAt`；回执包含可信 `origin`。无关联的手动部署保留此前来源。此字段表示最近源码部署尝试，而非当前线上版本或部署成功证明；回滚、失败和外部修改须结合远端部署状态核对。

普通来源首次保存升级 config schema 26 / Worker record 11 / Pages record 17，完整 Worker + Assets 来源使用 config schema 27 / Worker record 12，纳入配置 ZIP 和更新关键文件保护。ZIP 只保存元数据，不含源码、静态资源或构建产物缓存，不自动重建或部署；旧 schema 备份携带新来源时拒绝。非法或陈旧关联为 `409 build_source_changed`；GitHub 上游错误为 `github_source_unavailable`（异步任务错误保留在日志）。

带非空服务默认值的 Worker 构建来源首次保存使用 config schema 33 / Worker record 14，Pages 使用 config schema 42 / Pages record 18；与其他变更组合时取较新格式，不降级。空/省略服务继续兼容旧来源记录及 Pages record17；旧 config32 携带 Worker14、旧 config41 携带 Pages18 备份拒绝。

带非空资源默认值的来源首次保存使用 config44 / Worker22 / Pages19，空或省略资源不升级原来源记录。旧 config43 携带新格式备份、旧 Worker/Pages 记录携带非空资源来源拒绝；恢复保留完整来源而不写云资源，实际部署仍按当前账号核验引用。

`apps.source.build` 任务归应用日志。阶段为 `checking_source_build`、`building_source_container`、`validating_build_artifact`；使用 `POST /api/tasks/{taskId}/cancel` 取消。结果含 `deployed: false`、`sourceBuild` 回执、最多 64 KiB 的 `buildLog`（超限附截断标记），成功增加 `artifactReady: true`。回执记录源码摘要/参数、实际镜像 ID、Wrangler 版本、产物摘要和待核对清单，不在任务 JSON 中保存完整产物。成功/失败/取消日志先遮罩已知 Secret 及 JSON/URL/Base64/hex 常见编码，再裁剪；产物文件名或内容检测到这些值时构建失败，不缓存或部署。任意源码自行变换/外传密钥不能靠遮罩彻底阻止，仍须信任构建代码，不要在源码或命令中填写凭据。

ZIP 展开最多 32 MiB/2,000 文件，拒绝链接、路径穿越、依赖目录、`.git` 和实际 `.env`/`.dev.vars` 文件。源码与成功产物分别最多缓存四份，24 小时失效，不包含在配置 ZIP 备份。缓存缺失返回 `404 build_cache_missing`；非法输入为 `400 invalid_input`。执行器未就绪、编译失败或无效产物会使任务失败，不返回可载入产物。构建产物必须由前端明确载入，再使用原部署接口；变量/绑定/迁移等清单不自动应用。执行器准备和平台限制见[源码构建说明](usage.md#源码-zip-与独立构建)。

### R2 对象内容与变更

以下路径以前缀 `/api/apps/accounts/{id}/resources/managed/{entryId}/r2` 为基准，均需登录，POST 另需 CSRF；apply/resolve 支持 `Idempotency-Key`。

| 路径 | 行为 |
| --- | --- |
| `GET /objects?revision=...&prefix=...&cursor=...` | 自动分页对象列表，返回 items/cursor |
| `GET /value?revision=...&key=...` | 原始对象元数据和受限文本/Base64 预览 |
| `GET /download?revision=...&key=...` | 下载完整原始字节，最多 64 MiB |
| `GET /export?revision=...&prefix=...` | 独立 R2 ZIP，未决写入时拒绝 |
| `POST /preview` | 只读变更预览，返回 fingerprint、requestSha256、targets/current、overwrite、remaining、bytes |
| `POST /apply` | 重新核对预览，创建 apps.resources.r2.write/delete/import 任务 |
| `POST /resolve` | 只读核验或明确结束未决操作，创建 apps.resources.r2.resolve 任务 |

write/import 使用 multipart：`request` 为 JSON 普通字段，`file` 为唯一文件；删除使用 JSON。request 包含 revision、mode（write/delete/import）、key（write/delete），write 另含 httpMetadata 对象及 storageClass（Standard/InfrequentAccess）。apply 另需 fingerprint、confirmName、confirmImpact；存在覆盖时须 confirmOverwrite。继续未提交部分另传原 operationId，并使用同一原文件及参数。

resolve 为 `{revision, operationId, confirmName, acceptUnchecked?}`。返回任务结果包含 entryId、operationId、mode、count、verified、remaining、unknown、verifyRequired；成功核验全部对象为 r2Verified，允许明确继续为 canContinue，明确结束为 acceptedUnchecked，不能将后者视为成功。未决状态保存为资源记录 r2Intent，包含各目标 pending/submitting/verified 阶段和摘要，不含正文或元数据原文。

导入限面板 cfpanel-r2-export schema 1 ZIP（80 MiB 压缩包、1000 对象、64 MiB 正文）；包含不能完整写回的元数据在预览阶段返回 422，不剥离。身份、有效 Token、原文件或对象变化返回冲突；不自动重试 PUT/DELETE。详细字段与边界见[使用说明](usage.md#r2-对象写入与迁移)。

### KV、D1、R2 新建

| 接口 | 行为 |
| --- | --- |
| `POST /api/apps/accounts/{id}/resources` | `provider`（workers/pages）、`type`（kv_namespace/d1/r2_bucket）、`name`、`jurisdiction`、等于 name 的 `confirmName`；返回新建任务 |
| `GET /api/apps/accounts/{id}/resources/intents` | 当前固定账号的持久待核验操作，不含 Token |
| `POST /api/apps/accounts/{id}/resources/resolve` | `intentId`、等于资源名称的 `confirmName`、可选 `resourceId` 或 `abandon: true`；返回只读核验/明确接受/放弃任务 |

KV 名称最多 256 UTF-8 字节；D1 为 1 至 64 位字母、数字、下划线或连字符，以字母或数字开头；R2 为 3 至 63 位小写字母、数字或连字符，以字母或数字开头和结尾。只有 R2 接受当前支持的管辖区域，其他类型 jurisdiction 必须为空。按 provider 选择有效 Token，资源读取与编辑权限分别由实际请求证明。

写前保存 config schema 25 与每账号 `resource-create-intents.json`，最多 32 条未决意图；完整列表预检同名、固定账号/有效凭据写前守卫，每次仅一次 POST。成功返回 `resourceVerified: true` 和 `resource`，尚未部署应用；响应丢失或核验失败返回 `verifyRequired: true`、`intentId`。明确 API 拒绝解除保护；无 ID 的同名资源不自动认领。

resolve 已保存 ID 时仅 GET 核验该 ID；无 ID 且未传 resourceId 时返回同名 `candidates` 并保持待核验，明确提交候选 ID 才核验并接受（`accepted: true`）。abandon 只删除本地意图（`abandoned: true`），不证明原创建失败、不删除云资源。journal 纳入 ZIP 验证/恢复/事务清理及面板更新关键文件，恢复不重放；当前未决时阻止覆盖恢复和删除账号。凭据可更换后在同固定账号核验。任务 `apps.resources.create/resolve` 归应用日志；不访问 KV 键值、D1 SQL 或 R2 对象内容。

### Workers 静态资源

新建 `/api/apps/accounts/{id}/workers` 和更新 `/{name}/update` 可附加 `assets`：

```json
{
  "assets": {
    "artifact": { "files": [{ "name": "index.html", "content": "aGVsbG8=" }] },
    "binding": "ASSETS",
    "config": {
      "html_handling": "auto-trailing-slash",
      "not_found_handling": "single-page-application",
      "run_worker_first": false
    }
  }
}
```

资源可与 source/bundle、bindings/resources 一起提交；更新仅传 assets 可保留代码和其他配置。省略 assets 发送 keep_assets，保留已有资产。binding 可为空，不能与变量/资源同名；已有 assets 绑定不能隐式改名或移除。html_handling 支持 `auto-trailing-slash`、`force-trailing-slash`、`drop-trailing-slash`、`none`；not_found_handling 支持 `none`、`404-page`、`single-page-application`；run_worker_first 为布尔值。

`POST /api/apps/worker-assets/preview?root=dist` 接收已登录且通过 CSRF 的 multipart 单字段 `file`，解析 ZIP 并返回 `{ "files": [...] }`，不访问 Cloudflare或保存内容。资源使用相对路径及标准 base64，最多 20,000 文件、25 MiB/文件、64 MiB 总原始字节与 ZIP；拒绝源码、依赖、凭据、服务端 Worker/Functions 及当前未解析的 `_headers`/`_redirects`，不能误公开这些文件。

资源清单使用官方 Workers 哈希协议；session、缺失文件上传及完成 JWT 只在内存使用。最终脚本 PUT 前再次核对身份并持久化摘要，失败不自动重放。正常成功结果含 `assetsAccepted: true`，还需代码/完整设置及线上版本回读；该标记表示本次资产关联请求已接受，不等同公网逐文件验证。缺少最终响应时，即使资源标记存在也不自动认定成功，须明确接受远端状态。配置升级 schema21 / Worker record8，ZIP 仅保存资产摘要和设置，不含文件或 JWT。

### Pages Direct Upload

| 方法与路径 | 请求与响应 |
| --- | --- |
| `POST /api/apps/pages-artifact/preview?root=dist` | multipart 字段 `file` 为 ZIP，最多 64 MiB；root 可省略，为 ZIP 内产物目录，返回 `200 PagesArtifact`，仅解析，不请求 Cloudflare |
| `POST /api/apps/accounts/{id}/pages` | `name`、相同的 `confirmName`、`productionBranch`；创建 Direct Upload 空项目，返回 `202 Task` |
| `GET /api/apps/accounts/{id}/pages/{name}` | 本地缓存 `{ project?, record?, deployment?, checkedAt, cacheMiss, stale }`，不请求 Cloudflare |
| `POST /api/apps/accounts/{id}/pages/{name}/refresh` | `{ "automatic": false }`；读取项目并核验已有待确认部署，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/pages/{name}/adopt` | `confirmName`、最新项目 `fingerprint`、`revision`（首次为 0）、`acknowledge`（接受已有记录时为 true）；仅保存本机记录，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/pages/{name}/forget` | `confirmName`、当前记录 `revision`；只解除 ready/failed 本机管理记录，返回 `202 Task`，不删除远端 |
| `POST /api/apps/accounts/{id}/pages/{name}/deploy` | `confirmName`、项目 `fingerprint`、记录 `revision`、`branch`、`environment`（production/preview）、`artifact`；返回 `202 Task` |

`PagesArtifact` 为 `{ "files": [{ "name": "index.html", "content": "PGgxPkhlbGxvPC9oMT4=" }] }`，content 是原始字节的标准 base64。最多 20,000 个文件、每个 25 MiB、原始总量 64 MiB，部署 JSON 请求上限 100 MiB。路径为产物根目录内的相对路径；禁止重复、越界、符号链接、文件目录冲突、依赖及源码入口。`_headers`/`_redirects` 单独提交，不进入资产 manifest。ZIP 的 root 只选择该子树，不执行源码或编译。上传请求有两分钟读取期限。

项目摘要包含 `id`、`name`、`productionBranch`、`domains`、`subdomain`（已核验的实际 pages.dev 主机名）、`source`、`hasFunctions`、`functionsKnown`、`fingerprint` 和 production/preview 的 `environments`。环境返回兼容日期/标记、变量名称/类型和资源数量，不返回变量值。`project.deployment` 是当前生产部署，顶层 `deployment` 是最近面板部署的核验结果；部署字段包括 `id`、`environment`、`url`、`created_on`、`latest_stage` 和可选 `uses_functions`。指纹覆盖身份、完整环境配置与当前部署 ID，阶段轮询不改变指纹。

仅已管理、核验完成的 Direct Upload 项目可部署；Git 集成拒绝直接上传。纯静态产物仍禁止覆盖含 Functions 或函数状态不明的项目；完整服务端产物可以更新这些项目。生产部署的 branch 必须等于 productionBranch，预览必须不同。上传前后复核指纹，不提交 deployment_configs，保留两环境设置。远端 deploy 阶段 success 且函数类型符合预期才视为成功，返回 `deploymentVerified: true`；build success 不算完成。

所有写请求先保存本机意图；结果不确定为 `partial`，带 `verifyRequired: true`，record 保持 unknown/deploying。刷新依据部署 ID 或任务标记、产物摘要、分支和环境只读核验，不重放。创建未收到项目 ID 时，不按同名自动认领，可明确 acknowledge 接管。任务 kind 为 `apps.pages.create/refresh/adopt/forget/deploy`，沿用应用日志。Pages 基础记录使用 record 8、首次写入升级 config schema 12；新部署使用 record 12 / config schema 16，配置备份包含记录但不含代码/静态产物。远端删除使用下方独立删除接口。

### Pages 已编译 Functions

仍使用 `PagesArtifact.files` 和相同 deploy/preview 接口。识别根目录 `_worker.js`，或以 `_worker.js/index.js` 为入口的 `_worker.js/` 模块目录；后者按目录内相对路径上传，支持 esm/commonjs/wasm/text/data 的标准扩展名，最多 128 个模块 / 16 MiB。入口必须是非空 UTF-8 ES Module，原始 functions/、TypeScript 和依赖仍拒绝。根目录 `_routes.json` 仅可与服务端产物一起提供，version=1、include 非空、include/exclude 合计100条、每条100个UTF-16单元、斜杠开头且同组通配规则不重叠，最大64KiB；保留原内容。

服务端模块和路由不进入静态资产 manifest 或 JWT 资产上传。无静态资产时跳过资产 API。部署外层 `_worker.bundle` 文件包含完整内层 Worker multipart，metadata 只含 main_module，不发送空 bindings、兼容设置或环境配置；函数使用项目已有环境设置。根目录 _routes.json/_headers/_redirects 独立提交，产物摘要覆盖所有文件。

新部署 intent 增加非空布尔 `usesFunctions`，task 参数/明确结果也包含该类型，不包含代码或Token。成功时读取 deployment.uses_functions，必须与预期相同；缺失/不匹配保留待核验和已取得部署ID，不自动认定成功。失败/取消不要求该标志存在，正确结束失败。旧 record8-11 不追加此字段，保持原核验语义；新版记录/schema纳入备份和自更新兼容保护，恢复不重放。

### Pages 域名

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/apps/accounts/{id}/pages/{name}/domains` | 本地缓存 `{ items, record?, checkedAt, cacheMiss, stale }`；不请求 Cloudflare |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/refresh` | `{ "automatic": false }`；完整读取域名并核验当前 intent，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/attach` | `confirmName`、当前记录 `revision`、项目 `projectFingerprint`、`hostname`；返回 `202 Task` |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/detach` | 同上，另需域名 `fingerprint` 与等于 hostname 的 `confirmHostname`；返回 `202 Task` |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/retry` | 与 detach 相同；明确发起重新验证，不改 DNS，返回 `202 Task` |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/acknowledge` | `confirmName`、当前记录 `revision`；只读核对后接受当前状态，返回 `202 Task` |

`items` 包含域名 `id`、`domainId`、`name`、`status`、`createdAt`、`fingerprint`，以及可选 `zoneId`、`certificateAuthority`、`validationStatus`、`validationMethod`、`verificationStatus`、`txtName`、`txtValue`。指纹覆盖域名关联身份，不因正常验证状态推进变化；不返回上游 error_message 或未知字段。所有列表分页必须完整，失败不返回部分结果。

变更要求接管的 ready/failed 项目及相同远端 Project ID；支持 Git/Functions 项目。不传 `dns` 时仅调用 Pages domains，不调用 DNS CRUD。`dnsChanged: false` 表示面板未提交 DNS 修改，不保证 Cloudflare 平台内部没有变化。添加/重新验证回读关联后返回 `verified: true`、`domainStatus` 和 `activationPending`；关联已保存但状态不是 active 时不声明域名已生效。

首次域名变更升级 config schema 13 / Pages record 9，独立 `record.pagesDomainIntent` 保存 action、projectId、hostname、fingerprint、accepted、taskId、startedAt，保留既有部署意图和状态。不确定时 `partial` + `verifyRequired: true`，阻止部署、配置编辑、接管、解除本机管理及其他域名写入。刷新仅在同一项目和已接受的域名身份匹配时结束添加/重新验证保护；解绑通过完整列表证明不存在。未接受的同名添加不自动认领，须明确 acknowledge；项目被同名重建时不自动核验或接受。任务 kind 为 `apps.pages.domains.refresh/attach/detach/retry/acknowledge`，归应用日志；备份恢复不重放。

### Pages 域名 DNS 联动

| 方法与路径 | 请求与响应 |
| --- | --- |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/lifecycle/preview` | `action: attach/detach/continue`、`hostname`、可选 `zoneId`；`202 Task` 的 `result.preview` 含完整 DNS 预览、真实 CNAME `target`、项目/域名指纹、revision、createAllowed、keepAllowed、deletable 和确认 fingerprint |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/lifecycle/continue` | `hostname`、`confirmHostname`、`revision`、最新联动预览 `fingerprint`；仅 dns_ready 可继续原 DNS 操作，不能改目标、区域或删除 ID |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/lifecycle/verify` | `hostname`、`confirmHostname`、`revision`；仅 dns_submitted，通过既有 DNS journal 只读核验，不提交写入 |

attach/detach 可选 `dns: { operation, zoneId, recordId?, fingerprint, proxied }`，另需完整 `confirmHostname`。添加只允许无冲突 create 或唯一同目标 CNAME keep；解绑只允许 delete 明确选中的可写同目标 CNAME。DNS 必须有独立有效权限。先保存完整组合计划再单次 Pages 写入，核验完成后才执行 DNS；冲突在 Pages 写入前拒绝，后续 DNS 漂移返回部分完成，不回滚已完成的 Pages。

组合计划在 `pagesDomainIntent.dns` 保存 operation、stage、zoneId、target、recordId、记录/项目/凭据及 DNS 指纹、proxied 和 DNS taskId，首次升级 config22 / Pages record16。阶段 domain、dns_ready、dns_submitted、dns_verified；刷新只读推进 Pages 完成阶段，不自动执行 DNS，不在 DNS 未完成时清除保护。进入提交阶段后无 journal 也不自动重试；缺创建 ID 不同名认领。acknowledge 明确放弃剩余步骤，必要时解除关联 DNS journal，不表示写入成功。

成功结果含 `pagesVerified`、`dnsVerified`、`dnsOperation`、`dnsChanged`、`cacheRefreshed`；部分完成含 `verifyRequired`、`pagesVerified`、`dnsStage`。DNS 子结果在 `dnsResult`；任务 kind 为 `apps.pages.domains.lifecycle.preview/continue/verify`，均归应用日志。备份恢复不重放云端写入；确认指纹不是 Cloudflare 原子锁。

### Pages 域名 DNS

以下接口均需登录与 CSRF，返回 `202 Task`，kind 为 `apps.pages.domains.dns.{action}`，归应用日志。

| 接口 | 说明 |
| --- | --- |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/dns/preview` | `hostname`、可选 `zoneId`；自动核对已管理项目及已有域名关联，结果含 `preview` |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/dns/create` | `hostname`、`zoneId`、`revision`、完整预览 `fingerprint`、等于 hostname 的 `confirmHostname`、布尔值 `proxied`；后端派生实际项目 CNAME 目标，TTL=1，无同名记录才可创建 |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/dns/delete` | 同上并需 `recordId`；只删除预览允许且仍指向当前项目的所选 CNAME |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/dns/verify` | `hostname`、`zoneId`、`intentId`；核对该域名待核验 DNS 操作，不重放 |
| `POST /api/apps/accounts/{id}/pages/{name}/domains/dns/dismiss` | 同上并需等于 hostname 的 `confirmHostname`；只解除本地保护，不表示原操作成功 |

预览含 `hostname`、`target`、`projectId`、`projectFingerprint`、`domainFingerprint`、`revision`、`fingerprint`、`checkedAt`、`createAllowed`、可删除 ID 数组 `deletable`，以及 `dns: { zones, zone?, records, pending, fingerprint }`。Zone 和同名记录完整分页，不完整、重复、超过限制或预览大于 512 KiB 均失败，不返回可写指纹。匹配区域按域名具体程度排序，关联指定区域不可替换；没有区域只允许显示外部配置目标。

Pages 身份与 DNS 分别使用相应服务的有效 Token，遵循全局范围和独立覆盖；浏览器不能指定 Token 或 CNAME 内容。写前再次核对预览、身份与 Token，变化返回冲突且不保存 intent、不写远端；不是 Cloudflare 原子条件写入。复用既有 DNS 持久 intent 和 ZIP 备份恢复，未知结果 `needsReview: true`，不会按同名记录自动认领丢失响应的创建。DNS 变更不解除 Pages 关联，原 Pages 解绑和删除仍保留 DNS。

### Pages 环境配置

使用 `/api/apps/accounts/{id}/pages/{name}` 前缀，沿用管理 Token、CSRF 和任务互斥。

| 接口 | 请求与结果 |
| --- | --- |
| `GET .../config` | 返回缓存 `PagesSnapshot`；仅此编辑接口返回普通变量的 value，不返回 Secret 值；cacheMiss 时先提交 refresh |
| `POST .../config` | `confirmName`、`revision`、当前项目 `fingerprint`、`environment`（production/preview）、`variables`/`resources`/`services` 差量及可选兼容设置，返回 `202 Task` |
| `POST .../config/acknowledge` | `confirmName`、`revision`、当前项目 `fingerprint`；只读检查相同 Project ID，接受当前配置并解除保护，不重发 PATCH |

变量差量为 `{name, action: "set", type: "plain_text"或"secret_text", value: "..."}` 或 `{name, action: "delete"}`。保留变量不提交；删除不可携带 type/value，set 必须包含 value，允许空字符串。单次最多修改 100 个变量、资源及服务绑定、每值 16 KiB UTF-8、总值 128 KiB，请求上限 256 KiB；名称需有效且无重复/绑定冲突，未知类型或扩展字段禁止覆盖。

可选资源差量 `resources` 为 `{name, action: "set", type: "kv_namespace"或"d1"或"r2_bucket", resource, jurisdiction?}` 或 `{name, action: "delete", type}`。删除不携带 resource/jurisdiction；不改变已有绑定类型，不覆盖额外字段。环境包含 `resources` 元数据（name、type、resource、jurisdiction、resourceEditable），不含资源内容。选择器复用 `GET /api/apps/accounts/{id}/resources?type=...&jurisdiction=...`；保存前按账号验证显式选择的资源，再检查项目指纹。KV 使用 namespace_id，D1 使用 id，R2 使用 name/jurisdiction；解绑对应键为 null，默认 R2 区域显式写 jurisdiction null。未提交绑定不重写。

可选服务差量 `services` 为 `{name, action: "set", service, entrypoint?}` 或 `{name, action: "delete"}`，解除不携带目标或入口。环境返回 `services: [{name, service, entrypoint?, environment?, editable}]` 和所有已知绑定名称 `bindingNames`，不返回扩展值。目标列表使用 `worker-services?provider=pages`，新增/更换用 Pages 有效 Token 验证当前账号 Worker 名称；解除不要求额外 Workers 读取权限。省略、null、空或 production 的目标环境可编辑，非默认旧环境、未知扩展及 Wrangler-managed 服务只读。云端 PATCH 使用按名称映射的 `services` 对象，不是 Worker 绑定数组；set 明确写 production，清空入口写 null，解除对应名称写 null。变量/资源/服务共享名称空间，核验目标后再次检查项目指纹，未变字段和另一环境不重发。

可选 `compatibilityDate` 是合法日期，`compatibilityFlags` 为最多 32 个不同标记，空数组明确清空，`alwaysUseLatest` 为布尔值；未提交的字段保持原样。环境摘要包含 `alwaysUseLatest`、`wranglerManaged` 和变量 `editable`。Wrangler 管理环境仅允许 Secret 编辑，PATCH 保留当前环境 wrangler_config_hash。自动最新日期下回读日期自然推进不视为配置漂移。

写入前保存 config schema 14 / Pages record 10，独立 `pagesConfigIntent` 包含 projectId、environment、配置 fingerprint、secretWrite、accepted、taskId、startedAt，不含变量值或 Secret 摘要。PATCH 仅提交一个环境的差量，删除变量使用对应键 null；完整回读证明其他环境/资源/未知配置保留。Secret 值和掩码不参与核验摘要，Secret 写入需已接受的提交响应才能自动结束保护，否则必须明确接受。普通文本可通过完整回读只读恢复。

首次资源变更保存 config schema 15 / Pages record 11，意图新增 `resourceWrite: true`。资源核验摘要兼容空集合省略和默认 R2 区域 null/空/省略；旧 record 10 摘要维持原算法。资源未知结果通过完整回读恢复，不重发 PATCH；若同时提交 Secret，仍要求明确接受响应。升级后的记录受备份格式检查及跨功能门禁保护。

首次服务变更保存 config schema 42 / Pages record 18，意图增加 `serviceWrite: true`；只有新服务意图归一化默认目标环境、空入口及空服务集合，旧变量/资源/构建意图摘要保持原算法。未知结果只读恢复，不重复 PATCH；服务来源默认值和未决意图纳入备份，旧配置携带 Pages18 拒绝。构建设置变更不可与服务、变量、资源或兼容变更混合。

成功结果含 `configSaved: true`、`requiresDeployment: true`、`deploymentCreated: false`；不发起新部署。不确定为 partial + verifyRequired，阻止部署、域名变更、重新接管及解除本机管理。任务 kind 为 `apps.pages.config.save/acknowledge`，输入值不进入任务参数/结果；配置记录纳入备份，恢复不重放远端写入。

### Pages Git 构建设置

以下路径均以 `/api/apps/accounts/{id}/pages/{name}` 为前缀。

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET .../build` | 缓存 PagesSnapshot，project.build 含 command/root/output、可选 caching/repository、editable；不返回 Analytics Token 或环境变量原值 |
| `POST .../build` | confirmName、revision、project.fingerprint、environment="production"、build 的明确变更；返回 202 Task，不触发部署 |
| `POST .../build/acknowledge` | confirmName、revision、project.fingerprint；只接受当前远端状态，不重发 PATCH |

`build` 可包含 command/root/output 字符串和 caching 布尔，至少一项；允许明确空命令，command 上限 4 KiB UTF-8，目录上限 1,024 字节且不能越出仓库。不可同时提交变量、资源或兼容变更。只支持 github/gitlab 项目及已知 build_config；保留 Source、分支策略、环境与 Analytics，不在面板主机执行命令。

任务 kind 为 apps.pages.build.save/acknowledge，结果含 buildSaved/configSaved/requiresDeployment，deploymentCreated=false；首次变更保存 config18/record14 与 pagesConfigIntent.buildWrite。新核验摘要包含完整构建配置，旧配置摘要不变；未知结果仅回读，备份恢复不重发。命令与原始构建配置不写入任务参数/结果或管理意图。

### Pages 部署与构建日志

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET .../deployments?environment=preview&page=1` | 缓存 items/page/environment/hasNext/checkedAt/cacheMiss/stale；environment 可省略，page 默认1 |
| `POST .../deployments/refresh` | environment=""/production/preview、page=1..100、可选 automatic；返回202 Task，读取每页20条 |
| `GET .../deployments/{deploymentId}/logs` | 缓存 deploymentId/deployment、data[{ts,line}]/total/includes_container_logs/truncated/checkedAt/cacheMiss/stale |
| `POST .../deployments/{deploymentId}/logs/refresh` | 可选 automatic，返回202 Task；只读部署状态与日志 |

任务 kind 为 apps.pages.deployments.refresh 与 apps.pages.logs.refresh，只保存名称、部署ID、页码与计数等安全元数据，不持久化原始日志。缓存按账号/项目/有效Token隔离，项目同名替换拒绝信任旧身份；失败不清空原缓存。原始日志只在内存缓存并去敏，显示上限2,000行/每行16KiB/总约1MiB，作为文本返回。GET不发起远端读取，cacheMiss时先提交refresh。

### Pages 部署操作

路径仍以 `/api/apps/accounts/{id}/pages/{name}` 为前缀。

| 方法与路径 | 请求与响应 |
| --- | --- |
| `POST .../operation` | confirmName、revision、project.fingerprint、action、branch、environment；返回 202 Task |
| `POST .../refresh` | 可选 automatic；只读核验已提交的操作，不重新提交 |
| `POST .../adopt` | confirmName、revision、project.fingerprint、acknowledge=true；核对后接受当前状态，只解除本地未决保护 |

`action` 为 trigger、retry 或 rollback，`environment` 为 production/preview。production 分支须等于当前生产分支，preview 须不同。trigger 只支持 github/gitlab，部署分支 HEAD，不传 targetDeploymentId 或 commitHash；retry 还须传终态目标的 targetDeploymentId、branch、environment、commitHash，与远端回读一致。rollback 同样需要目标字段，只支持成功且非当前的 production 部署，Git/Direct Upload 均可用。commitHash 最多128字节，缺省为空；分支最多128字节。没有 cancel 操作，不将 DELETE 当取消。

写入要求同一已接管的 ready/failed 项目且无未决配置、域名或删除意图，使用账号的应用有效 Token，需要 Pages Read/Edit。先保存 config19/record15，`pages.kind="operation"` 记录 action、targetDeploymentId、commitHash、projectId、branch、productionBranch、environment、submitted、accepted、deploymentId、startedAt。再次核对项目指纹及目标后单次 POST，不修改环境配置。

任务 kind 为 `apps.pages.operation.trigger/retry/rollback`。明确接受结果含 deploymentSubmitted=true、deploymentId、environment、status、revision；只有核验完成才有 deploymentVerified=true。长构建返回 succeeded/status=deploying/deploymentVerified=false，表示提交成功而非已上线。refresh 按 ID 核验，preview deploy/success 可完成，production 还要求 canonical 部署指向此 ID；远端 failure/canceled 结束为 failed。

响应未知时 partial + verifyRequired，未取得部署 ID 不从列表猜测或重发；回滚只读确认目标成功且 canonical 一致可恢复。未决状态阻止后续写入及 forget。明确接受只结束本地保护，不取消云端构建或重放操作；备份恢复也不重放。同名不同项目 ID 拒绝沿用记录，指纹检查不是远端原子锁。

### Pages 远端删除

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET .../deletion` | 缓存 preview{project,domains,fingerprint}、record、outcome、checkedAt/cacheMiss/stale |
| `POST .../deletion/refresh` | 可选 automatic；只读范围及删除结果核验，返回202 Task |
| `POST .../deletion/delete` | confirmName、revision、预览fingerprint；单次项目DELETE，返回202 Task |
| `POST .../deletion/acknowledge` | 同上三个字段；只解除本机未决意图，不再次删除或接管同名新项目 |

config17/record13保存pagesDeleteIntent。删除项目包含部署、配置与域名关联，保留KV/D1/R2、Git仓库和DNS；不先逐个解绑域名。仅完整账号列表确认项目不存在才清理本机记录并报告deleted=true；404/读取失败不代表成功，同名不同ID标记replaced。未知结果只读恢复，阻止其他写入/接管/forget绕过，备份恢复不重放。任务kind为apps.pages.delete/deletion.refresh/deletion.acknowledge。

## 隧道

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/tunnels` | `{ "items": [...], "checkedAt": "...", "stale": false, "error": "", "dnsError": "" }`；远端缓存、本机记录与已知 DNS 合并 |
| `POST /api/tunnels/refresh` | 无请求体；只读远端查询后尝试 DNS 同步，返回 `202 Task`；DNS 失败独立报告，不将成功列表改为失败 |
| `POST /api/tunnels/refresh/automatic` | 无请求体；缓存需要更新时返回 `202 { "task": Task, "retryAfterSeconds": 60 }`，否则 `200 { "retryAfterSeconds": N }`；仅查询隧道状态，不同步 DNS |
| `POST /api/tunnels/dns/refresh` | 无请求体；只读查询证书所属区域的隧道 CNAME，返回 `202 Task`，kind 为 `cloudflare.dns` |
| `GET /api/tunnels/{id}` | 单条隧道 View，`id` 为 UUID |
| `POST /api/tunnels` | 创建参数见下，返回 `202 Task` |
| `PATCH /api/tunnels/{id}` | `revision`、`configMode`、模式对应的完整路由配置、`protocol`、`displayName`；切换模式须提供 `confirmModeChange: true`；返回 `202 Task` |
| `POST /api/tunnels/ingress/validate` | 创建前校验 ingress 草稿；`configMode: ingress`、`ingress`、`protocol`、可选 `sampleUrl`；返回 `202 Task` |
| `POST /api/tunnels/{id}/ingress/validate` | 已有隧道校验；须有 `revision`、`configMode: ingress`、`ingress`、`protocol`，可选 `sampleUrl`；返回 `202 Task` |
| `POST /api/tunnels/{id}/ingress/import/preview?revision=N` | 单个 YAML multipart 文件，字段 `file`，最多 64 KiB；只解析和校验，返回 `202 Task`，应用导入内容仍须 PATCH 保存 |
| `POST /api/tunnels/{id}/start` | `{ "revision": 1 }`；返回 `202 Task` |
| `POST /api/tunnels/{id}/stop` | 同上 |
| `POST /api/tunnels/{id}/restart` | 同上 |
| `PUT /api/tunnels/{id}/autostart` | `revision`、`enabled`；返回 `202 Task`，不等于立即启停 |
| `POST /api/tunnels/{id}/dns` | `revision`、`domain`、`overwrite`、`confirmOverwrite`；返回 `202 Task` |
| `POST /api/tunnels/{id}/dns/discover` | `{ "revision": 1, "zoneIds": ["<zone-id>"] }`；扫描 1-3 个已缓存且已验证的区域页，返回 `202 Task` 与候选 CNAME；每区最多扫描 20 页记录，超限时任务失败且不判断记录缺失 |
| `POST /api/tunnels/{id}/dns/bind` | `{ "revision": 1, "zoneId": "<zone-id>", "recordId": "<record-id>" }`；重新读取记录并核对 CNAME 目标为该隧道 UUID，之后保存结构化关联，返回 `202 Task` |
| `POST /api/tunnels/{id}/dns/create` | `{ "revision": 1, "zoneId": "<zone-id>", "domain": "app.example.com", "proxied": true }`；为该隧道创建 CNAME，沿用 DNS 冲突保护和只读核验，成功后保存结构化关联，返回 `202 Task` |
| `POST /api/tunnels/{id}/credentials/import` | 单文件 multipart 字段 `file`，最多 64 KiB；查询参数见下；返回 `202 Task` |
| `DELETE /api/tunnels/{id}` | `revision`、`confirmName`，名称须完全匹配；返回 `202 Task` |

创建参数示例，默认不启动、不自启：

```json
{
  "name": "example-tunnel",
  "originUrl": "http://localhost:8080",
  "protocol": "auto",
  "autoStart": false,
  "startAfterCreate": false,
  "domain": "",
  "overwriteDNS": false,
  "confirmOverwriteDNS": false
}
```

`protocol` 支持 `auto`、`quic`、`http2`；源站必须为不带用户凭据的 HTTP(S) URL。覆盖 DNS 必须单独确认。修改、启停、删除、DNS 与导入凭据均校验当前 `revision`，冲突时重新读取，不盲目重放。

多规则模式省略 `originUrl` 并提交 `configMode: "ingress"`，路由结构示例：

```json
{
  "name": "multi-origin",
  "configMode": "ingress",
  "protocol": "auto",
  "ingress": {
    "rules": [
      { "id": "api", "hostname": "app.example.com", "path": "^/api/.*", "service": "http://127.0.0.1:8081" },
      { "id": "web", "hostname": "app.example.com", "service": "http://127.0.0.1:8080" }
    ],
    "fallback": { "service": "http_status:404" }
  }
}
```

普通规则最多 63 条，另有一条固定兜底；普通 service 必须是 HTTP(S)，兜底可用 HTTP(S) 或 `http_status:100` 到 `http_status:599`。面板使用已安装 cloudflared 的 `tunnel ingress validate/rule` 校验，不模拟匹配逻辑。规则模式创建和保存要求二进制提供 ingress 能力；YAML 导入拒绝未支持字段、重复键、别名和多文档，不读取上传内容中的凭据路径。

凭据导入的查询参数：`revision` 必填；接管未托管隧道时还需 `confirmAdopt=true` 和 `protocol`，单源站模式还需有效 `originUrl`。托管的 ingress 隧道省略 `originUrl` 以保留规则配置；传入源站地址会被拒绝。凭据 UUID 须匹配目标隧道，并核验远端账户。替换凭据前须停止本机隧道。

View 包含 `id`、`name`、可选 `displayName`、`configMode`、简单模式的 `originUrl`、规则模式的 `ingress` / `ingressRuleCount` / `ingressHosts`、`protocol`、`revision`、`ownership`、`localConfigState`、`runtimeMode`、`localRuntimeState`、`autoStart`、`remoteState`、`connections`、`credentialsPresent`、`restartRequired`、`createdAt`、`updatedAt`，以及可选 `lastError`、`dnsRoutes`、`dnsBindings`、`remoteCreatedAt`。`dnsBindings` 保存本地 profile、zone、record、域名、CNAME 目标、代理、来源、核验状态和时间；`dnsRoutes` 保留为兼容显示投影。`ownership` 为 `managed`、`external`、`remote_only`；`stale` 属于列表快照，不是单条字段。本机运行与远端连接健康分开表示。

删除默认保留 DNS。`partial` 可能表示远端删除成功但本地清理未完成，检查 `result` 后才使用清理接口；不要重复删除远端。

旧式 DNS 同步仍只读检查证书授权的区域。旧 `POST /api/tunnels/{id}/dns/discover` 保持 1-3 区域、每区最多 20 页的兼容行为；新前端使用下列可续接接口。两种扫描均不自动认领、解除关联或标记记录缺失。关联前再次读取单条记录核对目标；创建路由也要求明确选择区域和域名，并经过现有冲突检查与只读写后核验。

### 可续接 CNAME 扫描

| 接口 | 请求 / 行为 |
| --- | --- |
| `POST /api/tunnels/{id}/dns/scan` | 新扫描：`{ "revision": 1, "scope": "selected", "zoneIds": ["<zone-id>"] }`。`current` 要求一个区域；`selected` 允许 1-1000 个已缓存可访问区域；`all` 不传 zoneIds，并重新读取该账号 Token 可访问的区域 |
| `POST /api/tunnels/{id}/dns/scan` | 继续：`{ "revision": 1, "cursor": "<cursor>" }`，不同时传范围或区域。返回 `202 Task`，kind 为 `tunnel.dns.discover` |
| `GET /api/tunnels/{id}/dns/scan` | 只读本机最近扫描状态，不触发 Cloudflare 请求；无状态、身份变化或过期返回 `409 dns_scan_cursor` |

新扫描每轮最多 200 次上游请求、10 分钟、3 路并发。区域查询和身份复核也计入请求额度。CNAME 每页 50 条，不再受 20 页或记录列表 100 页上限影响；单轮候选最多 1000 条，接近上限时按整页停止并保留游标。区域枚举仍最多 50 页、每页 20 个；超过范围返回不完整状态。429 按 `Retry-After` 等待，每次最多在任务内等 30 秒，更长等待返回 `retryAt` 和游标；继续请求不能提前绕过等待。

`Task.result` 和只读状态包含 `scope`、`complete`、`partial`、`reason`、`cursor`、`expiresAt`、`retryAt`（可选）、`zoneListingDone`、`zoneCount`、`completedZones`、`pages`、`requests`、`candidates` 和 `items`。`zones` 包含区域身份、`nextPage`、`totalPages`、`totalCount` 和该区 `complete`。`pages/candidates` 累计计数，`requests/items` 只对应本轮。日志保留之前各轮候选；只读状态只保留当前轮。

仅全部所选区域和全部页成功读取才返回 `complete=true`。请求/结果上限、取消、超时或上游错误返回 `partial=true`；分页变化、权限/身份变化使游标失效。`reason` 包括 `request_limit`、`result_limit`、`interrupted`、`pagination_changed`、`identity_changed`、`identity_or_permission_changed`、`rate_limited`、`zone_listing_limit`、`upstream_failed`、`local_state_failed`。任务取消沿用 `POST /api/tasks/{taskId}/cancel`，已完成页面仍可继续。

每个本地账号只保存一个最新扫描状态。游标绑定本地账号目录、Cloudflare 账号、Token 指纹/修订号、隧道、显式范围、区域及页码，开始后 30 分钟过期；接受续接后轮换游标，旧游标不可重放。更换/清除 Token、恢复配置会移除扫描缓存；扫描缓存不进入导出 ZIP。分页并非原子快照，`complete` 不证明记录不存在，不用于自动删除 DNS 或修改关联状态。

自动刷新同样要求会话与 CSRF，沿用所有任务互斥，服务端对多客户端统一节流。成功后一分钟内不重复查询；连续失败从 2、4 分钟递增至最多 5 分钟，冷却期返回剩余秒数；冲突任务返回短等待。GET 与 SSE 仅读取缓存，不因每秒同步发起远端查询。兼容接口仍保留本地备份导入与上传直接恢复，但 v0.5.2 页面已移除对应入口。

## 配置备份

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/backups` | `{ "items": [{ "id": "...", "name": "...zip", "size": 1234, "createdAt": "..." }], "limit": 5 }` |
| `POST /api/backups` | 无请求体；打包并保存当前配置，返回 `202 Task`，kind 为 `backup.create` |
| `POST /api/backups/upload` | 单文件 multipart，字段 `file`，必须为 `.zip`；校验后保存，返回 `202 Task`，kind 为 `backup.upload` |
| `POST /api/backups/upload?restore=true&confirm=true` | 同上；直接恢复而不另占名额，返回 `202 Task`，kind 为 `backup.restore` |
| `GET /api/backups/browse?path=...` | 浏览后端本地目录；返回 `path`、`parent`、`roots`、`items`（目录）、`files`（ZIP）、`truncated`，条目为 `name`、`path` |
| `POST /api/backups/import` | `{ "path": "/absolute/file.zip", "restore": false }` 保存本地 ZIP；恢复时须 `restore: true, confirm: true`；返回 `202 Task` |
| `GET /api/backups/{id}/download` | 登录后下载 `application/zip`，含 attachment 文件名 |
| `POST /api/backups/{id}/restore` | `{ "confirm": true }`；返回 `202 Task`，kind 为 `backup.restore` |
| `DELETE /api/backups/{id}` | 删除单份备份，返回 `{ "deleted": true }` |

保存列表最多 5 份，满额任务失败且不删除旧备份；上传并恢复及本地 ZIP 直接恢复不占保存名额。仅接受 CFPanel ZIP，校验清单、路径白名单与 SHA-256；ZIP/解压总量均限 32 MiB、配置/凭据单文件限 64 KiB，拒绝符号链接、重复路径与额外文件。浏览与本地导入支持 Linux/Termux 和 Windows 本地目录，不支持 UNC。

恢复要求本机托管隧道停止且关闭自启，保留当前管理认证、控制密钥、监听地址、二进制模式/路径及运行模式/scope。隧道配置重建当前路径，修订号递增，恢复后停止且不自启。不操作远端资源。缺少或相同证书保持现有授权；不同证书使旧远端/DNS 缓存失效。备份任务与其他变更任务互斥，持久回滚记录未完成时其他写入返回 `409 recovery_required`，重启先恢复本机配置。ZIP 未加密且含凭据，下载不允许匿名访问。

## 兼容迁移接口

从 `v0.5.0` 起不再提供目录迁移页面；以下接口仅为既有客户端保留，不属于备份 ZIP 格式。

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/migration/directories?path=...` | 浏览后端所在机器的目录，返回 `path`、`parent`、`roots`、`items`、`truncated`；条目为 `name`、`path` |
| `GET /api/migration/preview?path=...` | 只读预览后端绝对路径，返回 LegacyPreview |
| `POST /api/migration/import` | `path`、`id`、`fingerprint`、`confirmLegacyStopped: true`；返回 `202 Task` |
| `POST /api/migration/upload` | 多文件 multipart，重复字段 `files`；返回 `uploadId` 与 `preview` |
| `POST /api/migration/upload/import` | `uploadId`、`id`、`fingerprint`、`confirmLegacyStopped: true`；返回 `202 Task` |
| `DELETE /api/migration/upload/{uploadId}` | 丢弃暂存上传，成功返回 `{ "ok": true }` |

后端目录浏览适用于 Linux/Windows 本地目录，不是浏览器所在设备的文件选择，也不支持 UNC 网络路径。浏览器本机文件夹用 upload 上传，文件名必须是平面白名单文件，不带目录路径；允许 `cert.pem`、UUID 命名的 `.json` 与 `.yml`/`.yaml` 配置。最多 128 个文件、总计 2 MiB，证书/凭据单文件最多 64 KiB，配置单文件最多 1 MiB。

LegacyPreview 包含 `directory`、`certificatePresent`、`certificateValid`、可选 `certificateAccount`、`items`。每条包含 `configFile`、可选 `id`、`originUrl`、`protocol`、`credentialsPresent`、`credentialsValid`、`ingressRules`、`adoptable`、可选 `reasons` 与 `fingerprint`，以及旧服务核验信息 `legacyUnit`、`unitFragment`、`unitState`、`unitEnabled`、`unitVerified`。

导入使用预览时返回的 fingerprint（64 位十六进制摘要），文件变化后需重新预览。只接管 `adoptable=true` 的配置；复杂 ingress 只识别并说明原因，不提供高级规则托管。必须先停止旧服务并禁用其自启，成功导入保持停止、关闭自启。

## 任务与日志

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/tasks` | `{ "items": [Task] }`，最多最近 100 条 |
| `GET /api/tasks/{taskId}` | 单条 Task |
| `POST /api/tasks/{taskId}/cancel` | 无请求体，成功 `{ "ok": true }`；仍需等待任务终态 |
| `POST /api/tasks/{taskId}/resume` | `{ "confirm": true }`；仅有可验证创建恢复路径时返回 `202 Task` |
| `POST /api/tasks/{taskId}/cleanup` | `{ "confirmName": "example-tunnel" }`；仅可重试本地残留清理，返回 `202 Task` |
| `GET /api/events` | SSE，`snapshot` 事件包含 `tasks`、`update`（cloudflared 检查缓存）、`cloudflare`、`tunnels` |
| `GET /api/tunnels/{id}/logs?limit=200` | 最近日志，返回 `lines` 等日志信息；limit 为 1-1000，默认 200 |
| `GET /api/tunnels/{id}/logs/events?limit=200` | SSE 日志，支持 `Last-Event-ID` 游标恢复 |

Task 字段：`taskId`、`kind`、`targetId`、`state`、`phase`、`canCancel`、`startedAt`、`changedAt`、`bytes`、`total`；可选 `automatic`、`error`、`canResume`、`finishedAt`、`deadlineAt`、`result`、`url`、请求/幂等摘要 `requestHash`、`keyHash`。它没有 `errorCode` 或 `steps` 字段，错误为安全摘要，结果字段随操作类型变化。`automatic=true` 为静默自动刷新，持久化时即带标记，不依赖请求响应顺序；最近保留 20 条自动终态，不清除手动操作或恢复证据。日志页可展开结果 JSON。

活动状态为 `queued`、`running`、`waiting_user`、`cancelling`；终态为 `succeeded`、`failed`、`partial`、`cancelled`、`interrupted`。`phase` 是业务阶段标识，不是百分比。取消只看 `canCancel`，不能仅凭 state 判断。前端活动耗时由本地时钟计算，最终耗时以 `finishedAt - startedAt` 为准。

`/api/events` 每秒发送完整 snapshot，没有事件游标；会话失效或服务关闭时连接结束。日志 SSE 的 `snapshot` 表示重置，`append` 表示追加，数据包含 `lines`、`cursor`、`reset` 等信息；读取失败时 snapshot 包含 `error` 并关闭连接。日志原文不翻译。反向代理应关闭 SSE 缓冲。

## cloudflared 下载与更新

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/cloudflared/status` | `installed`、`usable`、`currentVersion`、`platform`、`binaryMode`、`installMethod`、`capabilities`（`json`、`login`、`noAutoUpdate`、`ingress`）、可选 `error` |
| `GET /api/cloudflared/releases` | `{ "items": [Release] }`；Termux pkg 模式返回 `422 package_managed` |
| `GET /api/cloudflared/update?version=...` | 检查最新或指定版本，返回 UpdateInfo，不安装 |
| `POST /api/cloudflared/install` | `version`、可选 `packageVersion`、`source`、`restartRunning`、`confirmStopped`；返回 `202 Task` |
| `GET /api/update/sources` | `{ "items": [{ "id": "direct", "name": "官方直连" }] }` |
| `POST /api/update/sources/test` | `target: "cloudflared"`、`source`、`version`；返回 SourceTest |

UpdateInfo 包含 `current`、`latest`、`available`、`installable`、`checkedAt`、`stale`，以及可选 `reason`、`url`、`error`、`method`、`packageVersion`。检查失败可能在错误响应中附带 `info`，不能把缓存旧候选视为可安装。版本格式为 `2026.12.0`，不是 CFPanel 的版本号。

`restartRunning` 省略时默认 true，只恢复更新前实际运行的隧道；设为 false 时必须 `confirmStopped=true`。external 模式只读。Termux 使用 pkg 候选，`version` 为空、source 为空或 `direct`，可提交检查返回的 `packageVersion` 固定候选；不能选择 GitHub 历史版本或代理源。此处更新的是 cloudflared，不是 CFPanel。

## CFPanel 自更新

自更新数据备份最多保留八份活动目录。v0.30.0 起自动将最早的已完成备份移到 `updates/cfpanel/archive/<id>/data/`，保留最近七份并为本次备份预留一份；当前 journal、运行恢复及未知/未决状态受保护。归档内容不删除，原 plan 元数据仍保留，不触碰用户 ZIP 备份。停止服务后可用新版 CLI `--data-dir PATH update-backups archive` 整理旧版积满的备份；安装器 `repair-updates` 仅运行此维护命令并重启旧程序，不替换二进制或迁移配置。

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /api/panel-update?version=...` | 检查最新或指定版本，返回 PanelUpdateInfo |
| `GET /api/panel-update/releases` | `{ "items": [Release] }`，包括更新日志 `body` 与资产信息 |
| `GET /api/panel-update/sources` | `{ "items": [{ "id": "direct", "name": "GitHub 直连" }] }` |
| `POST /api/panel-update/sources/test` | `source`、`version`；返回 SourceTest |
| `POST /api/panel-update/install` | `version`、`source`、`confirmRestart: true`；返回 `202 PanelUpdateState` |
| `GET /api/panel-update/state` | 返回当前 PanelUpdateState，不在 `/api/tasks` 或 `/api/events` 中 |
| `GET /api/panel-update/history` | `{ "items": [PanelUpdateState] }`，包含当前更新，按开始时间倒序，最多 50 条；需要登录，只读 |

PanelUpdateInfo 包含 `current`、可选 `latest`、`target`、`channel`、`available`、`installable`、`stale`、`checkedAt`、可选 `reason`、`error`、`url`。版本如 `v0.4.0`，渠道为 `auto`、`stable`、`prerelease`。Web 自动替换仅支持 Linux amd64/arm64，Windows/Termux 使用停止服务后重新运行安装脚本的方式更新。

PanelUpdateState 使用 `id`、`phase`、`startedAt`、`changedAt`、`bytes`、`total`，以及可选 `version`、`error`、`finishedAt`、`recoveryPending`，不是 Task：没有 `taskId`、`state` 或 `canCancel`。`bytes` 为已下载字节，`total` 为总字节，未知总大小为 0；旧版响应可能没有这两个字段。下载进度在内存中实时更新，阶段切换时持久保存，不逐块写盘。未开始时 id/phase 为空；阶段包括 `downloading`、`verifying`、`restarting`、`rollback`，终态包括 `succeeded`、`failed`、`rolled_back`、`interrupted`。`recoveryPending=true` 表示仍有待处理的恢复计划，不能当作普通历史终态隐藏或放开更新。

更新历史独立保存于数据目录的 `updates/cfpanel/history.json`；开始下一次更新前归档上一条状态，读取时合并当前状态并按 ID 去重，空历史返回空数组。兼容旧版 `state.json`，不重置原恢复状态，不提供清除或取消历史的写接口。前端只在日志页将它适配为面板更新分类，保留原始结果 JSON；读取历史不会触发更新、恢复或下载。

前端进入重启阶段后单请求轮询，整体等待最多 10 秒、单次探测最多 1.5 秒、重试间隔 500 毫秒。同一 id 的状态为 `succeeded`、`/api/status` 的实际版本匹配目标且 `/readyz` 返回 `ready: true` 后立即重载页面；超时停止，可手动重试，忽略取消后的晚到结果。确认失败或回滚时展示实际结果，不重载。该窗口仅为浏览器交互限制，不改变后端 helper 的更新、就绪检查或回滚时限。

两套 Web 更新的 SourceTest 均包含 `id`、`ok`、`latencyMs`、`bytes`、可选 `version`、`asset`、`error`。`200` 不代表源可达，必须检查 `ok`。支持的 source ID 为 `direct`、`gh-proxy`、`ghfast`、`ghproxy-net`、`ghproxy-icu`、`ghproxy-imciel`。前端在浮窗批量发送现有单源测试接口，最多 3 个并发并按可用源延迟排序；没有新增批量 API。Web 请求仍使用用户选择的源；安装脚本的自动测速/回退是独立功能，不改变这些 API 的行为。

下载源记忆只保存在浏览器 `localStorage`，按 CFPanel/cloudflared 分开；不新增配置字段或 API，不保存凭证，不跨设备同步。源失效回退为 `direct`，浏览器存储不可用时不阻止下载。

## 错误响应

```json
{ "error": { "code": "task_conflict", "message": "a conflicting task is already running" } }
```

HTTP 错误有 `code`、`message`，前端默认中文呈现；后台任务失败通常仍是 HTTP 200 返回带 error 的 Task。两者不可混淆，未知任务错误需核对状态和诊断，不解析 CLI 文本猜测权限或自动清除授权。

| HTTP | 常见 code |
| --- | --- |
| 400 | `invalid_input`、`invalid_json`、`invalid_credentials`、`invalid_upload`、`invalid_backup`、`directory_unavailable`、`migration_preview_failed`、`legacy_service_confirmation`、`restart_confirmation` |
| 401 / 403 | `unauthorized` / `csrf`、`origin` |
| 404 | `not_found` |
| 409 | `already_configured`、`revision_conflict`、`task_conflict`、`backup_full`、`restore_busy`、`resume_unavailable`、`cleanup_unavailable`、`recovery_required`、`updating`、`update_channel_changed`、`update_conflict` |
| 413 / 415 | `upload_too_large` / `content_type` |
| 422 | `no_release`、`cloudflare_not_ready`、`tunnel_not_ready`、`unsupported_platform`、`external_binary`、`package_managed` |
| 429 | `rate_limited`，`Retry-After: 60` |
| 500 | `internal_error`、`stream_unavailable` |
| 502 / 504 | `upstream_failed`、`release_metadata` / `upstream_timeout` |

`release_check` 可按原因返回 400/422/502。错误不会承诺回滚全部业务副作用，尤其是创建/删除的 `partial` 或 `interrupted`；请先读取任务结果及当前远端/本机状态。
