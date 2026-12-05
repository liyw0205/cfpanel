# 安装与平台说明

默认 Web 端口为 `19119`。一键脚本从 GitHub Releases 下载工作流打包的对应平台 ZIP，验证后安装，不下载源码、不在本机编译。命令中的 `main` 只是脚本来源；程序版本默认取最新已发布稳定版，也可显式指定。

## 自动下载源

从 `v0.4.0` 的安装脚本开始，内置 GitHub 直连、`gh-proxy.com`、`ghfast.top`、`ghproxy.net`、`ghproxy.icu`、`ghproxy.imciel.com`。每次安装先读取官方 GitHub API 的版本、目标包大小和 SHA-256，再用最多 256 字节的 checksum 文件测试各源响应耗时，按最低延迟优先下载。测速不是大文件吞吐测试，不保证最快源的实际下载速度。

Shell 并发测速，每源最多 5 秒；Windows 依次测速，每源最多 5 秒。下载每源最多 180 秒，失败、大小或 SHA-256 不符时删除暂存包并尝试下一个通过测速的源；全部失败不覆盖原程序。代理只用于传输，不能自行决定版本或可信摘要；测速文件也必须匹配官方元数据。官方 API 不可用、限流或缺少摘要时停止安装，不降级信任代理。脚本自身的 raw.githubusercontent.com 下载不在此加速范围内。

Windows/Termux 的隧道进程托管和 Termux pkg 管理从 `v0.2.0` 开始提供。一键脚本默认安装最新稳定版，`v0.1.0` 安装包不包含这些新功能。

## 支持的系统与架构

| 系统 | 安装包 | cloudflared | 隧道托管 |
| --- | --- | --- | --- |
| Linux amd64 | `cfpanel-linux-amd64.zip` | 官方 Linux amd64 | process；可配置 systemd |
| Linux arm64 | `cfpanel-linux-arm64.zip` | 官方 Linux arm64 | process；可配置 systemd |
| Linux armv7 | `cfpanel-linux-armv7.zip` | 官方 Linux arm | process；可配置 systemd |
| Linux 386 | `cfpanel-linux-386.zip` | 官方 Linux 386 | process；可配置 systemd |
| Windows amd64 | `cfpanel-windows-amd64.zip` | 官方 Windows amd64 exe | process |
| Windows arm64 | `cfpanel-windows-arm64.zip` | 官方 Windows amd64 exe，需要 x64 仿真 | process |
| Termux arm64 | `cfpanel-android-arm64.zip` | Termux pkg 包 | process |
| macOS amd64 / arm64 | `cfpanel-darwin-*.zip` | 自动安装暂不支持 | 暂不支持 |

Windows 原生 ARM64 cloudflared 尚无官方发布资产；原生 ARM64 外部程序可在本地配置为只读，仍需通过 CLI 能力检测。Termux 安装包是 Android 原生程序，不能以 Linux arm64 包替代。当前没有 Windows 32 位或 Termux 32 位 CFPanel 安装包。

## Linux 与 Termux 一键安装

```sh
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh | sh
```

Linux 需要 `curl`、`unzip`、`sha256sum`、`jq`，缺少时先用发行版包管理器安装。Termux 在缺少依赖时通过 pkg 安装 `curl unzip coreutils jq`，不需要 root。

默认安装到 `~/.local/share/cfpanel`，建议使用同一数据目录启动和管理：

```sh
"$HOME/.local/share/cfpanel/bin/cfpanel" --data-dir "$HOME/.local/share/cfpanel/data" start
"$HOME/.local/share/cfpanel/bin/cfpanel" --data-dir "$HOME/.local/share/cfpanel/data" status
"$HOME/.local/share/cfpanel/bin/cfpanel" --data-dir "$HOME/.local/share/cfpanel/data" stop
```

指定版本及安装目录：

```sh
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh -o "$HOME/cfpanel-install.sh"
CFPANEL_VERSION=v0.4.0 CFPANEL_INSTALL_DIR="$HOME/apps/cfpanel" sh "$HOME/cfpanel-install.sh"
```

重复安装前停止服务。脚本只安装程序与公开文件，保留 `data/`，不自动启动、授权或修改管理 Token。默认数据目录仍是启动工作目录下的 `.cfpanel/`；上面的 `--data-dir` 是显式指定，不是改变默认值。

## Windows 一键安装

在 PowerShell 中执行：

```powershell
& ([scriptblock]::Create((Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.ps1).Content))
```

默认安装到 `%LOCALAPPDATA%\CFPanel`。启动和停止：

```powershell
& "$env:LOCALAPPDATA\CFPanel\bin\cfpanel.exe" --data-dir "$env:LOCALAPPDATA\CFPanel\data" start
& "$env:LOCALAPPDATA\CFPanel\bin\cfpanel.exe" --data-dir "$env:LOCALAPPDATA\CFPanel\data" stop
```

指定版本与目录：

```powershell
& ([scriptblock]::Create((Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.ps1).Content)) -Version v0.4.0 -InstallDir 'C:\Apps\CFPanel'
```

脚本检查 ZIP 文件列表和 SHA-256，不要求管理员权限，不注册 Windows 系统服务。更新前先停止 CFPanel；失败时不会用未校验文件覆盖已安装程序。

## Termux 的 cloudflared

从 `v0.2.0` 开始，默认 managed 模式会检测 `$PREFIX/bin/cloudflared`。可在面板中明确安装，也可先在终端执行：

```sh
pkg install cloudflared
```

更新由 Termux 软件源提供，面板不会运行 `pkg upgrade` 来升级其他软件。终端手动更新、重装或修复前，先停止面板及本机隧道。若软件源不可用，先使用 Termux 自身的源管理功能修复后再检查更新。

Android 可能限制后台进程，可按设备情况关闭 Termux 电池优化。这里的“随面板启动”不承诺 Android 开机自启。面板自更新目前仍仅支持 Linux amd64/arm64，Windows/Termux 更新 CFPanel 需停止服务后重新运行安装脚本或手动替换安装包。

## 验证范围

Windows 支持通过 PE 检测测试、API/UI 隔离测试及 amd64/arm64 交叉编译验证，尚未进行 Windows 实机完整流程验收。Termux 包管理使用隔离命令模拟验证安装、更新和失败恢复，不在用户环境中安装或升级测试包。真实 Cloudflare 账户的完整操作仍需部署环境验收。
