# Antigravity CLI (`agy`) 接入规格与分阶段实施计划

状态：修订版 v3（基于 `main` `14d53c5`，本地客户端 `agy 1.5.17`，随包 Herdr `0.9.5` 候选补丁版，随包 Magpie `0.1.4786-harbor-dev` / `58cf2ad413d0175810629dd20127361e5277582c`）。

本文取代 [antigravity-cli-feasibility.md](research/antigravity-cli-feasibility.md) 中关于「AGY 接 Magpie 网关」的方向；术语沿用 [glossary.md](glossary.md)。

**分支与复用策略**：从当前 `main`（`14d53c5`）新建独立 Git worktree 实施，并将本未跟踪规格文件一并带入新 worktree；**保留旧独立克隆目录 `.worktrees/antigravity-cli`（基线 `82374d6`）不改动**。仅挑选复用旧目录中的 `agy` 客户端映射、Herdr hook `Prepare / Skip / Cancel`、`--conversation <ID>` 参数校验与 smoke 脚本；新建表单、启动、会话存储和身份观察器在当前 `main` 上重新接入，不整包套用旧 diff。

---

## 1. 目标与可验证的行为红线

核心目标：让 Antigravity CLI（`agy`）作为一等 Agent Client 接入 Agent Harbor，提供与 Codex 对齐的会话管理、精确恢复与可观测性，同时确保**通信链路、认证方式和客户端二进制与官方终端直接运行 `agy` 保持一致**。

### 硬约束（可逐条测试验证）

1. **原生官方 TUI，不走反代、不改包、也不用 ACP 替代 TUI**
   - Harbor 在 Herdr 终端 pane 中直接启动未修改的官方 `agy` 二进制；不修改客户端文件（不碰 ASAR / CDP / `language_server` 私有 RPC）。
   - 交互会话不走 `agy acp`（Herdr 本身就是终端复用器，原生 `agy` TUI 完整保留 `/swarm`、`/diff`、`/fork`、`/compact`、`/usage` 等全部能力）。
2. **AGY 侧：仅支持官方账号直连，拒绝网关覆盖且不静默替换认证**
   - Harbor 托管的 AGY 会话仅支持 **Native Connection + 官方 Google / Gemini Enterprise 原生登录**（即未配置网关、未启用 `modelProvider: "gemini"`）。
   - **环境变量拒绝（按前缀匹配，不静默剥离后继续跑）**：解析后的会话环境中只要存在任何以 **`AGY_LLM_GATEWAY_`** 为前缀的非空环境变量（涵盖 `AGY_LLM_GATEWAY_URL`、`AGY_LLM_GATEWAY_API_KEY`、`AGY_LLM_GATEWAY_WIRE_PROTOCOL`、`AGY_LLM_GATEWAY_MODELS`、`AGY_LLM_GATEWAY_HEADERS`、`AGY_LLM_GATEWAY_CA_CERT`、`AGY_LLM_GATEWAY_PROXY_URL` 及后续同类变量）或 `GOOGLE_GEMINI_BASE_URL`，启动与恢复一律直接拒绝并指出变量名；在 M1 共享系统 Keychain 阶段，若存在改变凭据存储/认证模式的非默认环境变量（`AGY_CLI_FORCE_FILE_TOKEN_STORAGE`、`AGY_ACP_FORCE_FILE_STORAGE`、`AGY_ADC_AUTH`、`ANTIGRAVITY_CREDENTIAL_SCOPE`、`AGY_CDE_ENTERPRISE_AUTH`、`AGY_CDE_SEAMLESS_AUTH`），同样直接拒绝并指出变量名，确保实际运行行为与共享系统 Keychain 披露一致。
   - **磁盘配置拒绝**：启动与恢复前必须检查（不可读、非 JSON 对象或格式损坏同样拒绝）：
     - 操作系统级企业网关配置 `admin_settings.json`（优先级高于环境变量，仅清环境无法绕过；M1 实测确认 `agy 1.5.17` 在 macOS/Linux 读取的系统路径并在代码与测试中固定覆盖）；若包含网关/端点覆盖配置则直接拒绝。
     - 用户级 `~/.gemini/antigravity-cli/settings.json` 及当前项目链上的 `.gemini/settings.json`；若配置了 `modelProvider: "gemini"`、ADC 认证或自定义网关/模型端点则直接拒绝并说明原因（按 Google 官方文档被 CLI 忽略的其他未知字符串 `modelProvider` 不误拦）。
   - **不静默剥离 `GEMINI_API_KEY`**：当未配置 `modelProvider: "gemini"` 时，按 Google 文档 `GEMINI_API_KEY` 单独存在不生效，Harbor 不静默删改用户环境；若磁盘已配置 `modelProvider: "gemini"`，Harbor 直接拒绝启动而不是删掉 Key 强行改变认证方式。
