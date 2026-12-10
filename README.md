# CFPanel

CFPanel 是自托管的 Cloudflare Tunnel Web 管理面板，提供 Cloudflare 浏览器授权、隧道创建与配置（单源站或多规则 ingress）、启动与停止、删除、已有 DNS 域名同步、配置备份恢复，以及 `cloudflared` 二进制的下载和更新。

隧道、授权、cloudflared 安装、面板更新和备份的操作记录集中在“日志”页，按类型区分，可搜索和筛选状态，并展开查看结果 JSON；任务取消、创建恢复与本地清理也在日志中处理。重要变更通过吐司提示结果，普通 DNS 刷新静默更新列表并记入日志，不显示任务列表和原始 JSON。历史更新失败或回滚不会常驻更新页，最近 50 次面板更新记录可在日志中查看。

默认监听 `0.0.0.0:19119`。运行状态与凭据按系统保存在 Linux root 的 `/var/lib/cfpanel`、Linux 普通用户和 Termux 的 `${XDG_DATA_HOME:-$HOME/.local/share}/cfpanel`、Windows 的 `%LOCALAPPDATA%\CFPanel\data`；可通过 `--data-dir` 或 `CFPANEL_DATA_DIR` 覆盖。旧安装目录会继续使用，不会静默搬动隧道配置。首次打开面板时，直接设置并确认管理 Token；面板登录与 Cloudflare 授权相互独立。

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

命令中的 `main` 仅表示安装脚本来源，不是程序下载版本。程序和公开文件保存在 Linux root 的 `/usr/local/lib/cfpanel`、普通用户和 Termux 的 `~/.local/lib/cfpanel`、Windows 的 `%LOCALAPPDATA%\CFPanel`。Linux root 在 `/usr/local/bin`、普通用户在 `~/.local/bin`、Termux 在 `$PREFIX/bin` 创建 `cfpanel` 命令链接；Windows 将安装目录的 `bin` 加入当前会话和用户 `PATH`。Linux 安装时会尝试注册并启用面板 systemd 服务，但不会立即启动；若主机没有 systemd 或权限不足，仍可手动启动。前端“面板开机自启”只切换 systemd enable 状态，不会启停当前面板。安装不设置 Token，也不覆盖旧数据；安装完成后会输出启动命令及默认监听 `0.0.0.0:19119`。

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

