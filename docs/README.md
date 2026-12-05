# CFPanel 使用文档

CFPanel 是自托管的 Cloudflare Tunnel Web 管理面板，默认端口为 `19119`。

- [构建与运行](../README.md#构建)：环境要求、启动命令与平台支持。
- [首次配置与登录](usage.md#首次配置与登录)：初始化码、管理 Token 和本地重置。
- [Cloudflare 授权](usage.md#cloudflare-授权)：浏览器授权与证书导入。
- [隧道管理](usage.md#隧道管理)：创建、配置、启动、停止、日志和删除。
- [下载与更新](usage.md#下载与更新)：`cloudflared` 与 CFPanel 分别更新。
- [运行与数据](usage.md#运行与数据)：后台服务、数据目录与自动启动。

当前为开发预览版，尚未发布首个 tag 或 Release；现在可从源码构建。真实 Linux/systemd 和 Cloudflare 端到端流程仍待验收，平台限制见 [项目说明](../README.md#开发状态)。