3. **Magpie 侧：隔离宿主 Antigravity 环境并阻断一切 Antigravity 对外请求与路由（含旧托管进程与外部实例边界）**
   - 针对当前固定基线 `0.1.4786-harbor-dev`（`58cf2ad413d0175810629dd20127361e5277582c`，见 [distribution/magpie-build.sh](../distribution/magpie-build.sh)），仅清进程环境不足以隔离（上游 `internal/provider/import_agy.go` 会读宿主 `~/.gemini/antigravity-cli/settings.json` 并经 `proc.LoginEnv` 回读登录 shell 变量，网关启动还会拉起 Antigravity 预热与插件后台循环）。
   - **Harbor 托管与隔离 Magpie 的三层咽喉点封堵**（通过最小本地补丁实现，并在本机 `GET /` 与 `GET /api/hello` 同时显式声明 `antigravity_isolation: true`；Harbor 打开已核验外部网关管理窗口时原样继承其 `MAGPIE_ANTIGRAVITY_ISOLATION` 设置）：
     1. **宿主环境与路径隔离**：托管实例运行在 Harbor 独立 `HOME` / `XDG_*` 目录，`magpieBaseEnvironment()` 清除 `GEMINI_*`、`GOOGLE_*`、`AGY_*`、`ANTIGRAVITY_*`；补丁禁用 `readAgySettings` / `agyEnv` 自动回读宿主 `~/.gemini/antigravity-cli/settings.json` 与登录 shell 变量；
     2. **零自动发现与零后台联网维护**：隔离模式下禁用 `KeepAgyWindowsWarm` / `agyWarmUsableLogins` 后台预热、`googleSavedLogins` 对已存 `antigravity` OAuth 账号的自动加载刷新、`KeepRetiringMoved` / `KeepUpdated` 对旧 Antigravity 迁移记录与插件的后台自动迁移/更新检查，以及插件层对 `antigravity` / `agy-cli` / `antigravity-plugin`（含 `opencode-agy-cli-auth`、`opencode-antigravity-auth`）插件的宿主加载与目录暴露；
     3. **目录与网关出口拦截**：`sharedAll` 从模型目录过滤所有 Antigravity provider，`perKeyBarred` 在网关请求出口统一拒绝直达路由及路由组（`group/*`）内的 Antigravity 成员。
   - **显式排除的手工操作与内部实现范围（不做沙盒化改造）**：隔离契约承诺拦截**自动发现、后台预热/刷新/插件自动维护，以及网关目录暴露与请求路由出口**。用户在隔离实例目录内**明确发起的手工操作**（例如直接运行 `magpie accounts import` 等 CLI 子命令或手工修改界面表单，其中手工导入本身会按上游逻辑向 Google 校验/刷新凭据），以及 Magpie 自身数据目录内的本地文件解析（如 `plugin-auth.json` 缓存读取、Bun `host.js` SDK 内部对象拷贝）**明确排除在本隔离承诺之外**，不在本地补丁中改写上游 CLI 或插件宿主。
   - **旧托管进程跨升级运行的实际请求路径规则**（参考 [magpie_install.go](../bridge/magpie_install.go)：运行中的托管 Magpie 不会自动被停止或替换）：
     - 若托管实例缺少 `antigravity_isolation: true`（管理探针查本机 `GET /`，目录与会话路径查 `/api/hello`），Harbor **绝不静默停止或重启它**，而是直接拒绝以下操作：打开其管理界面/shell、读取目录、新建绑定到该实例的 Magpie 会话、以及启动或恢复绑定到该实例的已有 Magpie 会话；所有拒绝提示都明确指引用户显式重启托管网关（例如执行 `ah magpie stop && ah magpie start`，或在 Connections 页 Stop 后再 Start）以完成随包二进制更新。
     - 已有 Magpie 会话重开/恢复时，除复查 `/api/hello` 的 `antigravity_isolation: true` 外，还校验其记录的 `MagpieModel` 不是 `antigravity/*`、`agy-cli/*` 或 `antigravity-plugin/*`；命中则拒绝恢复并说明原因，绝不静默改道。
   - **外部用户自管 Magpie 实例的显式边界**（参考 [catalog.go](../bridge/catalog.go)：`/v1/models` 仅返回模型与 `group/<id>` 标识，不暴露路由组成员）：
     - **未登录 API-only Codex**：Harbor 对外部实例在 Harbor 目录及传给 Codex 的私有 `/v1/codex/models`（含 `responses_format=lite`）中**屏蔽并拒绝所有可识别的直达模型**（`antigravity/*`、`agy-cli/*`、`antigravity-plugin/*` 及其已知 provider 前缀），拉取过滤目录失败时直接拒绝启动（不提供回退未过滤目录的 `continue` 旁路）；同时在 Connections 与模型选择披露中明确告知无法核验外部 `group/*` 路由组成员，如需网关级强制拦截路由组内成员，请使用 Harbor 托管 Magpie 实例。
     - **已登录 Caller-only Codex**：因为该模式让 Codex 直接读取网关的 `/backend-api/codex/models` 并由 Codex 恢复上次选中的模型（且本就要求外部网关带有 Harbor 的 `codex_caller_only` 补丁），Harbor 要求该类外部网关在 `/api/hello` 同时声明 `codex_caller_only: true` 与 `antigravity_isolation: true`；缺少 `antigravity_isolation: true` 的旧版自建 caller-only 网关在目录、新建与恢复路径一律拒绝，需升级到包含本隔离补丁的 Harbor Magpie 构建，或改用 Harbor 托管 Magpie / 未登录 API-only 模式。
