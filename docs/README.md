# CFPanel 使用文档

CFPanel 是自托管的 Cloudflare Tunnel Web 管理面板，默认端口为 `19119`。

- [构建与运行](../README.md#构建)：环境要求、启动命令与平台支持。
- [安装与平台说明](installation.md)：一键脚本、Windows、Termux 及支持的架构。
- [首次配置与登录](usage.md#首次配置与登录)：管理 Token 设置、登录和本地重置。
- [Cloudflare 授权](usage.md#cloudflare-授权)：浏览器授权与证书导入。
- [配置目录导入](usage.md#配置目录导入)：选择后端目录或上传本机配置文件夹。
- [隧道管理](usage.md#隧道管理)：创建、配置、启动、停止、日志和删除。
- [下载与更新](usage.md#下载与更新)：`cloudflared` 与 CFPanel 分别更新。
- [运行与数据](usage.md#运行与数据)：后台服务、数据目录与自动启动。
- [API 文档](api.md)：认证、配置、授权、隧道、迁移、任务/SSE、日志与两套更新接口。
- [v0.4.0 更新日志](releases/v0.4.0.md)：安装源自动测速与回退、等待时长和中文错误反馈。
- [v0.3.1 更新日志](releases/v0.3.1.md)：修复 Cloudflare 本机状态存储错误可能回显数据目录路径。
- [v0.3.0 更新日志](releases/v0.3.0.md)：导入与目录选择、创建恢复、更新同步与概览 API。
- [v0.2.0 更新日志](releases/v0.2.0.md)：Windows、Termux、一键安装及界面改进。
- [v0.1.0 更新日志](releases/v0.1.0.md)：初版功能、安装与适用范围。

下载入口为 [GitHub Releases](https://github.com/liyw0205/cfpanel/releases)，也可从源码构建。适用范围与验证限制见 [项目说明](../README.md#版本状态)。
