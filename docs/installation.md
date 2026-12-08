# 安装与平台说明

默认监听 `0.0.0.0:19119`，可通过运行机器的地址访问 `http://<server-ip>:19119`。一键脚本从 GitHub Releases 下载工作流打包的对应平台 ZIP，验证后安装，不下载源码、不在本机编译。命令中的 `main` 只是脚本来源；程序版本默认取最新已发布稳定版，也可显式指定。

## 自动下载源

从 `v0.4.0` 的安装脚本开始，内置 GitHub 直连、`gh-proxy.com`、`ghfast.top`、`ghproxy.net`、`ghproxy.icu`、`ghproxy.imciel.com`。每次安装先读取官方 GitHub API 的版本、目标包大小和 SHA-256，再用最多 256 字节的 checksum 文件测试各源响应耗时，按最低延迟优先下载。测速不是大文件吞吐测试，不保证最快源的实际下载速度。

Shell 并发测速，每源最多 5 秒；Windows 依次测速，每源最多 5 秒。下载每源最多 180 秒，失败、大小或 SHA-256 不符时删除暂存包并尝试下一个通过测速的源；全部失败不覆盖原程序。代理只用于传输，不能自行决定版本或可信摘要；测速文件也必须匹配官方元数据。官方 API 不可用、限流或缺少摘要时停止安装，不降级信任代理。脚本自身的 raw.githubusercontent.com 下载不在此加速范围内。

Windows/Termux 的隧道进程托管和 Termux pkg 管理从 `v0.2.0` 开始提供。一键脚本默认安装最新稳定版，`v0.1.0` 安装包不包含这些新功能。

## 支持的系统与架构

| 系统 | 安装包 | cloudflared | 服务与隧道 |
| --- | --- | --- | --- |
| Linux amd64 | `cfpanel-linux-amd64.zip` | 官方 Linux amd64 | 面板 systemd；隧道 process/systemd |
| Linux arm64 | `cfpanel-linux-arm64.zip` | 官方 Linux arm64 | 面板 systemd；隧道 process/systemd |
| Linux armv7 | `cfpanel-linux-armv7.zip` | 官方 Linux arm | 面板 systemd；隧道 process/systemd |
| Linux 386 | `cfpanel-linux-386.zip` | 官方 Linux 386 | 面板 systemd；隧道 process/systemd |
| Windows amd64 | `cfpanel-windows-amd64.zip` | 官方 Windows amd64 exe | 面板/隧道 process |
| Windows arm64 | `cfpanel-windows-arm64.zip` | 官方 Windows amd64 exe，需要 x64 仿真 | 面板/隧道 process |
| Termux arm64 | `cfpanel-android-arm64.zip` | Termux pkg 包 | 面板/隧道 process |
| macOS amd64 / arm64 | `cfpanel-darwin-*.zip` | 自动安装暂不支持 | 暂不支持 |

Windows 原生 ARM64 cloudflared 尚无官方发布资产；原生 ARM64 外部程序可在本地配置为只读，仍需通过 CLI 能力检测。Termux 安装包是 Android 原生程序，不能以 Linux arm64 包替代。当前没有 Windows 32 位或 Termux 32 位 CFPanel 安装包。

## Linux 与 Termux 一键安装

```sh
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh | sh
```

Linux 需要 `curl`、`unzip`、`sha256sum`、`jq`，缺少时先用发行版包管理器安装。Termux 在缺少依赖时通过 pkg 安装 `curl unzip coreutils jq`，不需要 root。

程序和公开文件默认保存在 Linux root 的 `/usr/local/lib/cfpanel`，普通用户及 Termux 的 `~/.local/lib/cfpanel`；已有安装目录会保留。Windows 默认在 `%LOCALAPPDATA%\CFPanel`。从当前安装脚本开始，系统命令入口如下，链接指向安装目录中的同一程序，不另建数据或启动第二个面板：

| 环境 | 命令入口 |
| --- | --- |
| Linux root | `/usr/local/bin/cfpanel` |
| Linux 普通用户 | `~/.local/bin/cfpanel` |
| Termux | `$PREFIX/bin/cfpanel` |