4. **账号合规边界与分阶段强制范围**
   - Harbor 禁止自动账号轮换和号池聚合。只在显式执行手动导入时读取用户指定的凭据文件。额度观察不读取客户端 OAuth 凭据或伪造 `User-Agent` 直调 `daily-cloudcode-pa.googleapis.com` / `cloudcode-pa.googleapis.com` 查询额度（明确不采用 T3 Code `antigravityUsageLimits.ts` 的私密接口探测方案）。额度、上下文占用与缓存命中率仅通过 `agy` 官方公开的 `statusLine` 契约被动接收。
   - **同机多账号并发的阶段边界（诚实对齐可观测能力）**：
     - **M1 – M3**：Harbor 仅接入单一共享系统 Keychain 环境（`profileExisting`），不提供也不发起多账号管理。Harbor 无法识别已有 pane 实际登录的 Google 账号，也无法阻止用户在 Harbor 外部手动 `/logout` 切号；此阶段仅约束 Harbor 不主动引入多账号并发，并在创建与恢复页明确提示共享 Keychain 的外部切号不确定性。
     - **M4 第一档**：通过 `statusLine` 被动记录当前登录邮箱，对 **Harbor 发起的串行切号**强制检查所有受管 AGY pane 空闲后才允许切号（外部手动切号仍无法由 Harbor 拦截）。
     - **M4 第二档（可选隔离 Profile，首次由 Harbor 托管多账号）**：由此阶段起**严格强制单账号串行**——当本机已有另一个个人 Google 账号的受管 AGY 会话在运行，或存在登录归属未确认的运行中 AGY 会话时，Harbor 直接拒绝启动第二个个人账号的 AGY 会话，必须先停止既有账号会话。

---

## 2. 分阶段实施计划（M1 – M4）

每个里程碑完成后停止，经审阅确认无误后再进入下一阶段。

---

### M1：本地原生 `agy` 会话接入、精确恢复与双向禁反代

