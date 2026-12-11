# CFPanel HTTP API

CFPanel API 面向面板自身的 Web 前端，不是 Cloudflare 通用 API 代理。默认地址为 `http://<server-ip>:19119`。

## 认证与请求约定

- 首次配置：`POST /api/auth/setup`，JSON `{ "token": "...", "tokenConfirm": "..." }`。
- 登录：`POST /api/auth/login`，JSON `{ "token": "..." }`。成功后服务端设置 HttpOnly 会话 Cookie。
- 当前会话：`GET /api/auth/session`。
- 退出：`POST /api/auth/logout`。
- 修改面板 Token：`PUT /api/auth/token`。
- 状态：`GET /api/auth/state`、`GET /api/status`。

除登录、首次配置和健康检查外，API 需要有效面板会话。非 GET/HEAD 请求需要同源请求，并携带会话中的 `X-CSRF-Token`。JSON 请求的 Content-Type 必须为 `application/json`；文件导入使用 multipart 表单。

异步变更通常返回 `202 Task`。提交方可附 `Idempotency-Key` 处理响应丢失；通过任务接口查询结果，不要在未知结果时重复提交有副作用的操作。

## 当前接口范围

| 路径 | 用途 |
| --- | --- |
| `/api/overview`、`/api/config` | 概览和面板设置 |
| `/api/cloudflare/status`、`/api/cloudflare/accounts` | Cloudflare 证书授权状态和本地账号资料 |
| `/api/cloudflare/accounts/{id}/login`、`token`、`cert/import`、`refresh`、`logout` | 浏览器/Token 授权、证书导入、只读刷新和清理本机授权 |
| `/api/tunnels`、`/api/tunnels/{id}` | 隧道列表、创建、配置和删除 |
| `/api/tunnels/{id}/start`、`stop`、`restart`、`autostart` | 本机隧道生命周期与自启策略 |
| `/api/tunnels/{id}/dns` | 当前隧道的 cloudflared 域名路由命令；不提供通用 DNS 记录管理 |
| `/api/tunnels/{id}/logs`、`logs/events` | 隧道日志读取与事件流 |
| `/api/tunnels/{id}/diagnose` | 使用已保存配置按需执行源站分层连通诊断 |
| `/api/tunnels/{id}/history`、`history/{snapshotId}`、`history/{snapshotId}/rollback` | 配置历史、差异预览及确认回滚 |
| `/api/tunnels/{id}/archive`、`archive/preview`、`archive/restore` | 独立 ZIP 导出、预览与选择性恢复 |
| `/api/tunnels/{id}/token/import` | 导入指定隧道的运行 Token，接管本机连接器 |
| `/api/tunnels/{id}/remote/configuration`、`remote/configuration/verify` | 读取、编辑云端 ingress 及只读结果核验 |
| `/api/tunnels/{id}/local-settings` | 独立修改本机显示名和协议，不改变云端 ingress |
| `/api/tunnels/{id}/monitoring`、`/api/tunnel-events` | 只读连接器、运行趋势和持久连接事件 |
| `/api/tasks`、`/api/tasks/{id}` | 任务列表、状态、取消及可恢复任务操作 |
| `/api/backups`、`/api/backups/{id}` | ZIP 配置备份的创建、上传、下载、恢复和删除 |
| `/api/cloudflared/status`、`update`、`install`、`sources` | cloudflared 状态、版本检查、安装更新及下载源 |
| `/api/panel-update/*` | CFPanel 版本检查、更新、重启恢复和历史 |
| `/api/settings/*`、`/api/panel-service` | 面板设置和平台支持的服务自启控制 |

路由配置中的 ingress 校验/预览、证书及凭据 multipart 导入、备份 ZIP 与更新日志接口由当前前端按需调用。请求字段以对应页面提交的 JSON 为准；错误响应统一包含 `{ "error": { "code", "message" } }`。

授权登录可提交 `{ "force": true }` 表示用户已明确确认重新授权。已有本机证书时，未显式确认的登录请求返回 `409 authorization_exists`；应优先调用 `refresh` 验证现有证书。重新授权不会撤销旧的云端授权凭据。

Token 授权请求提交 `{ "accountId": "...", "zoneId": "...", "token": "...", "force": false }`。Token 不会进入任务参数或日志；任务仅记录 Token 的 SHA-256 摘要。账户和区域 ID 必须是 32 位十六进制值，凭据通过 `cloudflared tunnel list` 核验。

## 源站配置与诊断

隧道创建、配置、ingress 校验和 YAML 预览支持顶层 `originRequest`，以及 `ingress.rules[].originRequest`、`ingress.fallback.originRequest`。支持字段：

