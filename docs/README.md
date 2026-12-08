# CFPanel 使用文档

CFPanel 是自托管的 Cloudflare Tunnel Web 管理面板，默认监听 `0.0.0.0:19119`。

- [构建与运行](../README.md#构建)：环境要求、启动命令与平台支持。
- [安装与平台说明](installation.md)：一键脚本、Windows、Termux 及支持的架构。
- [更新与卸载](installation.md#更新与卸载)：脚本更新、移除程序及保留数据。
- [首次配置与登录](usage.md#首次配置与登录)：管理 Token 设置、登录和本地重置。
- [Cloudflare 授权](usage.md#cloudflare-授权)：多账号浏览器授权、证书导入与独立 DNS Token。
- [DNS 管理](usage.md#dns-管理)：可访问区域和 DNS 记录的分页查看与管理。
- [应用管理](usage.md#应用管理)：全局/单独 API Token、Worker 部署/配置/删除、资源绑定、域名、路由及 workers.dev。
- [Pages 部署](usage.md#pages-静态部署)：Direct Upload 新建与接管、目录/ZIP 静态产物、生产与预览、状态核验。
- [Pages Functions](usage.md#pages-functions)：已编译单文件/模块目录、函数路由、静态覆盖保护与状态核验。
- [Pages 环境配置](usage.md#pages-环境配置)：生产/预览变量、Secret、兼容设置、KV/D1/R2 绑定及待核验恢复。
- [Pages 远端删除](usage.md#pages-远端删除)：项目和部署删除、域名关联预览、外部数据保留及只读核验。
- [Pages Git 构建与部署记录](usage.md#pages-git-构建与部署记录)：已有 Git 集成构建设置、生产/预览分页记录和构建日志浮窗。
- [Pages 部署操作](usage.md#pages-部署操作)：Git 分支部署、重试与生产回滚，提交状态和只读核验。
- [备份管理](usage.md#备份管理)：最多 5 份 ZIP，创建、下载、上传保存、列表恢复与删除。
- [隧道管理](usage.md#隧道管理)：创建、配置、启动、停止、日志和删除。
- [下载与更新](usage.md#下载与更新)：`cloudflared` 与 CFPanel 分别更新。
- [运行与数据](usage.md#运行与数据)：后台服务、数据目录与自动启动。
- [API 文档](api.md)：认证、配置、多账号授权、DNS 管理、隧道、备份、任务/SSE、日志与两套更新接口。
- [v0.12.4 更新日志](releases/v0.12.4.md)：修复 DNS 页面刷新 404，自动加载区域、记录和面板更新说明。
- [v0.20.0 更新日志](releases/v0.20.0.md)：Worker 删除预览、依赖和数据保护、待核验只读恢复。
- [v0.21.0 更新日志](releases/v0.21.0.md)：Worker 修改前快照、历史下载、历史代码草稿与自更新数据保护。
- [v0.22.0 更新日志](releases/v0.22.0.md)：Pages 静态 Direct Upload、项目接管、生产/预览与未知结果恢复。
- [v0.26.0 更新日志](releases/v0.26.0.md)：已编译 Pages Functions 与路由上传、配置保留及只读恢复。
- [v0.27.0 更新日志](releases/v0.27.0.md)：Pages 远端删除、名称与身份确认、数据保留及只读恢复。
- [v0.28.0 更新日志](releases/v0.28.0.md)：已有 Git Pages 构建设置、部署记录、日志与未知结果恢复。
- [v0.29.0 更新日志](releases/v0.29.0.md)：Git 分支部署、部署重试、生产回滚及未决状态保护。
- [v0.25.0 更新日志](releases/v0.25.0.md)：Pages 生产/预览 KV、D1、R2 资源绑定管理与只读恢复。
- [v0.24.0 更新日志](releases/v0.24.0.md)：Pages 环境变量、Secret、兼容设置与独立意图保护。
- [v0.19.0 更新日志](releases/v0.19.0.md)：区域路由增删改、workers.dev 与版本预览独立开关、待核验恢复。
- [v0.18.0 更新日志](releases/v0.18.0.md)：已有 KV/D1/R2 选择与绑定、更换和解除，资源身份核验。
- [v0.17.0 更新日志](releases/v0.17.0.md)：多模块 Worker 产物导入、编辑、部署与完整内容核验。
- [v0.16.0 更新日志](releases/v0.16.0.md)：已有 Worker 代码更新、变量/Secret 编辑与配置保留。
- [v0.15.0 更新日志](releases/v0.15.0.md)：Worker 自定义域名、区域选择、冲突检查及待核验记录。
- [v0.14.0 更新日志](releases/v0.14.0.md)：查看 Worker 配置、确认接管、单文件部署及 schema 4 本地记录保护。
- [v0.13.0 更新日志](releases/v0.13.0.md)：全局 API Token、账号覆盖、API-only 账号与 Workers/Pages 发现。
- [v0.12.3 更新日志](releases/v0.12.3.md)：Token 获取入口、面板自动检测更新提醒与浏览器结果缓存。
- [v0.12.2 更新日志](releases/v0.12.2.md)：历史错误集中到日志、面板更新记录保留与业务页提示清理。
- [v0.12.1 更新日志](releases/v0.12.1.md)：修复普通 HTTP 访问时隧道列表无法显示。
- [v0.9.0 更新日志](releases/v0.9.0.md)：跨区域 CNAME 发现、隧道 DNS 关联及 ingress hostname 路由创建。
- [v0.8.0 更新日志](releases/v0.8.0.md)：DNS 记录新增、编辑、删除，冲突保护和不确定写入核验。
- [v0.7.0 更新日志](releases/v0.7.0.md)：多账号固定绑定、DNS Token 与区域/记录只读管理。
- [v0.6.0 更新日志](releases/v0.6.0.md)：多规则 ingress、校验和 YAML 导入预览。
- [v0.5.3 更新日志](releases/v0.5.3.md)：面板下载进度、下载源记忆与 10 秒重启重连。
- [v0.5.2 更新日志](releases/v0.5.2.md)：任务统一归入日志、结果 JSON、授权状态修正与远端自动刷新。
- [v0.5.1 更新日志](releases/v0.5.1.md)：分类日志与操作吐司。
- [v0.5.0 更新日志](releases/v0.5.0.md)：版本与下载源浮窗、批量测速、已有域名同步和配置备份管理。
- [v0.4.3 更新日志](releases/v0.4.3.md)：修复 Linux 隧道 systemd 工作目录和链接身份识别。
- [v0.4.2 更新日志](releases/v0.4.2.md)：平台数据目录、Linux 面板 systemd 与独立开机自启控制。
- [v0.4.1 更新日志](releases/v0.4.1.md)：系统命令入口、更新/保留数据卸载与默认监听地址提示。
- [v0.4.0 更新日志](releases/v0.4.0.md)：安装源自动测速与回退、等待时长和中文错误反馈。
- [v0.3.1 更新日志](releases/v0.3.1.md)：修复 Cloudflare 本机状态存储错误可能回显数据目录路径。
- [v0.3.0 更新日志](releases/v0.3.0.md)：导入与目录选择、创建恢复、更新同步与概览 API。
- [v0.2.0 更新日志](releases/v0.2.0.md)：Windows、Termux、一键安装及界面改进。
- [v0.1.0 更新日志](releases/v0.1.0.md)：初版功能、安装与适用范围。

下载入口为 [GitHub Releases](https://github.com/liyw0205/cfpanel/releases)，也可从源码构建。适用范围与验证限制见 [项目说明](../README.md#版本状态)。