**范围边界**：M1 交付**本地工作区**（macOS / Linux）原生 `agy` 支持。远程工作区的仅 AGY 启动与远端真机验收不纳入 M1 完成条件，留作后续独立里程碑/验收门禁，保持实现范围与验收范围一致。

**设计要点**：
- **客户端发现与标识解耦**：
  - 将 Herdr `integration.list` 的 `target: antigravity_cli`、安装参数 `antigravity-cli`、canonical kind / 可执行名 `agy` 拆开校验，仅映射此显式已知别名，待 Herdr 上游导出 canonical kind 后移除。
  - 本地首启（[onboarding.go](../bridge/onboarding.go)）与新建表单取消「必装 Codex」，本地只要已安装受支持的原生 `codex` 或 `agy` 即可使用。
- **共享既有 Profile 环境**：
  - M1 仅提供显式标注为共享的 `Antigravity environment`（`profileExisting`），独立于任何 Codex Profile 绑定，并明确提示配置、历史与系统 Keychain 登录与 Harbor 外部 `agy` 共享，外部手动切号无法由 Harbor 核验。
  - **修正旧草稿的升级卡死问题**：不再用 `Dev:Ino:Size:ModTime` 锁定 `agy` 可执行文件（`agy` 自动更新频繁）；改为校验官方原生可执行路径合法性并记录启动时版本号供 Details 展示，正常升级不阻塞恢复。
  - 保留项目目录身份（`Dev:Ino`）、历史根目录身份以及 AGY 直连/无网关配置摘要的启动前与恢复前复查。
- **对话身份捕获与精确恢复判据**：
  - 通过 `herdr integration install antigravity-cli` 准备官方 `PreInvocation` hook（显式弹出 `Prepare` / `Skip` / `Cancel`；批准后必要时初始化 `~/.gemini/config`；校验 `python3` 可用）。
  - `agent resume-command` 依赖 Harbor 随包的本地 Herdr 补丁（[herdr-resume-command.patch](herdr-resume-command.patch)，非上游正式能力），仅提供精确启动参数 `agy --conversation <ID>`，绝不回退 `--continue`。
  - **恢复确认页**：启动恢复前必须向用户展示记录的共享环境、项目路径、`agy --conversation <ID>` 计划，并明确提示**共享系统 Keychain 的登录归属与外部写入不确定性**，由用户确认后执行。
  - **恢复后验证判据**（`PreInvocation` 仅在用户发出提示触发模型调用时上报）：
    - 新 run 收到当前受管 pane 上报的**同一** `herdr:antigravity_cli / agy / <saved-ID>` → 确认恢复成功；
    - 新 run 未收到任何上报（例如打开后未发消息即退出，或 `<ID>` 失效导致未触发有效对话）→ 保持待核验/未确认状态，不宣称恢复成功，保留原记录待复核；
    - 新 run 上报了**不同** Conversation ID → 保留原保存引用不自动覆盖，进入显式冲突复核。
- **双向禁反代实施**：
  - 完整落实第 1 节第 2、3 条的 AGY 侧前缀环境+磁盘（含 `admin_settings.json` 与 `settings.json`）双检，以及 Magpie `0.1.4786-harbor-dev` 侧的三层咽喉点封堵、旧托管进程缺少隔离能力时的拒绝与重启指引、已有 Magpie 会话重开复查及外部实例显式边界。