| 字段 | 类型与含义 |
| --- | --- |
| `httpHostHeader` | 主机名或 IP，可带端口；空字符串恢复使用源站地址 |
| `originServerName` | TLS SNI 主机名或 IP，不带端口；空字符串恢复使用源站地址 |
| `noTLSVerify` | 布尔值，`true` 跳过证书校验，`false` 显式校验 |
| `connectTimeout`、`tlsTimeout` | `1s` 至 `300s` 的整数秒时长，留空使用默认值 |
| `caPem` | PEM 证书字符串，最多 16 KiB；省略继承，空字符串使用系统信任链；拒绝私钥 |

规则覆盖中省略字段继承隧道默认值；Host/SNI 的空字符串和 `noTLSVerify: false` 不会被当成省略。固定状态码兜底不能带源站覆盖设置。`PATCH /api/tunnels/{id}` 省略顶层 `originRequest` 保留原值，传 `{}` 清除顶层设置。

`caPool` 仅用于面板生成的运行配置，不能作为 API 或 YAML 导入参数指定任意本机路径。多规则服务及兜底还支持带显式端口的 `tcp://`、`ssh://` 和绝对路径的 `unix:/`、`unix+tls:/`；单源站仍仅支持 HTTP(S)。Windows 拒绝本机 Unix socket 校验和启动。

`POST /api/tunnels/{id}/diagnose` 提交 `{ "revision": 3, "ruleId": "rule-0" }`。`revision` 必须匹配已保存配置；单源站省略 `ruleId`，多规则省略或传空字符串表示兜底。不能提交任意源站 URL，本接口仅支持本机托管隧道，并与该隧道的其他任务互斥。响应为 `202 Task`，支持 `Idempotency-Key`。

结果为 `{ "readOnly": true, "diagnostic": { "id", "revision", "ruleId", "checkedAt", "origin", "reachable", "steps" } }`；每个步骤包含 `layer`、`state`、`message`，并可包含 `durationMs` 和 `statusCode`。HTTP(S) 的 `reachable` 表示收到源站 HTTP 响应；TCP、SSH、Unix socket 仅表示连接成功，不发送应用协议数据。均不代表公网业务链路正常；固定状态码服务跳过网络探测。配置、进程和远端缓存状态不触发远端请求。诊断总上限 12 秒，各网络阶段最多 3 秒，不记录源站查询参数、响应头或响应体。

## 单隧道历史与 ZIP

- `GET /api/tunnels/{id}/history` 返回 `{ "items": [...] }`，最多保留最近 10 份配置，不含凭据。`POST` 提交 `{ "revision": 3 }` 手动保存快照。
- `GET /api/tunnels/{id}/history/{snapshotId}?revision=3` 返回当前版本、快照及字段差异。`POST .../rollback` 提交 `{ "revision": 3, "confirm": true }`；回滚前配置仍保留在历史中，不修改凭据、自启策略或云端资源。
- `GET /api/tunnels/{id}/archive?revision=3&includeCredentials=false` 下载 ZIP。只有显式 `includeCredentials=true` 才包含凭据；响应禁止缓存。
- `POST /api/tunnels/{id}/archive/preview?revision=3` 上传 multipart 的 `file`，ZIP 上限 512 KiB；任务结果包含 `archiveHash`、`changes`、`hasCredentials`，不会返回凭据内容。
- `POST /api/tunnels/{id}/archive/restore?revision=3&archiveHash=...&configuration=true&credentials=false&confirm=true` 上传相同 ZIP，至少选择配置或凭据。必须匹配当前隧道 UUID、远端名称及账号，并通过文件白名单、大小与摘要校验。凭据恢复前必须停止隧道，配置恢复后按 `restartRequired` 重启。

这些操作针对本机托管隧道；远程管理隧道不能通过本机历史回滚或 ZIP 覆盖云端 ingress，但可恢复其本机凭据。所有写操作返回 `202 Task`，使用当前 `revision`，支持 `Idempotency-Key`。

## 远程管理隧道

`POST /api/tunnels` 兼容既有创建字段，增加 `configSource`：省略或 `local` 为本机管理，`cloudflare` 为云端管理。云端创建使用官方 API，读取该隧道已有运行 Token 保存为标准凭据，并初始化云端 ingress；单源站转换为云端兜底服务。任务及恢复记录不包含 Token。创建或配置写入结果不确定时，使用已有创建任务恢复入口只读确认，不重复创建或重放不确定的 PUT。