数据目录默认是 Linux root `/var/lib/cfpanel`；Linux 普通用户和 Termux 为 `${XDG_DATA_HOME:-$HOME/.local/share}/cfpanel`；Windows 为 `%LOCALAPPDATA%\CFPanel\data`。安装器将所选路径记录在安装目录的 `DATA_DIR` 中。Linux 普通用户若 `~/.local/bin` 不在当前 `PATH` 中，脚本会提示；可执行 `export PATH="$HOME/.local/bin:$PATH"` 后使用命令，或使用脚本输出的绝对路径。脚本不会修改用户 shell 配置。安装后命令会读取已记录的数据目录，无需重复输入：

```sh
cfpanel start
cfpanel status
cfpanel stop
```

指定版本及安装目录：

```sh
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh -o "$HOME/cfpanel-install.sh"
CFPANEL_VERSION=v0.5.0 CFPANEL_INSTALL_DIR="$HOME/apps/cfpanel" CFPANEL_BIN_DIR="$HOME/.local/bin" sh "$HOME/cfpanel-install.sh"
```

`CFPANEL_INSTALL_DIR` 指定程序/公开文件目录，`CFPANEL_BIN_DIR` 指定命令目录，均须为绝对路径。已存在的命令若不是指向本次安装的链接，脚本会停止并保留原文件；不要直接覆盖未知命令。

安装器下载并校验后才停止当前面板。Linux 上若 systemd 可用，会注册并 enable 面板服务，但不立即启动；systemd/权限/用户 linger 不可用时会说明原因，可手动启动。普通用户的用户级开机启动需要管理员允许 linger。前端“面板开机自启”只 enable/disable unit，不停止或启动当前面板；隧道自启仍是另一项设置。旧版安装目录 `data/` 和旧工作目录 `.cfpanel/` 在可识别时继续使用并提示，不会复制、移动、覆盖或重置 Token。新数据默认监听 `0.0.0.0:19119`，重复安装不会覆盖已有配置中的自定义监听地址。`--data-dir` 和 `CFPANEL_DATA_DIR` 可覆盖默认路径。

## Windows 一键安装

在 PowerShell 中执行：

```powershell
& ([scriptblock]::Create((Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.ps1).Content))
```

默认安装到 `%LOCALAPPDATA%\CFPanel`，程序为 `bin\cfpanel.exe`，数据目录为 `%LOCALAPPDATA%\CFPanel\data`。脚本将 `bin` 加入当前 PowerShell 会话和用户持久 `PATH`，重复安装不会重复添加，不修改机器 `PATH`。当前会话可直接使用 `cfpanel`；其他已打开的终端需重新载入环境。启动和停止：

```powershell
cfpanel start
cfpanel stop
```

指定版本与目录：

```powershell
& ([scriptblock]::Create((Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.ps1).Content)) -Version v0.5.0 -InstallDir 'C:\Apps\CFPanel'
```

脚本检查 ZIP 文件列表和 SHA-256，不要求管理员权限，不注册 Windows 系统服务；失败时不会用未校验文件覆盖已安装程序。安装器在程序目录记录数据路径，更新和卸载沿用该路径。

## 更新与卸载

同一脚本支持安装、更新、卸载，默认动作是安装。更新需已安装 CFPanel；不把“未安装”当更新成功。

Linux/Termux 更新最新稳定版：

```sh
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh | sh -s -- update
```

Linux/Termux 卸载：

```sh
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh | sh -s -- uninstall
```

若已经保存安装脚本，可直接执行 `sh "$HOME/cfpanel-install.sh" uninstall`。卸载动作不查询 GitHub API、不下载安装包、不安装依赖；上面的 curl 仅下载脚本自身。

自定义安装、命令或数据目录时，传入原目录。指定版本更新示例：

```sh
CFPANEL_VERSION=v0.5.0 CFPANEL_INSTALL_DIR="$HOME/apps/cfpanel" CFPANEL_BIN_DIR="$HOME/.local/bin" CFPANEL_DATA_DIR="$HOME/apps/cfpanel/data" sh "$HOME/cfpanel-install.sh" update
CFPANEL_INSTALL_DIR="$HOME/apps/cfpanel" CFPANEL_BIN_DIR="$HOME/.local/bin" CFPANEL_DATA_DIR="$HOME/apps/cfpanel/data" sh "$HOME/cfpanel-install.sh" uninstall
```

Windows：

```powershell
$installer = [scriptblock]::Create((Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.ps1).Content)
& $installer -Action Update
& $installer -Action Uninstall
```