**M1 验收标准**：
1. **Go 单元与竞态测试**：覆盖客户端映射、Native-only 强制校验、**`AGY_LLM_GATEWAY_*` 前缀拒绝（含 `AGY_LLM_GATEWAY_PROXY_URL` 及任意扩展后缀回归）**、**无网关环境变量但磁盘存在 `admin_settings.json` 或 `settings.json` 网关/`modelProvider` 配置时拒绝启动与恢复**、旧托管 Magpie 缺少 `antigravity_isolation` 时管理/目录/新建/恢复均拒绝并提示显式重启、外部实例屏蔽直达 `antigravity/*` 与 `agy-cli/*`、正常升级 `agy` 版本不误拦恢复、hook `Prepare / Skip / Cancel`、无效 ID、不同 ID 冲突、切对话后未触发 hook 即退出保持原引用。
2. **Magpie `0.1.4786-harbor-dev` 实际构建候选负向测试**：针对实际打补丁构建的二进制验证：本机 `GET /` 与 `/api/hello` 均返回 `antigravity_isolation: true`；不从宿主 `~/.gemini/antigravity-cli/settings.json` 或登录 shell 自动回读导入；不自动加载/更新 Antigravity 插件或发起后台预热/OAuth 刷新；已配置的 `antigravity` / `agy-cli` / `antigravity-plugin` 直达路由与包含它们的 `group/*` 成员均被网关出口拒绝，且在目录中不可见。
3. **真实 Herdr/tmux 四尺寸 TUI 回归**（按 [tui.md](agents/tui.md) 与 [bridge/tests/README.md](../bridge/tests/README.md)）：在隔离 Herdr `0.9.5` + tmux 下跑外层 `160×45`、`100×30`、`80×24`、`60×24`，记录实际弹窗内尺寸，保留脱敏 ANSI 捕获并用 `bridge/tests/render_terminal.cjs` 核查，同步更新 [ui-flow-audit.md](ui-flow-audit.md) 与 [ui-visual-review.md](ui-visual-review.md) 状态表。
4. **真机原生 `agy` 链路验收与单账号边界**：
   - 临时 `HOME` 无法隔离 macOS Keychain；严禁在测试中动用宿主日常 Keychain 和活跃会话。
   - **M1 必过范围**：本机确认官方原生 `agy 1.5.17` 二进制可用，并在隔离真实 Herdr `0.9.5` / tmux 夹具下完成仅装 `agy` 启动 Harbor → 准备/跳过/取消官方 `PreInvocation` hook → 精确启动参数 `agy --conversation <ID>` 恢复确认（含共享 Keychain 归属确认）→ 失效 ID / 未触发 hook 保持待核验及不同 ID 冲突保留原引用的端到端校验。
   - **用户确认暂缓项（不阻塞 M1 签收）**：因当前开发环境仅有一个个人 Google 账号，独立系统用户 / 隔离 Keyring 下的真实登录态 `agy 1.5.17` 多轮同 ID 续接实测按用户决定暂缓，留待后续具备测试账号或实际需要时补验，并在走查文档中如实标注未验。

---

### M2：官方 `statusLine` 桥接（上下文、缓存命中率、额度与自动标题）

**目标**：在不修改 `agy`、不抓包、不调私密接口的前提下，在 `agy` 底部与 Harbor UI 内展示上下文占用、当前轮缓存命中率、额度余量，并支持 AGY 会话自动标题同步。

**设计要点**：
- **内置轻量 Go 子命令**：在 `ah` 二进制新增内部子命令 `ah _agy-statusline`（零 Node/Python 依赖，单次执行毫秒级，不访问网络）。
- **按会话注入**：
  - 打包安装的受管工作区使用已验证的 Harbor 启动入口。Harbor 升级并清理旧版本目录后，运行中的 AGY 底栏继续通过同一入口调用当前版本。
  - M2 开工前先实测 `agy 1.5.17 --settings` 传入 `statusLine` 是否当次生效且不写回 `~/.gemini/antigravity-cli/settings.json`；若不支持，先停下汇报并由用户决定是否改走显式确认写入 `settings.json`。
  - 若用户全局 `settings.json` 已配自定义 `statusLine`，桥接记录快照后链式透传 stdin 给用户脚本，不顶掉用户配置。
- **指标口径**：
  - **上下文**：读取 `context_window.used_percentage` 与 `context_window_size`。
  - **输出速度**：Harbor 底栏用 `context_window.total_output_tokens` 的增量除以采样到的 `working` 时间（最少一秒）。只在收到新输出计数时更新 `<N> TPS`，空闲时保留上次读数。对话或模型变更、计数回退或缺失时清除读数。
  - **当前轮缓存命中率**（借鉴 `wycocoyu/agy-context-dashboard` CLI 已验证口径）：仅当 `cache_creation_input_tokens == 0`、模型属于已验证独立计数口径的第一方模型族（Gemini / Claude / GPT-OSS）且非忙碌期零读数时，按 `cache_read / (input + cache_read) * 100%` 计算；其余情况一律诚实显示 `--`，不沿用上一轮数值。
  - **额度桶展示（遵循官方 schema）**：官方 `quota` 桶返回 `remaining_fraction` 或 `remaining_amount` 二选一。仅 `remaining_fraction` 转为百分比并按剩余量分色（≥70% 绿 / 30–69% 黄 / <30% 红）；`remaining_amount` 桶保留并展示原始数值与单位，不强转百分比。遵循 `NO_COLOR` / `AGENT_HARBOR_ASCII=1`。