更新先校验下载，再停止登记的数据目录中的面板并替换程序；Linux 上更新前正在运行且已注册的面板会通过 systemd 恢复运行，其他情况按输出命令手动启动。卸载只移除程序、公开文件、匹配的命令入口/PATH 和本项目登记的 Linux 面板 unit，不删除数据、凭证、cloudflared 或远端隧道。自定义安装/数据目录须传入原目录参数，详情见 [更新与卸载](docs/installation.md#更新与卸载)。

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

Linux 的面板服务使用 systemd（root 安装为系统级，普通用户安装为用户级）；隧道仍可独立使用进程托管或现有隧道 systemd 配置。Windows 和 Termux 不注册面板 systemd 服务，隧道使用进程托管。官方目前没有 Windows 原生 ARM64 cloudflared；Windows ARM64 会执行能力检查，缺少 x64 仿真时不能运行。Termux 不使用官方 Linux 二进制，也不使用 GitHub 历史版本或下载代理源。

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

首次配置、Cloudflare 授权、隧道管理、备份恢复和更新操作见 [中文使用文档](https://github.com/liyw0205/cfpanel/blob/main/docs/README.md)。版本和下载源使用独立浮窗，六个下载源可批量测速并按延迟排序。备份管理最多保留 5 份 ZIP，支持创建、上传保存，以及从列表下载、恢复和删除；恢复前须停止本机隧道并关闭其自启。

## 版本状态

源码构建支持 Wrangler `vars` 普通文本和 JSON 变量，Worker 新建和更新需明确勾选载入，默认只载入代码。Pages 在匹配来源的环境配置页主动读取变量草稿，再单独确认保存；含 JSON 的源码配置整体拒绝，不转为文本。保留未列出的变量、Secret 和其他绑定，类型冲突不部分载入。Worker 可新建、替换或删除已支持的 JSON 变量，原值默认隐藏并保留，大整数不转换精度。变量来源只记录名称、类型和值摘要，使用 config45 / Worker23 / Pages20，详情见[源码变量草稿](docs/usage.md#源码变量草稿)。

源码构建支持识别 Wrangler 的 KV、D1、R2 资源绑定。Worker 新建和更新需明确勾选载入资源草稿；Pages 在对应生产或预览环境的配置页载入，再单独确认保存。未列出的绑定保留，同名冲突或只读配置阻止整套载入，不自动创建资源或迁移数据。带资源配置的来源记录使用 config44 / Worker22 / Pages19，详见[源码资源绑定](docs/usage.md#源码资源绑定)。

源码构建还支持 Wrangler Durable Objects 绑定，Worker 明确勾选后按当前账号的脚本和类名匹配唯一命名空间，保留未列出的绑定。缺失、歧义、旧式目标环境或同名冲突时整套草稿不变；可复用手动明确配置的新 SQLite 类，不自动创建类或迁移数据。非空 DO 来源使用 config46 / Worker24，详见[源码 DO 绑定](docs/usage.md#源码-do-绑定)。

v0.30.0 自动归档较早的已完成更新数据备份，不删除备份内容。旧版因八份更新备份积满无法升级时，先运行 [repair-updates 维护入口](docs/installation.md#更新备份维护)，再返回原面板更新；维护入口不替换旧程序或迁移配置。

应用管理提供 [Cloudflare Queues](docs/usage.md#cloudflare-queues) 浮窗，支持队列新建、投递设置、暂停/恢复、安全删除，以及 Worker/HTTP 拉取消费者创建、完整配置替换和解除。消费者列表独立加载，支持死信队列、重试、批量、等待、可见性和并发配置；未知结果只读核验，不重复提交。Worker 队列生产者绑定支持添加、更换、解除、默认或0至86400秒投递延迟覆盖和历史草稿，Wrangler 生产者配置可明确载入部署草稿。Worker 详情的“队列消费者”可读取关联与源码配置，核对当前账号目标后单独载入消费者草稿，不随部署自动创建或替换。消费者源码记录使用 config41 / Worker20，消费者操作使用 config40，队列操作使用 config39，生产者绑定使用 config38 / Worker19，新增延迟意图或来源使用 config43 / Worker21；记录纳入配置备份，不包含消息。

应用列表已修复 Pages 分页参数超限导致的 Token 验证和项目读取失败。Workers 保存验证与刷新使用同一策略，新列表首次返回 `10000` 或明确不支持时，用同一 Token 和账号读取旧 Scripts 接口，成功后标明兼容列表仅含已部署脚本。无需重新生成 Token，升级后直接刷新；页面独立 Token 仍优先于全局。Cloudflare 账号级、用户级 Token 均可填写，面板“全局 Token”只是共享配置，不是 Global API Key，也不授予云端权限。

当前版本为 `v0.74.0`，发布说明见 [更新日志](docs/releases/v0.74.0.md)。授权页配置全局 Cloudflare API Token，并勾选 DNS、Pages、Workers 的适用范围；部分范围缺少读取权限时保存可用范围、取消无权限项并提示，验证失败保留输入与原有配置。对应页面分别配置独立 Token，启用时覆盖、关闭时保留值并回退全局，空值不可启用。旧 Token 配置兼容保留。应用管理可发现 Workers/Pages、读取 Worker 配置、核对指纹后接管已有 Worker，也可新建和更新单文件或多模块 ES Module Worker、管理普通变量与 Secret、新建 KV/D1/R2 并绑定资源，以及管理自定义域名、区域路由和 workers.dev 访问。多模块支持文件、目录与 ZIP 导入，保留文本、Wasm 和二进制模块；资源绑定支持添加、更换和解除，保留资源及数据。路由支持新增、修改和删除，workers.dev 与版本预览分别开关。远端 Worker 删除提供关联预览、名称确认和数据保护；删除前保存快照，默认解除其域名和路由后删除，部分完成可只读核验或确认继续未提交步骤，当前支持完整核对的单 production 环境。写入后回读核验，未知结果不重复提交。云端部署页可查看近期版本与流量，名称确认后原生回滚，并只读核验未知结果；Secret 不兼容需再次明确确认。回滚不恢复资源数据、域名路由及非版本化设置，当前部署不同于最新上传版本时可主动读取固定部署版本编辑，分流部署仍保持只读。修改和删除前合并保留最近 10 份源码及可回读配置快照，支持历史查看、ZIP 下载和 ES Module 历史代码草稿，可明确勾选同时载入普通变量、服务、队列及 DO 绑定、兼容配置及支持的脚本设置，类型冲突保留当前值；编辑器支持单独修改兼容日期和标记，以及 Logpush、标签、Tail Consumer、Streaming Tail Consumer 和完整 Observability 配置，未修改字段保持当前值；已删除 Worker 仍可在应用列表历史入口查找，不包含 Secret 原值、静态资产文件及资源数据。

Observability 可管理启用、采样、查询参数隐藏，以及 Agent、问题检测、日志和请求跟踪的已支持字段。通过“保留 / 设置 / 重置为 null”区分未设置、`null`、`false` 和 `0`，历史草稿保留相同状态；未知字段整组只读，不影响其他设置。固定版本更新通过独立脚本设置 PATCH 写入，完整回读确认成功；扩展或可空配置使用 config51 / Worker28 及备份保护。详见 [Worker 脚本设置](docs/usage.md#worker-脚本设置)。

已接管 Worker 可在历史页手动保存代码、可回读配置、Cron、域名、路由和 workers.dev 的组合快照，保存完成自动刷新列表，任务在应用日志查看。固定 Module 同时保留当前已部署版本及源码映射，经典脚本保留原格式；只读核对后保存，不修改云端。详情与 ZIP 支持安全关联投影，未知字段和旧式路由保持只读；合计保留最近 10 份，首次保存使用 config52 / history5。完整组合恢复尚未开放，详见 [历史快照](docs/usage.md#应用管理)。

组合快照支持按需“对比当前配置”，覆盖代码、独立源码映射、脚本配置与绑定、Cron、域名、区域路由和 workers.dev；支持范围筛选及分页、关闭取消读取。仅显示安全摘要，不返回普通变量值、Secret、源码或未知原值，不写云端或管理记录。同名重建、静态资产缺失及区域/域名/路由冲突明确提示，预览不是恢复授权，不自动恢复配置。

固定版本编辑支持保留、替换或明确移除源码映射，也可仅更新映射；修改代码且有旧映射时必须明确处理。固定更新先保存完整版本快照和持久意图，再核验指定上传版本与独立脚本设置，未知结果只读恢复、不重复写入。当前仍不支持旧 Assets 无损保留及完整非版本化设置、域名路由组合恢复，详见[使用说明](docs/usage.md)。

Worker 详情的 Cron 页支持经典和 ES Module 脚本的查看、添加、修改、删除与清空，使用 UTC 五字段表达式；保存前核对完整名称、身份、revision 和远端指纹。五分钟缓存及静默刷新保留结果，未知写入只读核验，不重放；独立历史支持 ZIP 和明确载入。Wrangler 触发器先保存可信来源，再在 Cron 页单独载入草稿，代码部署和版本回滚不会自动修改 Cron。意图和来源使用 config47 / Worker25，备份恢复不提交云端，详见 [Worker Cron 触发器](docs/usage.md#worker-cron-触发器)。

Durable Objects 支持新建和更新已有 Worker 时创建多个 SQLite 类及本机绑定，可组合多模块和静态资源；创建前拒绝同名 Worker 或旧命名空间，写后联合官方回执、代码、绑定与 SQLite 命名空间核验。已有 live exports 的 Worker 也可继续编辑，声明保持原值，并核对原命名空间 ID、存储类型及精确匹配新增类的回执；编辑窗口显示当前类及入口缓存状态。警告通过吐司提醒，结果 JSON 在应用日志查看，未知结果只读刷新不重复上传。已有命名空间仍可在 Worker 新建/编辑时添加、更换或解除绑定，不删除命名空间或数据，未修改绑定严格继承。新建 Worker 类使用 config35 / Worker16，live exports 保留使用 config36 / Worker17，已有 Worker 新增类使用 config37 / Worker18；新类不存在及原命名空间不变联合核验，失败保留草稿，当前不支持类迁移、重命名、转移或删除，说明见 [Worker Durable Objects](docs/usage.md#worker-durable-objects)。

Worker 服务绑定支持新建、更换和解除，目标从当前账号自动加载，可填写命名入口；读取失败保留草稿，刷新后恢复。解除不删除目标，旧式环境或扩展绑定保持只读；支持从历史配置载入明确草稿，不自动部署。源码构建可识别 Wrangler 服务配置，明确勾选后合并到新建或编辑草稿，不删除未列出的服务；同名冲突时阻止整套载入。服务绑定变更使用 config schema 32 / Worker record 13，带服务配置的构建来源使用 config schema 33 / Worker record 14，详情见 [服务绑定](docs/usage.md#worker-服务绑定)。

Worker 详情新增监控页，支持最近 1 小时、24 小时、7 天的请求、运行时错误、子请求、CPU 耗时及趋势。沿用当前 Workers Token，需要目标账号的 `Account Analytics Read`；查询缓存一分钟，失败保留当前窗口旧结果。统计可能采样且有延迟，不作为账单或剩余配额，详见[使用说明](docs/usage.md#worker-监控)。

资源新建采用独立浮窗，完整名称确认后提交；从绑定行打开时，成功后自动刷新并选入草稿，不自动部署应用。未知结果保留待核验记录，可只读核验、明确接受同名候选或放弃本地核验，均不重复创建或删除云端资源。新建需对应资源编辑权限。KV 已支持浏览、完整值编辑、写入与删除、独立 ZIP 导出和显式导入，变更前预览确认，未知结果只读核验。D1 支持表结构与分页数据浏览、整库或单表 SQL 导出，确认查询影响后发起；中断可继续查询原导出，完成后下载。D1 另有 SQL 脚本执行、初始化、显式迁移和导入恢复，支持文本或文件、执行前确认、最近十条记录与中断续查；R2 支持对象前缀分页、元数据与内容预览、原始下载和独立 ZIP 导出，保留压缩字节与元数据；另支持对象上传、覆盖、删除和显式 ZIP 导入，逐对象核验，中断后明确继续未提交部分；含自定义元数据或未知 HTTP 字段的写入会拒绝，避免丢失元数据。

应用列表与绑定编辑器提供“云端资源管理”浮窗，保存资源归属、关联已有资源、扫描共享引用并独立删除。仅确证面板创建且身份未变、无共享引用的资源可删除，需完整名称、永久数据损失和账号全范围 Token/其他使用方确认；R2 核对原始创建时间，不清空非空桶。未决删除只读核验，不重放；解除本机记录保留云端资源。Pages Functions 历史绑定无法完整回读时阻止删除。资源记录与意图纳入配置备份，内容不在备份中，详情见 [资源管理](docs/usage.md#云端资源管理)。

源码构建浮窗支持 ZIP 和公开 GitHub 仓库，分支/Tag 先解析为固定 Commit，再下载和独立构建，不自动上线。Worker + Assets 可同时构建并一次载入代码、静态资源与兼容配置，识别目录/绑定/路由设置并处理 `.assetsignore`，不返回半套产物。支持本次构建专用 Secret，仅进入依赖安装和显式构建命令；任务接受后清空，不缓存值，日志先遮罩后裁剪，产物检测到已知密钥时拒绝保存。载入产物后可关联构建来源，手动修改代码、静态资源或其设置会取消完整来源关联；后端重新校验成功任务及完整产物摘要。应用详情可查看“最近源码部署尝试”的仓库/Commit、构建参数、镜像/工具、摘要、环境及任务，来源元数据随配置备份保留，不包含源码或静态资源缓存，也不代表当前线上版本。构建执行器需明确准备 v3 镜像，不自动安装 Docker 或下载镜像。已关联 GitHub 来源在列表与详情自动检查上游，区分新提交、较旧发布和历史分歧，刷新保留结果；浮窗可查看发布说明及差异，选择固定提交后进入现有构建流程，仍需明确导入、构建和部署。

Workers 可同时部署已构建静态资源，支持文件、目录或 ZIP、ASSETS 代码绑定、HTML 路径处理、404 页面及 SPA 首页回退。更新可仅替换资源，或与代码和变量一起部署；未选择资源替换时保持原资源。上传失败不提交脚本，最终响应丢失时须核对并接受当前状态，不凭已有资源标记自动报告成功。静态文件不保存在配置备份或历史快照中。

Pages 已关联域名的 DNS 图标可打开浮窗，自动读取匹配区域和完整同名记录。确认完整域名后可创建指向实际项目的 CNAME，或单独删除明确选中且仍指向当前项目的 CNAME；已有记录不覆盖，外部 DNS 不自动修改。Pages 身份使用 Pages 有效 Token，DNS 操作使用 DNS 有效 Token，分别遵循全局范围和独立覆盖。解绑域名和删除项目仍默认保留 DNS，创建 DNS 不等同证书或公网访问已生效。

Pages 添加域名可勾选同时配置 CNAME；解绑可勾选删除指定同目标 CNAME。先完成 Pages 操作，再执行已确认的 DNS 步骤；冲突或权限不足不先改动 Pages。失败保留未完成阶段，确定未提交时可重新预览并明确继续；进入提交阶段只读核验，刷新、重启及备份恢复不自动重放。接受当前状态停止未完成联动，不删除现有 DNS。

Pages 支持新建 Direct Upload 项目、接管已有项目、读取环境配置摘要，以及通过文件、目录或 ZIP 部署静态产物和已编译 Functions。支持 `_worker.js` 单文件或以 `index.js` 为入口的 `_worker.js/` 模块目录，可附带 `_routes.json`；不要求面板主机安装 Node 或 Wrangler。生产与预览可独立编辑变量、Secret、兼容设置和已有 KV/D1/R2 资源绑定，支持添加、更换、解绑与 R2 管辖区域选择，保留资源数据及未修改配置；配置保存后新部署生效，未知结果不重复提交。部署提交后核验最终状态与函数类型，含 Functions 或无法确认函数状态的项目禁止静态覆盖。自定义域名支持添加、自动读取 DNS/证书状态、重新验证与解绑；默认不修改 DNS，提供实际 CNAME 目标，解绑保留已有 DNS 记录。远端 Pages 删除支持静态、Functions 和 Git 项目，预览域名与资源、确认完整名称后删除项目及部署，默认保留 KV/D1/R2、Git 仓库和 DNS 记录；未知结果只读核验，不重复删除。同名新项目不会自动接管或删除。源码 ZIP 可通过可选独立执行器构建；完整配置回滚和 R2 自定义/扩展元数据迁移仍在开发。

已有 GitHub/GitLab 集成 Pages 项目可编辑构建命令、根目录、输出目录和构建缓存，不改变 Git 授权、分支策略、变量或资源。所有 Pages 项目可按生产/预览查看分页部署记录、构建状态、分支及 commit，并在浮窗查看构建日志；活动部署在页面可见时按需刷新。接管后可部署 Git 分支的最新提交、重试已结束的 Git 部署，或将生产入口回滚到历史成功部署；回滚也支持 Direct Upload 项目。操作需名称确认，排队或构建只提示已提交，刷新只读核验、不重复操作。回滚不恢复环境配置、Secret 或持久资源数据。保存构建设置仍不触发部署，取消云端 Git 构建尚未开放。

Cloudflare 授权支持多个本地账号，隧道按已核验账号固定绑定；DNS 管理可按账号浏览其可访问区域并查看、筛选、新增、编辑和删除 A、AAAA、CNAME、TXT、MX、CAA、SRV、子域委派 NS、PTR、TLSA、SSHFP、DS、DNSKEY、HTTPS、SVCB、NAPTR 和 URI 记录；字段范围见 [使用说明](docs/usage.md#dns-管理)。DNS 写入按记录指纹防冲突，提交后只读核验，结果不确定时锁定相关操作等待复核。隧道详情可按当前、所选或全部可访问区域发现旧 CNAME，显示分页进度并支持取消/继续、明确关联记录，或从 ingress hostname 候选创建并核验 CNAME；结构化 DNS 关联与旧 `dnsRoutes` 兼容显示会随备份保存。DNS Token、区域与记录任务在日志中单独分类，旧版隧道迁移、ZIP 备份和更新保护会保留账号身份。隧道支持单源站与多规则 ingress，可排序、校验样例匹配并预览导入受支持的 YAML；运行配置通过 cloudflared 官方命令校验。面板更新显示下载进度与大小，当前浏览器分别记忆 CFPanel 和 cloudflared 下载源。进入重启阶段后最多等待 10 秒，确认更新成功、实际版本匹配且后端就绪便立即刷新页面；超时明确提示并可重试连接。

这是早期版本。Linux 系统级服务部署与已有隧道接管已有实机验证；Cloudflare 创建、DNS 写入和删除的完整生命周期，以及 Windows 和 Termux pkg 更新的实机流程尚未全部验收。备份恢复已通过隔离配置与浏览器测试，不会在运行中的部署上自动执行。默认使用 process 隧道模式，部署后按主机实际权限确认服务状态。

Worker 与 Pages 产物编辑器提供源码 ZIP 导入与独立构建浮窗，识别 Wrangler TOML/JSON/JSONC 后可调整根目录、环境、命令、入口及输出目录。可选 Docker/固定 Node-Wrangler 镜像由管理员明确准备，不自动下载，不改变 Go 单二进制部署或外部产物上传。构建成功后校验完整 Worker 或 Pages Functions 产物，需明确载入并另行确认部署；未知配置列为待核对项，不自动创建资源或执行 SQL。构建参数、源码和产物摘要进入应用日志，缓存有界，不属于配置备份；具体限制与准备命令见 [源码构建](docs/usage.md#源码-zip-与独立构建)。

Pages 配置页支持预览与生产环境独立管理服务绑定，选择当前账号 Worker 和命名入口，解除不删除目标。使用 Pages 有效 Token 读取目标，不借用 Workers 独立 Token；旧环境、扩展配置与 Wrangler 管理绑定保持只读。源码构建可识别 Wrangler 服务默认值，最近部署尝试在匹配环境的配置页明确载入草稿后再确认保存，不自动配置云端服务。服务变更及带服务来源使用 config42 / Pages18，备份保存意图和来源，不重放云端操作，详见 [Pages 服务绑定](docs/usage.md#pages-服务绑定)。

## 界面参考

- [StyleKit Neumorphism](https://www.stylekit.top/zh/styles/neumorphism)：管理界面的视觉参考。