自定义目录用 `-InstallDir 'C:\Apps\CFPanel' -DataDir 'C:\Apps\CFPanel\data'`；指定版本更新同时使用 `-Version v0.4.1`。Windows 卸载仅移除匹配 bin 的当前会话/用户 PATH 项，保留其他 PATH 内容。

更新和卸载按安装目录的 `DATA_DIR` 记录定位数据，不扫描其他实例；首次升级旧版时识别旧 `data/` 并保留该目录。需要迁移到新位置时，停止服务并自行备份/复制验证后，通过 `CFPANEL_DATA_DIR` / `-DataDir` 显式指定，程序不会自动搬动含有绝对路径的隧道配置。`v0.5.0` 的[备份管理](usage.md#备份管理)可转移设置与隧道凭据并重建路径，但不搬迁数据目录、认证或服务注册。脚本通过该目录的本机 CLI 停止已登记的面板；停止或实例身份无法确认时拒绝替换/删除。Linux 卸载会停用并移除与本数据目录身份匹配的 CFPanel unit；其他服务配置和独立隧道 unit 不会修改。

更新先下载、校验和解包，再停止面板，下载失败不会停止旧服务。已注册且更新前正在运行的 Linux 面板会在替换后通过 systemd 恢复；其他情形输出启动命令，不主动启动。process 隧道随面板关闭，重新启动后仅按原自启策略恢复，非自启隧道需自行启动。

卸载保留所有数据、管理 Token、Cloudflare 凭证和其他自定义文件，不删除远端隧道、不卸载 cloudflared，也不停止独立 systemd 隧道。匹配的程序/公开文件和命令入口会被移除，未知命令或文件不删除；重复卸载可安全执行。这里没有清除数据选项。

## 更新备份维护

旧版因 `CFPanel data backup storage is full` 拒绝自更新时，不能仅刷新页面重试。可下载新版维护程序，仅归档较早的已完成更新数据备份，然后返回原面板继续更新：

```sh
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh | sh -s -- repair-updates
```

此入口从 Releases 获取 v0.30.0 或更新版本，沿用安装器的源测速、回退与官方摘要校验。下载完成后才停止面板，归档后重启原版本；旧二进制与配置不替换。process 模式隧道随面板停止，重新启动仅按原自启策略恢复，非自启隧道需自行启动。

自定义部署需传入原目录，避免指向其他安装：

```sh
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh | CFPANEL_INSTALL_DIR=/path/to/install CFPANEL_BIN_DIR=/path/to/bin CFPANEL_DATA_DIR=/path/to/data sh -s -- repair-updates
```

Windows 使用 `install.ps1 -Action Repair-Updates`，原自定义目录通过 `-InstallDir`、`-DataDir` 指定。手动下载新版程序时，可先停止旧面板，再执行 `新版程序 --data-dir 原目录 update-backups archive`，然后用原程序启动。

归档移动到原数据目录下 `updates/cfpanel/archive/`，不会删除内容或更改“备份管理”的 ZIP。当前更新、恢复引用及无法确认已结束的备份不移动；若仍有未决恢复，先完成恢复，不直接清空 `updates/`。

## Termux 的 cloudflared

从 `v0.2.0` 开始，默认 managed 模式会检测 `$PREFIX/bin/cloudflared`。可在面板中明确安装，也可先在终端执行：

```sh
pkg install cloudflared
```

更新由 Termux 软件源提供，面板不会运行 `pkg upgrade` 来升级其他软件。终端手动更新、重装或修复前，先停止面板及本机隧道。若软件源不可用，先使用 Termux 自身的源管理功能修复后再检查更新。

Android 可能限制后台进程，可按设备情况关闭 Termux 电池优化；Termux 不注册 systemd 或 Android 开机服务。面板 Web 自更新目前仍仅支持 Linux amd64/arm64；Windows/Termux 可使用上述脚本更新动作或手动替换安装包。

## 验证范围

Windows 支持通过 PE 检测测试、API/UI 隔离测试及 amd64/arm64 交叉编译验证，尚未进行 Windows 实机完整流程验收。Termux 包管理使用隔离命令模拟验证安装、更新和失败恢复，不在用户环境中安装或升级测试包。真实 Cloudflare 账户的完整操作仍需部署环境验收。