- **本地脱敏快照**：原子写入 Harbor 运行时目录（按 `WorkspaceID / SessionID / RunToken` 索引，权限 `0600`），仅存 `conversation_id`、`conversation_title`、`model`、上下文、缓存与输出速度数值及不可用原因、`quota` 原始字段、`email`、`plan_tier`、`agent_state`、时间戳；**严禁存消息正文、transcript 内容或任何凭据/token**。
- **Harbor UI 消费**：
  - Sessions 右栏预览/摘要与 `i` Details 展示模型、Context %、Cache %、Quota 及更新时间。
  - 未手动重命名的 AGY 会话，在验证归属同一受管前台 run 后优先跟随 `statusLine` 的 `conversation_title` 更新显示名称；当上游 `statusLine` 省略自动标题时，仅按已确认的 `conversation_id` 只读本机绑定历史目录下的 `annotations/<id>.pbtxt` 顶层 `title` 字段作为展示兜底（不读正文、不读 SQLite、不碰凭据、读不到即静默跳过）；手动改名后停止自动同步；标题绝不供应恢复身份。
  - 若 `statusLine` 的 `conversation_id` 与已保存引用不同，仅触发提示/复核，不绕过 Herdr 官方 hook 校验。

**M2 验收标准**：
- 单元测试覆盖 `statusLine` JSON 解析、`remaining_fraction` 与 `remaining_amount` 两类桶渲染、缓存命中率全部边界、快照原子读写与跨 run 隔离、已有 `statusLine` 链式透传。
- 隔离真机验证（`agy 1.5.17`）：确认 `--settings` 不污染全局设置；多轮真实对话后 `agy` 底部与 Harbor Sessions/Details 显示准确指标与自动标题；核查快照文件不含正文或凭据。

---

### M3：AGY 会话启动选项（New session → Options）

**目标**：为 AGY 新建与停机会话提供与 Codex Options 对齐的参数配置，全部字段严格对应 `agy` 官方 CLI flags。

**设计要点**：
- 复用现有表单与 Options 分栏框架（[spec.md](spec.md)、[tui.md](agents/tui.md)），为 `agy` 建独立结构 `agyOptions`（与 `codexOptions` 解耦）：
  - **主表单 `New session`**：`Connection` 固定为只读 `Native` 说明行；`Model` 直接可交互（复用带 `/` 搜索、`r` 刷新、`Inherited` 与 `Custom…` 的选择器，通过 `agy models` 30s 超时拉取并按 `EnvironmentID` + `agy` 版本做 `0600` 本地脱敏缓存）；`Name` 子页展示 AGY 自动标题占位说明；`Options` 摘要不重复展示已在主表单显示的 `Model`。
  - **Execution**：`Mode`（`Inherited / accept-edits / auto / plan`）、`Permissions`（`Inherited / Skip approvals` 对应 `--dangerously-skip-permissions`，默认关闭并明确提示高风险）、`Effort`（当所选模型 ID 已自带档位后缀如 `gemini-4-neon-high` 时，自动联动同族变体切换或标为固定档位，绝不拼出冲突的 `--effort` 参数；未选模型或无后缀模型时提供 `Inherited / low / medium / high / xhigh / max`）、`Sandbox`（`Inherited / On`）；停机会话从 `Details` 打开的 `Antigravity options` 同步保留 `Model` 项。
  - **Workspace**：`Additional dirs`（可重复 `--add-dir`，仅跟当前会话草稿与已创建会话走，绝不写入 Profile 跨项目默认记忆）。