`PATCH /api/tunnels/{id}/local-settings` 提交 `{ "revision": 3, "displayName": "...", "protocol": "auto" }`，返回 `202 Task`。仅用于本机托管隧道，支持 `auto`、`quic`、`http2`；协议变化在重启连接器后生效。自启仍使用原 `autostart` 接口，不与本次保存混为一次云端变更。

`POST /api/tunnels/{id}/token/import` 提交 `{ "revision": 3, "token": "...", "protocol": "auto", "confirmAdopt": true }`，返回 `202 Task`。这是指定隧道的运行 Token，不是授权页的账号 API Token；仍需核验账号授权和隧道归属，导入前停止隧道。面板转换并保存标准凭据，标记 `configSource: "cloudflare"`、`configMode: "remote"`，本机运行配置不携带 ingress。运行 Token 不进入启动参数或日志，任务参数仅保存摘要。

`POST /api/tunnels/{id}/remote/configuration` 只读加载云端配置，返回 `202 Task`；任务结果含 `revision`、`version`、`digest`、`source`、`config`、`pending`、`editable`，可安全投影时还含 `routing`。读取不要求已接管本机连接器，但需要对应账号的有效授权。

`PATCH /api/tunnels/{id}/remote/configuration` 提交读取结果的 `revision`、`version`、`digest` 及完整 `routing`，其中 `configMode` 为 `ingress`。仅编辑云端来源配置，保留未知字段；不分发本机 CA 文件。保存影响同一隧道的全部连接器，写入前核对版本和摘要，但官方接口不提供原子 CAS，请勿同时从其他管理端修改。

云端写入不自动重试，结果不确定时持久保存未决记录并阻止重复写入。`POST .../remote/configuration/verify` 提交 `{}` 只读核验；显式提交 `{ "acceptDigest": "当前云端摘要" }` 可确认保留当前云端现状，不能视作原保存成功。结果中的 `remoteVerified`、`verifyRequired`、`acceptedCurrent` 区分这些状态。未决记录处理前不能恢复整面板备份。

## 连接器与监控

`GET /api/tunnels/{id}/monitoring` 返回 `connectors`、`checkedAt`、`stale`、`error`、`samples`、`metricsAt`、`metricsError`。连接器来自该账号的官方只读 API，30 秒缓存并合并并发读取；失败保留已有结果与检测时间，冷却期不重复请求。

本机运行时生成仅监听 `127.0.0.1` 的动态 metrics 端口，不允许 API 提交任意探测地址。每 30 秒采样，最多保留最近 120 点于内存。样本含时间、请求/错误速率、QUIC 发送/接收字节速率、活动连接数；缺失指标、首次采样、重启或计数器重置用 `null`，不会伪造零值。HTTP/2 不承诺 QUIC 字节统计；这不是账号级流量或计费统计。

`GET /api/tunnel-events` 返回最近 100 条连接事件；列表 `events` 字段和 `/api/events` 快照也携带同样的数据。事件含 `id`、`tunnelId`、`accountId`、`name`、`kind`、`at`，`kind` 为 `disconnected` 或 `reconnected`。只对本机托管、非主动停止的连接器，在连续两次成功远端刷新确认断连后记录一次；恢复后记录一次恢复事件。读取失败不产生断连事件。事件持久保存在运行数据中，不作为配置备份的一部分。

## 已移除接口

以下接口不再提供，返回 `404`：

- `/api/apps/*`：Workers、Pages、Queues、云端资源和应用 Token 管理。
- `/api/cloudflare/accounts/{id}/dns-token`、`/zones/*`：API Token 和 Cloudflare DNS 区域/记录管理。
- `/api/tunnels/{id}/dns/{scan,discover,bind,create}`：隧道关联 DNS 记录扫描与直接管理。

历史备份中的 Cloudflare API/DNS Token 在解析时过滤；未决 DNS 写入意图保留为本地恢复保护，不提供管理 API。旧 Workers/Pages 记录可作为历史状态保留，但对应管理 API 不会因恢复而重新开放。升级或恢复不会自动删除本机已有的 Token 文件。

## 常见错误

| HTTP | 含义 |
| --- | --- |
| `400` | JSON、输入或确认信息无效 |
| `401` | 面板会话无效 |
| `403` | CSRF、同源校验或上游权限拒绝 |
| `404` | 资源不存在或该功能接口已移除 |
| `409` | revision 冲突、任务冲突或需要先处理恢复状态 |
| `422` | cloudflared/隧道配置或账号状态不能执行此操作 |
| `502` / `504` | Cloudflare 上游失败或请求超时 |
