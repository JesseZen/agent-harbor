# Antigravity 账号 JSON 导入的支持边界

2026-12-03 · Harbor `3db5846` · 本机 `agy 1.5.22` · Cockpit Tools `v1.5.1`（`a90b940`）。

## 结论

交付文件的结构已经确认。它是由 `email` 和 `refresh_token` 组成的对象数组，符合 Cockpit 的文件导入格式。候选命令使用这种格式，从已安装的 `agy` 读取已知 OAuth 客户端配置。让 Harbor 使用其中的 refresh token 向 Google 换发凭据并写进系统凭据库，属于原生 `agy` 启动之外的新认证流程。 [Cockpit 导入结构](https://github.com/jlcodes99/cockpit-tools/blob/a90b940894b7fe985759d3d526e9c973f42f7be1/src-tauri/src/modules/import.rs#L921-L950) · [字段解析](https://github.com/jlcodes99/cockpit-tools/blob/a90b940894b7fe985759d3d526e9c973f42f7be1/src-tauri/src/modules/import.rs#L1093-L1128) · [Cockpit OAuth 刷新](https://github.com/jlcodes99/cockpit-tools/blob/a90b940894b7fe985759d3d526e9c973f42f7be1/src-tauri/src/modules/oauth.rs#L166-L209)

针对这次评估的消费版账号，Google 当前条款第 6 条允许第三方通过受支持的接口调用原版 Antigravity，也仍限制第三方在官方运行时之外直接使用 Antigravity OAuth 凭据，以及共享、汇集或转售个人权益。Harbor 直接向 Google 换发凭据也涉及前一项限制。违反条款可能导致 Antigravity 访问被暂停，Google 提供申诉途径。按后续确认，Harbor 将这条路径作为手动兼容入口实现，并由原版 `agy` 执行模型请求。 [Antigravity 条款](https://antigravity.google/terms) · [Antigravity FAQ](https://antigravity.google/docs/faq?authuser=1#can-i-use-third-party-software-such-as-claude-code-openclaw-or-opencode-with-my-antigravity-account)

## 使用原版 `agy` 的路径

- Google 支持原版 CLI 通过原生系统凭据库复用官方登录，ACP 也能复用登录或发起官方认证。官方 CLI 命令手册、认证文档、ACP 文档以及本地 `agy --help` 和 `agy acp --help` 未提供导入外部 refresh-token JSON 的接口。 [CLI 参考](https://antigravity.google/docs/cli/reference/) · [CLI 认证](https://antigravity.google/docs/install?tab=cli#local-silent-keyring-sign-in) · [ACP 认证](https://antigravity.google/docs/ide/extensions/acp/#authentication)
- GoogleCloudPlatform 的 Scion 提供技术先例。它在 Linux 容器里把 token JSON 写入私有凭据环境，再启动官方 `agy`。这说明另一种实现可以把联网刷新交给 `agy`。Scion 将项目标为未获 Google 官方支持，相关代码未证明 macOS 共用登录或消费版第三方导入得到 Antigravity 支持。 [Scion 认证文档](https://github.com/GoogleCloudPlatform/scion/blob/f6bc4a3564955e0e4ac5f28fb5f5c85bf81b92a7/harnesses/antigravity/README.md#L22-L41) · [容器凭据准备](https://github.com/GoogleCloudPlatform/scion/blob/f6bc4a3564955e0e4ac5f28fb5f5c85bf81b92a7/harnesses/antigravity/provision.py#L602-L637) · [Scion 支持声明](https://github.com/GoogleCloudPlatform/scion/blob/f6bc4a3564955e0e4ac5f28fb5f5c85bf81b92a7/README.md#L173-L175)
- Harbor 的现有路径是启动原生 `agy`，让它复用当前系统用户的官方登录。凭据以外的账号观测可以继续用 `statusLine`。Antigravity 项目协作者对消费版桌面配套工具也建议沿用这条观测接口。 [Harbor 原生环境](../../bridge/agy_profile.go#L51-L120) · [Antigravity 维护回复](https://github.com/google-antigravity/antigravity-cli/issues/2053#issuecomment-7276575602)

正式验收需用有效账号验证导入、身份和一次模型请求。代码和夹具测试验证文件解析、选定账号、直接 OAuth 流量、身份校验和更新顺序。此次查证使用源码、公开文档、本地 CLI 帮助以及合成测试条目。

Harbor 基线 `3db5846` 的共享环境、直连限制和切号活跃态检测通过了本地夹具测试。

```sh
sh bridge/test-local.sh 'TestAGY(ProfileDoesNotBorrowCodexEnvironment|DirectConnectionAntiProxyGuardrails|SwitchHerdrActivityBusyUnknownAndIdle)$'
```