- 创建会话时记录 `agyOptions` 副本，恢复时原样拼入参数；停机会话可编辑下次启动选项；不修改 `~/.gemini/antigravity-cli/settings.json`。
- `Sessions → Details` 分开展示「保存的启动覆盖项」与 M2 上报的「最近实测模型/模式」。

**M3 验收标准**：
- 单元测试覆盖选项校验、持久化、恢复参数拼接、与 Codex Options 隔离及四尺寸 UI 回归。
- 隔离真机验证：带 `--model` / `--effort` / `--mode` / `--sandbox` / `--add-dir` 启动与恢复 `agy 1.5.17`，确认生效且不改写用户全局配置。

---

### M4：Accounts 页的 Antigravity 账号管理

**目标**：替换 [app_accounts_ui.go](../bridge/app_accounts_ui.go) 中的 `Antigravity: Not supported`，在严格遵守「不抓凭据、不调私密接口、纯手动串行」红线的前提下提供状态展示与切号协调。

**设计要点**：
- **第一档（默认开启；行为与官方终端直接运行 `agy` 一致，无额外网络请求、无凭据抓取、无未公开环境变量）**：
  - **状态与额度展示**：Accounts 页的 Antigravity 分组仅消费 M2 `statusLine` 被动快照中的 `email`、`plan_tier` 与各桶额度（`remaining_fraction` / `remaining_amount` 及重置时间）；无快照时明确显示「尚未观测到登录/额度，打开 AGY 会话或运行 `/usage` 刷新」。
  - **串行手动切号协调**：切换账号前，Harbor 通过 Herdr 核查当前受管 AGY pane 活跃态；有运行中轮次则等待或取消，未知活跃态则拒绝。确认全部空闲后，引导/执行官方登出与浏览器 OAuth 登录流程。
- **第二档（可选实验开关，默认关闭；对应 T3 Code 式独立 Profile 文件凭证）**：
  - 仅在用户显式启用实验开关且通过当前 `agy` 版本自检时开放。
  - 每个隔离 Profile 分配独立 `GEMINI_HOME`（按需链接非凭证配置如 `AGENTS.md`、全局 Skills）并注入 `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`（文档与 UI 明确标注此为未公开内部变量，客户端升级可能失效）。
  - **三条硬护栏（无绕过口子）**：
    1. **禁止自动轮换**：仅允许用户手动切换 Profile/账号。
    2. **防 Keychain 静默串号自检**：登录与启动前后核对 token 文件确实落在目标 Profile 目录内、未落入系统 Keychain（防重演 T3 Code `#41973`）；自检不通过立即中止并报错，绝不静默回退到系统 Keychain。
    3. **严格禁止同机并发多个个人 Google 账号**：若本机已有另一个个人 Google 账号的受管 AGY 会话在运行，或存在登录归属未确认的运行中 AGY 会话，**直接拒绝**启动第二个个人账号的 AGY 会话，必须先停止既有会话再切换。
  - 同样禁止直接调用 Google 私有额度接口；每个隔离 Profile 的额度仍只记录自身会话的 `statusLine` 快照。

#### 手动 JSON 导入

状态：基础流程已实现。CLI 与 Accounts 的 `I Import JSON` 共用导入命令，单账号只填写一个文件路径。macOS 隔离夹具已验证入口、单文件确认和取消返回。真实导入、原生 `agy` 续期和模型请求仍待验收。文件选择器和更完整的 Accounts 界面留作后续改进。

- `ah accounts import-agy --file FILE [--email EMAIL] --yes` 接受 `email` 和 `refresh_token` 组成的对象数组。多条记录要求指定邮箱。命令从已安装的 `agy` 读取并校验已知 OAuth 客户端配置。客户端版本无法识别时，可用 `--oauth-client FILE` 明确指定匹配配置。
- 命令仅用于 macOS 或 Linux 当前用户的共享登录。用户先关闭使用该登录的 Antigravity 客户端。Harbor 拒绝在当前工作区有运行中或启动中的受管 `agy` 时切号，并序列化同一用户目录的导入。
- 命令直接连接 Google 的 OAuth 和用户信息接口。确认邮箱后才更新系统凭据及 `agy` 和桌面 App 的回退文件。系统凭据已更新但文件同步失败时报告局部状态，用户可使用有效凭据重新导入或在 `agy` 恢复登录。Harbor 不保存账号名单或源文件副本。文件内容和 OAuth 响应不进入日志。
- 下一次启动原版 `agy` 时由客户端加载登录并直接请求模型。此功能使用 Cockpit v1.5.1 的凭据布局，属于版本相关的兼容入口。需要用实际客户端验证登录邮箱和一次模型请求。

