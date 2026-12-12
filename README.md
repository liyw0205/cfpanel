# CFPanel

CFPanel 是自托管的 Cloudflare Tunnel Web 管理面板。可通过 Cloudflare 浏览器授权、导入 `cert.pem` 或使用 Cloudflare API Token 管理隧道，可创建、配置、启动、停止和删除隧道，并使用 `cloudflared` 为指定隧道设置域名路由。

面板提供 `cloudflared` 安装与更新、CFPanel 在线更新、配置备份恢复和操作日志。默认监听 `0.0.0.0:19119`。首次打开时设置面板管理 Token；它只用于登录面板，与 Cloudflare 证书授权分开。

隧道配置支持单源站和多规则 ingress，以及 HTTP Host、TLS SNI、证书校验和连接超时设置。详情浮窗可按需检测源站 DNS、TCP、TLS 和 HTTP 连通情况，结果也保存在日志中。

多规则支持可视化服务与路径匹配、复制和排序，并保留手动字段及 YAML 导入。代理模式可快速转发现有 HTTP/SOCKS5 服务；详情提供客户端连接命令，不自动安装代理，也不支持 UDP。

本机隧道支持最近 10 份配置历史、差异比较、回滚及独立 ZIP 导出与选择恢复。远程管理隧道可导入运行 Token 接管连接器，并读取和编辑 Cloudflare 云端 ingress；本机 ingress 还支持自定义 CA、TCP、SSH 和 Unix socket 源站。

创建时可选择本机或云端管理。云端管理隧道也可单独调整本机显示名、连接协议和自启策略。详情提供连接器明细、本机请求与 QUIC 流量趋势；断连及恢复事件可在通知浮窗和日志中查看。

API Token 仅作为 Cloudflare Tunnel 授权凭据使用；面板不提供全局 API Token 配置、通用 DNS 区域/记录管理或 Workers/Pages 管理。

## 安装

### Linux 与 Termux

```sh
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh | sh
```

### Windows PowerShell

```powershell
& ([scriptblock]::Create((Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.ps1).Content))
```

安装脚本从 GitHub Releases 获取对应平台 ZIP，校验官方版本、文件大小及 SHA-256，并在下载失败时尝试其他可用下载源。更新和卸载命令、数据目录及平台细节见[安装与平台说明](docs/installation.md)。

## 支持的平台

| 系统 | CFPanel 安装包 | cloudflared |
| --- | --- | --- |
| Linux amd64、arm64、armv7、386 | 支持 | 官方对应架构 |
| Windows amd64、arm64 | 支持 | 官方 Windows amd64；ARM64 使用 x64 仿真 |
| Termux arm64 | Android arm64 包 | 通过 `pkg install cloudflared` 管理 |
| macOS | 可从源码构建 | 面板暂不提供自动安装包 |

Linux 安装支持 systemd 面板服务与可配置的隧道自启。Windows 和 Termux 使用进程模式。完整平台说明见[安装文档](docs/installation.md#支持的系统与架构)。

## 构建与运行

环境要求：Go 1.26.11+、Node.js 24+ 和 npm。

```sh
cd web
npm ci
npm run build
cd ..
go build -o cfpanel ./cmd/cfpanel
./cfpanel serve
```

开发检查：

```sh
./scripts/check.sh
```

启动后访问 `http://<server-ip>:19119`。运行数据按系统保存在 `/var/lib/cfpanel`、`${XDG_DATA_HOME:-$HOME/.local/share}/cfpanel` 或 `%LOCALAPPDATA%\CFPanel\data`；可通过 `--data-dir` 或 `CFPANEL_DATA_DIR` 指定其他目录。程序不会自动迁移已有数据。

## 使用文档

- [首次配置与面板认证](docs/usage.md#首次配置与登录)
- [Cloudflare 证书授权](docs/usage.md#cloudflare-授权)
- [隧道管理](docs/usage.md#隧道管理)
- [HTTP/SOCKS5 代理模式](docs/usage.md#代理模式与客户端访问)
- [配置备份](docs/usage.md#备份管理)
- [cloudflared 与面板更新](docs/usage.md#下载与更新)
- [运行数据与自启](docs/usage.md#运行与数据)
- [API 接口](docs/api.md)

## License

MIT，见 [LICENSE](LICENSE)。
