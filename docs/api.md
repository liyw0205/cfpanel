# CFPanel 概览 API

从 `v0.3.0` 开始提供 `GET /api/overview`。使用面板登录后的会话 Cookie，未登录返回 `401`；该接口只读，响应包含 `Cache-Control: no-store`。管理 Token 不是 Cloudflare API Token，也不是此接口的 Bearer Token。

在已登录的同源页面中读取：

```js
const response = await fetch('/api/overview', { credentials: 'same-origin' });
if (!response.ok) throw new Error(`HTTP ${response.status}`);
const overview = await response.json();
```

## 返回内容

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