##### 历史参考：Cockpit Tools v1.5.1 的 JSON 格式

以下记录 2026-12-03 调研的 Cockpit Tools `v1.5.1`（`a90b940`）。Harbor 的导入格式以本节上方的说明为准。 [Cockpit v1.5.1 发布记录](https://github.com/jlcodes99/cockpit-tools/releases/tag/v1.5.1)

- **导入文件**接受单个对象或对象数组，读取顶层 `refresh_token` 或嵌套的 `token.refresh_token`。缺少顶层 `email` 时，可从文件名或 Google 用户信息补齐。标记 `pending_oauth` 或 `pendingOAuth` 的条目按待授权资料处理。 [Cockpit 文件导入实现](https://github.com/jlcodes99/cockpit-tools/blob/a90b940894b7fe985759d3d526e9c973f42f7be1/src-tauri/src/modules/import.rs#L921-L1069)
- **粘贴 JSON**也接受单个对象或对象数组。简化解析优先查找顶层 `refresh_token` 或 `refreshToken`。只有嵌套 `token.refresh_token` 的条目可能被当成待授权资料，缺少邮箱时可能被跳过。嵌套格式应走 Cockpit 的文件导入入口。 [Cockpit 粘贴解析实现](https://github.com/jlcodes99/cockpit-tools/blob/a90b940894b7fe985759d3d526e9c973f42f7be1/src-tauri/src/modules/import.rs#L580-L732)

**M4 验收标准**：
- 第一档：单元测试覆盖快照展示（含 `remaining_amount` 桶）、陈旧/缺失态、活跃窗拦截与串行切号；隔离环境验证 Accounts 页正确反映当前登录与额度且零额外 Google API 请求。
- 第二档（若该阶段一并启用）：在独立系统用户或等效隔离 Keyring 环境下实测 `agy 1.5.17` 的 `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`；若无法稳定保证完全不碰系统 Keychain，按仓库规则如实汇报并保持第二档关闭，仅交付第一档。

---

## 3. 明确不做的事（Non-Goals）

- 不把 AGY 接到 Magpie，也不让 Harbor 托管的 Magpie 自动发现宿主 `~/.gemini` 环境、在后台预热/刷新/更新 Antigravity 账号与插件、或代理任何 Antigravity 路由（用户在隔离目录内显式执行的手工 CLI 命令除外）。
- 不做自动账号轮换、自动切号续跑或号池聚合，不在 Harbor 托管多账号后允许同机并发跑多个个人 Google 账号。
- 不复制 T3 Code 的 `daily-cloudcode-pa.googleapis.com` 私密接口额度探测。
- 不做 Antigravity Desktop / IDE 的 ASAR 修改、CDP 注入或汉化。
- 不在未获用户确认前改变既有 Codex / Herdr 行为或合并到 `main`。

## 4. M1 审阅中的范围外事项

- **发布资产**。本地源码构建以工作树的最新源码和补丁为准。四平台预编译 Magpie 资产及 `distribution/dependencies.lock` 在发版前同步。现有锁文件与 Lite 补丁也有摘要差异。这项归入发布准备。
- **Herdr 夹具隔离**。一次审阅误把日常 Herdr 启动脚本传给夹具，脚本覆盖了隔离路径，清理时停掉了日常工作区。该轮结果作废。夹具应核验原生可执行文件及测试服务的归属。四尺寸 TUI 验收仍按 M1 原定标准执行。
- **状态栏测试**。一次全量竞态运行中，`_status` 子进程耗时 1.18 秒并返回 `offline`。状态栏测试保留网关无响应时返回 `offline` 的行为断言，移除针对整个子进程的 1 秒耗时断言。测试进程的超时只用于防止挂起。
