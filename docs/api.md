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
| `/api/tasks`、`/api/tasks/{id}` | 任务列表、状态、取消及可恢复任务操作 |
| `/api/backups`、`/api/backups/{id}` | ZIP 配置备份的创建、上传、下载、恢复和删除 |
| `/api/cloudflared/status`、`update`、`install`、`sources` | cloudflared 状态、版本检查、安装更新及下载源 |
| `/api/panel-update/*` | CFPanel 版本检查、更新、重启恢复和历史 |
| `/api/settings/*`、`/api/panel-service` | 面板设置和平台支持的服务自启控制 |

路由配置中的 ingress 校验/预览、证书及凭据 multipart 导入、备份 ZIP 与更新日志接口由当前前端按需调用。请求字段以对应页面提交的 JSON 为准；错误响应统一包含 `{ "error": { "code", "message" } }`。

授权登录可提交 `{ "force": true }` 表示用户已明确确认重新授权。已有本机证书时，未显式确认的登录请求返回 `409 authorization_exists`；应优先调用 `refresh` 验证现有证书。重新授权不会撤销旧的云端授权凭据。

Token 授权请求提交 `{ "accountId": "...", "zoneId": "...", "token": "...", "force": false }`。Token 不会进入任务参数或日志；任务仅记录 Token 的 SHA-256 摘要。账户和区域 ID 必须是 32 位十六进制值，凭据通过 `cloudflared tunnel list` 核验。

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
