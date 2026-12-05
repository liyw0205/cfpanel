# CFPanel

CFPanel 是自托管的 Cloudflare Tunnel Web 管理面板，提供 Cloudflare 浏览器授权、隧道创建与配置、启动与停止、删除，以及 `cloudflared` 二进制的下载和更新。

默认监听 `0.0.0.0:19119`。运行状态与凭据保存在进程工作目录下的 `.cfpanel/`，可通过 `--data-dir` 指定其他目录。首次打开面板时，直接设置并确认管理 Token；面板登录与 Cloudflare 授权相互独立。

## 安装

### 一键脚本

Linux 和 Termux：

```sh
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh | sh
```

Windows PowerShell：

```powershell
& ([scriptblock]::Create((Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.ps1).Content))
```

脚本自动选择系统和架构，从 GitHub Releases 下载工作流打包的最新稳定版 ZIP，不下载源码、不在本机编译。内置官方直连及五个加速源，自动测速，优先使用最低延迟的可用源；下载或校验失败时依次切换。版本、大小和 SHA-256 以官方 GitHub API 元数据为准，不信任代理自行提供的摘要。Linux 需 `curl`、`unzip`、`sha256sum`、`jq`，Termux 可自动补齐依赖。

命令中的 `main` 仅表示安装脚本来源，不是程序下载版本。程序和公开文件保存在 Linux/Termux 的 `~/.local/share/cfpanel`、Windows 的 `%LOCALAPPDATA%\CFPanel`。Linux root 在 `/usr/local/bin`、普通用户在 `~/.local/bin`、Termux 在 `$PREFIX/bin` 创建 `cfpanel` 命令链接；Windows 将安装目录的 `bin` 加入当前会话和用户 `PATH`。不自动启动、不设置 Token，也不覆盖数据目录；安装完成后会输出启动命令及默认监听 `0.0.0.0:19119`。重复安装前先停止 CFPanel。

指定版本、自定义目录、依赖及 Termux 安装方式见 [安装与平台说明](https://github.com/liyw0205/cfpanel/blob/main/docs/installation.md)。Windows/Termux 的隧道进程托管和 Termux pkg 管理已包含在 `v0.2.0`；一键脚本默认安装最新稳定版 Release。

### 更新与卸载

Linux 和 Termux：

```sh
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh | sh -s -- update
curl -fsSL https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.sh | sh -s -- uninstall
```

Windows PowerShell：

```powershell
& ([scriptblock]::Create((Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.ps1).Content)) -Action Update
& ([scriptblock]::Create((Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/liyw0205/cfpanel/main/scripts/install.ps1).Content)) -Action Uninstall
```

更新先校验下载，再停止安装目录 `data/` 中已登记的面板并替换程序，完成后按输出命令手动启动。卸载只移除程序、公开文件及匹配的命令入口/PATH，不删除数据、凭证、cloudflared 或远端隧道。自定义安装/数据目录须传入原目录参数，详情见 [更新与卸载](docs/installation.md#更新与卸载)。

### 手动安装

从 [GitHub Releases](https://github.com/liyw0205/cfpanel/releases) 下载适合系统和架构的 ZIP 安装包及对应的 `.sha256` 文件。Linux amd64 示例：

```sh
sha256sum --check cfpanel-linux-amd64.zip.sha256
unzip cfpanel-linux-amd64.zip -d cfpanel
cd cfpanel
./bin/cfpanel serve
```

安装包已内嵌前端，运行时不需要 Go 或 Node.js。其他架构选择相应文件，Windows 使用 `bin/cfpanel.exe`。

## 支持的系统

以下为当前版本的 `cloudflared` 管理与隧道 process 模式支持，不代表所有平台均支持面板自更新：

| 系统 | CFPanel 安装包架构 | cloudflared 安装与更新 |
| --- | --- | --- |
| Linux | amd64、arm64、armv7、386 | 官方 Linux 二进制 |
| Windows | amd64、arm64 | 官方 x64 exe；ARM64 需 x64 仿真 |
| Termux / Android | arm64 | `pkg install cloudflared`，更新来自 Termux 软件源 |
| macOS | amd64、arm64 | 仅提供 CFPanel 安装包，完整隧道托管暂不支持 |

Windows 和 Termux 使用进程托管，不使用 systemd。官方目前没有 Windows 原生 ARM64 cloudflared；Windows ARM64 会执行能力检查，缺少 x64 仿真时不能运行。Termux 不使用官方 Linux 二进制，也不使用 GitHub 历史版本或下载代理源。

## 构建

需要 Go 1.26.11 或更新版本，以及 Node.js 24。在 Termux 中构建时，需要满足相同版本要求的 Android 原生 Go 工具链。

```sh
sh scripts/check.sh
go build -o build/cfpanel ./cmd/cfpanel
```

检查脚本按照锁文件安装前端依赖，执行类型检查与前端构建，然后在本地运行 Go 测试和 `go vet`。发布 tag 前须先通过这些本地检查。

使用 `scripts/build-packages.sh` 生成 Linux 安装包，产物放在被 Git 忽略的 `build/release/` 目录中。安装包仅包含 CFPanel 程序、版本信息、公开说明和许可证声明，不包含本地开发方案、运行数据或凭据。

推送版本 tag 后，工作流将构建 Linux（amd64、arm64、armv7、386）、Android/Termux（arm64）、Windows（amd64、arm64）和 macOS（amd64、arm64）安装包，并发布 SHA-256 校验文件及中文更新日志；没有对应版本说明时才使用 GitHub 自动生成日志。面板自更新目前仅支持 Linux amd64/arm64，其他平台使用手动下载的安装包。GitHub Actions 只负责构建和发布，测试在本地执行。

## 运行

```sh
./build/cfpanel serve
```

默认监听 `0.0.0.0:19119`，通过 `http://<server-ip>:19119` 访问面板，其中 `<server-ip>` 为运行 CFPanel 的机器地址。设置至少 8 个字符、最多 128 字节的管理 Token，然后单独完成 Cloudflare 浏览器授权。下载和更新都需要明确操作，打开面板不会自动安装或替换二进制。

## 使用说明

首次配置、Cloudflare 授权、隧道管理和更新操作见 [中文使用文档](https://github.com/liyw0205/cfpanel/blob/main/docs/README.md)。

## 版本状态

当前版本为 `v0.4.1`，发布内容见 [更新日志](https://github.com/liyw0205/cfpanel/blob/main/docs/releases/v0.4.1.md)。本版完善 Linux、Termux、Windows 的系统命令安装入口，补充更新/保留数据卸载，统一默认监听提示为 `0.0.0.0:19119`；保留自动下载源选择、校验失败回退及 [API 文档](docs/api.md)。历史版本保留原安装包和说明。本地 Go 测试与浏览器测试覆盖认证、隧道操作、迁移恢复、下载校验和更新回滚。面板更新会核验新程序内嵌的 HTML 和静态资源，再确认替换成功。

这是早期版本，真实 Cloudflare 账户的完整流程和 systemd 实机行为尚未验收。默认使用 process 模式，先用测试隧道确认部署环境中的运行效果。

## 界面参考

- [StyleKit Neumorphism](https://www.stylekit.top/zh/styles/neumorphism)：管理界面的视觉参考。
