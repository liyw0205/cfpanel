# CFPanel

CFPanel 是自托管的 Cloudflare Tunnel Web 管理面板，提供 Cloudflare 浏览器授权、隧道创建与配置、启动与停止、删除，以及 `cloudflared` 二进制的下载和更新。

默认监听 `0.0.0.0:19119`。运行状态与凭据保存在进程工作目录下的 `.cfpanel/`，可通过 `--data-dir` 指定其他目录。首次启动时，使用服务输出的一次性初始化码设置管理 Token；面板登录与 Cloudflare 授权相互独立。

## 安装

从 [GitHub Releases](https://github.com/liyw0205/cfpanel/releases) 下载适合系统和架构的 ZIP 安装包及对应的 `.sha256` 文件。Linux amd64 示例：

```sh
sha256sum --check cfpanel-linux-amd64.zip.sha256
unzip cfpanel-linux-amd64.zip -d cfpanel
cd cfpanel
./bin/cfpanel serve
```

安装包已内嵌前端，运行时不需要 Go 或 Node.js。其他架构选择相应文件，Windows 使用 `bin/cfpanel.exe`。

## 构建

需要 Go 1.26.11 或更新版本，以及 Node.js 24。在 Termux 中构建时，需要满足相同版本要求的 Android 原生 Go 工具链。

```sh
sh scripts/check.sh
go build -o build/cfpanel ./cmd/cfpanel
```

检查脚本按照锁文件安装前端依赖，执行类型检查与前端构建，然后在本地运行 Go 测试和 `go vet`。发布 tag 前须先通过这些本地检查。

使用 `scripts/build-packages.sh` 生成 Linux 安装包，产物放在被 Git 忽略的 `build/release/` 目录中。安装包仅包含 CFPanel 程序、版本信息、公开说明和许可证声明，不包含本地开发方案、运行数据或凭据。

推送版本 tag 后，工作流将构建 Linux（amd64、arm64、armv7、386）、Android/Termux（arm64）、Windows（amd64、arm64）和 macOS（amd64、arm64）安装包，并发布 SHA-256 校验文件及 GitHub 自动生成的更新日志。面板自更新目前仅支持 Linux amd64/arm64，其他平台使用手动下载的安装包。GitHub Actions 只负责构建和发布，测试在本地执行。

## 运行

```sh
./build/cfpanel serve
./build/cfpanel auth setup-code
```

在另一个终端中，从同一工作目录执行第二条命令获取初始化码。访问 `http://127.0.0.1:19119`，设置面板管理 Token，然后单独完成 Cloudflare 浏览器授权。下载和更新都需要明确操作，打开面板不会自动安装或替换二进制。

## 使用说明

首次配置、Cloudflare 授权、隧道管理和更新操作见 [中文使用文档](https://github.com/liyw0205/cfpanel/blob/main/docs/README.md)。

## 版本状态

首个版本为 `v0.1.0`，发布内容见 [更新日志](https://github.com/liyw0205/cfpanel/blob/main/docs/releases/v0.1.0.md)。本地 Go 测试与浏览器测试覆盖认证、隧道操作、迁移恢复、下载校验和更新回滚。面板更新会核验新程序内嵌的 HTML 和静态资源，再确认替换成功。

这是早期版本，真实 Cloudflare 账户的完整流程和 systemd 实机行为尚未验收。默认使用 process 模式，先用测试隧道确认部署环境中的运行效果。

## 界面参考

- [StyleKit Neumorphism](https://www.stylekit.top/zh/styles/neumorphism)：管理界面的视觉参考。
