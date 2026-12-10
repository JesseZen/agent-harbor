# UI 实机走查 — 2026-11-17

## 左右箭头组件（2026-12-08）

Extensions 宽屏的 `Env` 和 `Project` 共用单值步进器。左箭头选上一项，右箭头选下一项，点击 Project 的标签或值仍打开选择器。窄屏保持紧凑的一行。`dev-run.sh --demo` 提供 Codex 和 Antigravity 两个可切换的模拟客户端。macOS arm64 的隔离 Herdr 0.9.5 / tmux 验收通过，覆盖外层 160×45、100×30、80×24 和 60×24 的 Extensions（ASCII）和 New session 工作台（默认配色）。

## 首次打开工作区

Sessions 弹窗在加载 Profiles 前读取首次运行状态。新工作区可直接开始，或依次连接备份仓库、预览快照和项目路径、提交恢复。恢复任务在服务端后台继续，重开弹窗接回进度或未读回执。备份接管复用 Settings 的单写者复核，最新快照变化后要求再次确认。

Welcome 的数字键和首次点击只选中选项，Enter 或再次点击当前选项确认。Step 2 的方向键和滚轮浏览快照。Enter、Space 或再次点击光标所在的未选快照才更新恢复摘要。Ctrl+S 使用已选快照，Tab 从项目模式返回时落到已选快照。Step 1 和 Step 2 的未保存编辑，以及 New session 草稿，使用同一个居中确认弹窗。取消后返回原输入和焦点。

macOS arm64 的隔离 Herdr 0.9.5 / tmux 3.6b 弹窗在外层 `160×45`、`100×30`、`80×24`、`60×24` 通过 Step 1 顶栏点击拦截、取消保留输入和确认退出。New session 工作台回归也通过同四种尺寸，覆盖草稿取消和丢弃。Step 2 的选择与恢复请求由 Go 模型夹具覆盖。真实仓库恢复及远端验收待复测。 [交互测试](../bridge/app_first_run_test.go) · [工作台弹窗测试](../bridge/tests/new_session_workbench_popup.py)

## Sessions 会话内容搜索

Sessions 首屏先展示列表，后台为已归属的会话预热内容，覆盖 Archived。定时和手动刷新复用上次快照。树形、Flat、自定义分组和 Archived 共用匹配排序。搜索暂时展开命中子节点的祖先。清除元数据查询保留已选子会话，清除内容查询恢复折叠。只有首次预热期间的空结果显示搜索提示。后台刷新使已选项消失时锁住操作目标，Archived 的 More 菜单退回列表，等待用户明确选择。

macOS arm64 隔离 Herdr 0.9.5 / tmux 3.6b 弹窗使用合成 Codex Profile 历史，覆盖外层 `160×45`、`100×30`、`80×24` 和 `60×24` 的内容命中、清除恢复折叠和 Archived 搜索，并在宽窗实测 `r` 更新片段。既有 Sessions 层级弹窗脚本在同样四个尺寸通过彩色和无色 ASCII 回归。Linux、远端工作区和真实客户端持续写入待验。

抽审修复后以带 SGR 的合成历史复测外层 `160×45`、`80×24`。混合查询定位到正文词，清除后恢复内容搜索前的折叠。CLI JSON 仅返回会话记录，SGR 参数无法命中。定向 Go 回归另覆盖 Archived More 的失效目标保护和元数据搜索清除时的子会话选中恢复。

滚轮回归在 macOS arm64 隔离 Herdr 0.9.5 / tmux 3.6b 的上述四种尺寸通过。每次注入 200 个 SGR 滚轮帧，列表滚动，搜索保焦且保留已有文字，随后输入的 `[<1;2;3M` 正常显示。独立 PTY 验证了拆开的 ESC 与 SGR 尾部。Go 回归覆盖跨 256 B 边界、X10 和 133 条 × 64 KiB 的搜索更新。

用户复测发现慢分包仍会串码，滚动期间的行高亮也会间歇消失。本轮 macOS PTY 以 35、51、150、350 ms 延时复测 ESC 和 CSI 分包。超时后的单块 SGR 尾部恢复为滚轮，查询仅执行原本独立 Esc 的清除动作。逐字输入、bracketed paste、坏帧重同步和带数据的 EOF 均有 Go 回归。200 个混合帧（1,200 个原始事件）逐帧校验高亮与 hit map，89 帧达到滚动边界。隔离 Herdr 0.9.5 / tmux 3.6b 在四种外层尺寸上各注入 600 个 SGR 事件并滚到底，搜索保焦且接收逐字输入和粘贴。原用户桌面的物理鼠标链路、Linux 和远端 Herdr 待复测。

## `Extensions › 5 Rules & Agents`（2026-12-04）

第 5 栏已接入 Shared、Codex Profile 与 Antigravity。列表显示来源和缺失状态，详情显示文件路径、Codex override 优先级和正文。`a` 打开创建表单，`E` 调用外部编辑器并在退出后刷新。

macOS arm64 的隔离 Herdr 0.9.5 / tmux 3.6b 弹窗在 `160×45`、`100×30`、`80×24` 和 `60×24` 通过彩色与无色 ASCII 验证。宽屏用假编辑器核对实际路径和刷新结果，并通过创建表单写入 Codex agent。定向 Go 测试覆盖 Git worktree、Profile 隔离、AGY 两种 agent 布局、Shared 引导、缺失规则的编辑和 CLI。Linux 及客户端加载新模板待实测。 [弹窗验收脚本](../bridge/tests/extensions_popup.py)

## `Extensions › 3 MCP Servers` 预设（2026-12-05）

Codex Profile 的 `a Add` 提供 Browser / Chrome DevTools、Computer Use / OpenAI 和 Custom MCP。确认页固定显示目标 Profile。浏览器可在独立 Chrome 和已运行的 Chrome 之间切换。返回列表会选中新增或已存在的条目。`t Probe` 显示连接状态，`v Verify` 记录用户在 Codex 中实际测试的结果。切换 Profile、编辑配置或修改服务会清除相应的本次检查结果。第 5 栏改为 `Instructions & Agents`。

macOS arm64 使用隔离 Herdr/tmux 验证外层 `160×45`、`100×30`、`80×24` 和 `60×24` 的彩色及无色 ASCII 流程。真实 Codex 0.174.0 使用 Harbor 生成的隔离 Profile 配置，已通过 Chrome MCP 打开测试页并读回标题和正文。同一隔离 Profile 的真实 OpenAI Computer Use 经会话审批后，以计算器窗口的按钮输入 `1 + 2`，从无障碍树读回 `3`。已运行 Chrome 的附加模式覆盖界面配置，真实连接待验。Linux 和远端待验。 [弹窗验收脚本](../bridge/tests/extensions_popup.py)

## 合并 main 后的 Accounts 与 Connections（2026-12-04）

- Accounts 保留登出后的全部名册，刷新额度也只清除激活标记。Codex 额度按账号更新，单行 401 和超时使用合并列。隔离 Herdr/tmux 用四种外层尺寸验证登出、重新选用保存账号、失败重试与回环 OAuth 续期。 [验收步骤](../bridge/tests/README.md#accounts-popup)
- Antigravity 分组和详情保留 `I Import JSON`，用终端输入路径并确认。导入参数、确认和凭据应用已通过定向 Go 测试。真实账号导入仍待验证。
- Connections 在托管实例摘要提供 WebSocket 状态行和固定底栏 `v`。macOS arm64 的隔离 Herdr/tmux 复测覆盖四种外层尺寸和实际托管 Magpie 重启。外部实例保持地址去重并沿用已有的管理入口。
- 选中已验证的托管网关时，41 列弹窗的底栏首行同时提供 `↵ Manage` 和 `v Codex WebSocket`。Go 回归验证了两处热区，隔离 Herdr/tmux 在外层 80×24 实际点击了两个入口。

## Codex 本地登出与删除已保存登录（2026-12-06）

当前账号池由 Harbor 原生读写（已移除外部 `codex-auth` 二进制）。列表和删除通过离线配置校验，删除先读回名册再清理目标快照。登出在 `Profile → auth.lock → auth.json.lock` 双锁内重验身份，Esc 可取消忙窗口自动复查和锁等待。

`o` 和 `Not signed in` 行打开 **Log out locally**，确认显示当前 Profile 和实际正在使用的 workspace。底栏 `y` 或点击确认，Enter 或 Esc 取消。忙窗口保留等待与取消，活动未知时拒绝写入，完成后逐窗显示 `Live sign-out was not verified`。

Codex 已保存账号行与 Details 的 `x` 打开 **Remove saved login**。HTTP 401 行仍可删除，当前登录需先切换或本地登出。确认固定绑定 Profile 与完整 `account_key`。读回更新名册并保留其他行额度，旧刷新回包会被丢弃。

macOS arm64 隔离 Herdr 0.9.5 / tmux 3.6b 使用原生 Codex 0.174.0、Magpie 候选与无 `codex-auth` 的原生 Go 候选包，已复测 `--saved-only`（外层 160×45、100×30、80×24、60×24：原生登出对照 1 次撤销、Harbor 路径 0 次撤销、同邮箱双 workspace 可用与 401 删除、CLI JSON）、`--renewal`（非活跃 401、主动续期与联合 Magpie 会话）以及 `--live-switch native` / `--live-switch magpie`（忙时取消、等待后切号、同窗口同会话续跑）。Linux、远端与真实 ChatGPT 账号仍待验。 [弹窗验收](../bridge/tests/README.md#accounts-popup)

## CNB 实机渲染整改（2026-12-04）

基于 `1098a21` 的工作树已修复回滚选项和凭据标签裁切、恢复候选证据排序、移除影响提示、Hook 过期校验、Sessions 树密度与详情右框，并精简 Extensions、Connections、New session / Options、CLI clients、Settings、Accounts 和 Profiles 的显示。ASCII 滚动条使用 `|` 和 `:`。

串行专项 Go 测试已通过。macOS arm64 的隔离 Herdr 0.9.5 / tmux 实机测试通过备份、恢复与移除、Sessions 树、Extensions、远端向导、Models、New session、CLI clients 和 Accounts 的外层四尺寸流程。Extensions 和 Review 另通过无色 ASCII 流程。独立顶栏脚本在等待旧启动横幅时超时，顶栏回归由 Go 测试及上述弹窗流程覆盖。CNB Linux amd64 的更新后画面待按受影响页面定向复看。

## TUI 共享组件底座（Bubbles + Glyph）与全仓旧页面合流（2026-12-03）

已实现（共享组件层 `bridge/app_ui_{progress,columns,multiselect,inline_bar,list}.go` + `bridge/app_secondary_ui.go`，均附最小调用示例与单测）：
- **共享双栏容器（`bridge/app_ui_columns.go`）**：提取自 `Options` 双栏样板，统一 `resolveUIColumnLayout` 分栏断点（默认 `>= 90` 列）、列宽比例、通底 `│` 分隔线（ASCII `|`）、`bubbles/viewport` 右栏只读滚动、`< 90` 列滚动条前 1 格呼吸间距、右栏鼠标热区 X/Y 偏移换算、`▸ Title`（`brand` 粗体）激活头与非激活栏降亮、以及窄屏 `singleColumn` 回退。
- **Glyph 多选内核适配（`bridge/app_ui_multiselect.go`）**：引入适配上游 Glyph `multi-select` 源码与单测（组件提交 `bdf0c6214d80`，保留 MIT 许可证头），复用按稳定 `Value` 存勾选、过滤隐藏不丢勾选、原始顺序输出与窗口裁剪内核，扩展 `Installed`/`ReadOnly` 行状态；外观与交互统一为 Harbor `> [✓]`（ASCII `> [x]`）、`groupBand` 计数、`Space`/`Enter` 与鼠标两步勾选，默认不抢 `a`/`Tab` 键（底层保留可选 `ToggleAllVisible()`）。
- **共享内联档位条（`bridge/app_ui_inline_bar.go`）**：提供 `uiInlineChoiceBar` / `(*uiPage).inlineChoiceBar` / `renderInlineChoiceBar`，收拢 `:prev`/`:seg:<i>`/`:next` 鼠标热区、窄宽围绕当前选中项滑动窗口、截断省略号禁点、`< 90` 列滚动条留白及 `NO_COLOR=1`/`AGENT_HARBOR_ASCII=1` 退化，彻底消除 `app_new_ui.go` 中重复的 `formatInlineChoiceBar`。
- **共享可搜索/分组列表与视口文档（`bridge/app_ui_list.go`、`bridge/app_secondary_ui.go`）**：基于 `bubbles/textinput` 框线搜索 + `bubbles/viewport` 连续滑动窗口提供 `uiListState` 与 `(*uiPage).list`，支持搜索框保焦 `↑/↓/PgUp/PgDn`、四层逐级 `Esc`、`groupBand` 不可选混排与首项置顶捎入、`WindowStartFn`/`pinList` 防跳屏两步鼠标点击、窄屏主标识符优先列宽预算与单行空态；`secondaryDocument` 保持跨页原签名兼容，底层迁至 `withViewportFooter` + `clampScroll`（含跨行 ANSI SGR 平衡闭合与预框线窄屏自适应）。

已实现（业务页面改造与服务收敛，全仓业务页面遗留 `p.field(...)` 调用清零为 **0 处**）：
- **M1（`Options` + `CLI clients`）**：`app_codex_options_ui.go`、`app_agy_options_ui.go` 与 `app_cli_ui.go` 接入 `app_ui_columns.go`（放行宽屏 `cli-clients` `Tab`/`Shift+Tab` 切焦右栏键盘滚动）；`cli-updating` 改用共享 `uiProgressBar` + `withViewportFooter`；抽离 `cli_service.go` + `cli_service_mock.go` 并固定 `cli-clients.lock → cliJobLock` 锁序消除取消与激活竞态，支持 `wheelBurstMsg` 多步滚轮合并。
- **M2（`Remote` Step 2 + 服务校验同构）**：`Remote › Step 2`（`AI CLIs` 与折叠 `More CLIs`）接入 `uiMultiSelect`（保留 `a Advanced` 不冲突）；`remote_service.go` 与 `remote_service_mock.go` 统一请求/探针校验同构与已装/仅手动 CLI 过滤。
- **M3（`Connections › Models`）**：`app_model_race*.go` 全面切入 `uiListState` + `(*uiPage).list`。
- **M4（`Magpie` / `Review` / `Session edit` / `Profiles` / `Enter recovery` / `Remote` 双栏与移除页）**：清零网关、会话恢复/移除确认页（D3 方案 A：纯只读对齐 `uiReadOnlyKV` + 自适应 `groupBand` + `withViewportFooter`，保住 `Enter` 唯一主确认语义）、运行中重配确认、Profiles、冲突恢复页及远端机器移除页全部遗留 `p.field` 与装饰 emoji；`Remote` 列表与 Step 1/2 双栏切入 `app_ui_columns.go`；修复 `magpie-confirm` 确认后残留 `conn:esc` 焦点，补强 `hasUnchosenRecoveryConflict()` 防止被阻断冲突态提前露出恢复命令，并在 `Details` 返回确认页时重装 `200ms` 防穿透锁。
- **M5（`Extensions` 子域拆分 + D4 方案 B）**：将宿主路径解析、钩子模板与命令解析收进 `extensionsV2Service` + `extensions_service_fake.go`（消除 UI 线程同步 `EvalSymlinks`）；将原 6727 行单文件拆分为 `app_extensions_{ui,skills_ui,hooks_ui,mcp_ui,plugins_ui}.go`，清零 35 处旧 `p.field`，主屏换 `app_ui_columns`、6 个子选择器换 `app_ui_list` + 独立滚轮视口 `extPickerViewport` + `app_ui_inline_bar`、预览换 `withViewportFooter`；将 `Add Workspace Event Hook` 的 `Events` 升级为 Glyph `uiMultiSelect` 勾选框并统一 `extensions-add` 表单外壳，完整保留 AGY Profile 隐藏不支持动作与只读插件禁 `$EDITOR` 边界。
- **M6（`New session` / `Sessions` / `Accounts`）**：`New session` 接入 `app_ui_columns`、`app_ui_list` 与 `app_ui_inline_bar`（新增窄屏 `new-catalog` 档位条热区与右抽屉滚动 `pinList` 防跳行）；`Sessions`（保留两层父子调用树、折叠冒泡与彩色实时预览自管结构）与 `Accounts`（详情 5h/7d 进度条接入 `renderProgressBar` + `withViewportFooter`）对齐 `clampScroll` 与 `< 90` 列滚动条 1 格呼吸间距。

验证结果（macOS arm64 + GitHub Actions）：
- 本地 macOS arm64 隔离 `env -i` 下各模块专项 Go 单测、`GOWORK=off go vet ./...` 全部通过。
- 基于 `bridge/tests/popup_harness.py` 的隔离真实 `Herdr 0.9.5` / `tmux` 外层四尺寸（`160×45`、`100×30`、`80×24`、`60×24`，覆盖彩色、`--no-color` 与 `--ascii`）实机弹窗验收套件（`cli_clients_popup.py`、`remote_ssh_popup.py`、`model_race_popup.py`、`review_popup.py`、`session_reconfigure_popup.py`、`connection_popup.py`、`extensions_popup.py`、`new_session_workbench_popup.py`、`sessions_hierarchy_popup.py`、`accounts_popup.py`）全部通过。
- GitHub Actions `checks.yml` 云端全量回归同步运行核验。
- 本次实机问题已修复。Accounts 登出保留两条保存记录，New session 缩窄后保留抽屉和搜索并在离开已修改的表单前确认，Sessions 搜索保留行光标，Extensions 项目滚轮同步确认目标，Profiles 支持按可见行数翻页。定向 Go 回归通过。macOS arm64 隔离 Herdr 0.9.5 / tmux 3.6b 外层四尺寸实机复测通过，Accounts 使用真实 Codex 0.172.0、codex-auth 0.4.0 与合成账号。

未完成实现与待跨环境验证边界：
- **本轮计划内未完成 UI 实现项**：无（`bridge/app_ui.go` 仅保留底层定义，业务页面旧 `p.field` 调用已清零）。
- **待补平台与渲染证据**：`bridge/tests/render_terminal.cjs` Unicode 15 PNG 批量重渲染归档、Linux amd64 / 真实跨机远端 SSH 工作区弹窗实测、真实线上 OAuth / AGY 多账号实切、以及原生终端字体像素截图（当前实机证据为真实 Herdr/tmux PTY 脱敏 ANSI）。

## `Connections › Remote machines` 安装进度页与共享 `Bubbles` 进度/视口试点（2026-12-02）

已实现（`bridge/remote_service.go`、`bridge/remote_service_mock.go`、`bridge/remote_install.go`、`bridge/remote_install_test.go`、`bridge/app_ui_progress.go`、`bridge/app_remote.go`、`bridge/app_remote_ui.go`、`bridge/app_remote_test.go`、`bridge/tests/remote_ssh_popup.py`）：
- **服务契约与共享 Mock（`remoteMachineService.RunRemoteSetup`）**：抽离 `remote_service.go` 与 `remote_service_mock.go`，明确长任务进度统计（`summarizeRemoteSetupProgress`）、取消语义（`remoteStepCancelled` / `remoteSetupCancelled`，`Unwrap()` 保留 `context.Canceled` 且 `IsNetwork: false`，与子进程内部超时 `remoteSetupFailed` 严格区分）、断点复用（`remoteSetupCheckpoints` + `withRemoteSetupCheckpoints`，切换 CLI 源保留已完成的 Harbor/工作区/Herdr 保存与已装 CLI，切换上游安装方式或目标自动失效）与终态结果 `remoteSetupResult`；真实 `harborService` 与 `mockRemoteMachineService` 通过契约一致性单测。
- **共享 `Bubbles` 进度条与视口封顶滚动（`bridge/app_ui_progress.go`）**：基于 `bubbles/progress`（`ViewAs`）提供 `uiProgressBar` / `(*uiPage).progressBar`，统一映射 `harborPalette` 语义色（运行 `brand`、成功 `ok`、取消 `warn`、失败 `bad`），支持 `NO_COLOR=1` 与 `AGENT_HARBOR_ASCII=1`（`#`/`-`）并在 `< 90` 列窄窗自动预留右侧滚动条 1 格呼吸间距；基于 `bubbles/viewport` 提供 `withViewportFooter` 与 `clampScroll`，消除越底翻滚累积幻影偏移的问题。
- **Step 3 进度页降噪与五态交互（`remote-add-progress`）**：
  - 双行固定顶栏（`PinnedTop = 2`：第 0 行标题 + 右上角 `← / ✕`，第 1 行 `1 Target › 2 Check & setup › 3 Connect`）；步骤行去除 `[ ]`/`[✓]` 括号噪音，改用单字形语义状态（`✓`、`●`、`○`、`×`、`-`、`!`）与单行按单元格截断；
  - 拆分双通道进度流（有界旧帧淘汰 `steps` + 容量 1 独立 `done`），高并发回调与中途关窗绝不阻塞且永不丢终态；
  - 区分保存机器前取消（`Setup cancelled. No machine was saved.`，`r` 断点重试 / `Esc` 返回）与保存机器后装 CLI 期间取消（`Setup cancelled during CLI install. Saved "<name>" in Herdr.`，额外提供 `d Skip CLI & done`），不再把用户取消渲染成红字 `Failed:`；保留网络失败 `Tip:`、`m China mirror`、`s Local upload` 与 `i` 可滚动 `Diagnostic log`。

验证结果（macOS arm64）：
- 隔离 `env -i` 下 `sh bridge/test-local.sh`、`GOWORK=off go vet ./...` 与 `-race` 回归组（含 `TestRemoteSetupServiceContractParity`、`TestRemoteWizardProgressWithRealHarborService` 及 8 尺寸 × 彩色/`NO_COLOR`/`ASCII` 帧矩阵）全部通过。
- macOS arm64 隔离真实 Herdr `0.9.5` / tmux 四尺寸门禁 `bridge/tests/remote_ssh_popup.py`（外层 `160×45 → 104×33`、`100×30 → 56×21`、`80×24 → 40×16`、`60×24 → 45×15`，彩色 + `--no-color` 共 68 帧脱敏 ANSI，实跑真机 `herdr machine add` + `remote-client-bridge`、运行态、保存前后取消态、失败展开日志滚动、切中国源/跳过 CLI 重试与成功保存入侧边栏）全部通过并逐帧核对。

待验证项：
- `render_terminal.cjs` Unicode 15 PNG 批量重渲染、CNB Linux amd64 真实跨机 SSH 建连复测与原生终端像素截图；后续批次继续将 `uiProgressBar` 推广至 `CLI clients` 更新页并提取双栏容器。

## Connections › Magpie gateways › Codex WebSocket（2026-12-03）

- 选中 Harbor 托管网关后，点 `Codex WebSocket` 行或按 `v` 保存开关。运行中显示待生效状态，原有 `x`、`s` 流程重启时应用。外部实例由实例所有者维护。
- macOS arm64 隔离 Herdr 0.9.5 / tmux 实测外层 `160×45`、`100×30`、`80×24`、`60×24` 的显示和保存，并通过真实候选 Magpie 验证了 TUI 停止、启动后状态变为 `On`。真实登录和远端实机待验收。

## `Settings › Snapshots & backup` 安全快照、云网盘增量备份与回滚工作台（2026-12-02）

已实现（`bridge/backup_*.go`、`bridge/restore_cli.go`、`bridge/app_backup.go`、`bridge/app_backup_ui.go`、`bridge/app_backup_test.go`、`bridge/app_settings.go`、`bridge/distribution.go`、`bridge/herdr.go`、`bridge/service.go`、`bridge/main.go`、`bridge/tests/backup_popup.py`、`bridge/tests/backup_e2e_linux.py`）：
- **`Settings → Environment & Profiles` 入口与实时状态摘要**：新增 `Snapshots & backup` 项，按实时状态展示 `Not configured`、`Auth pending · Manual`、`Every <N>m · Last HH:MM`、`Manual · Last HH:MM`、`Drive unmounted` 或 `Last backup failed`；在 `80×24`（内宽 41 列）窄屏下左侧标签与右侧状态平稳省略共存。
- **内嵌子页、仓库初始化与策略步进器**：
  - 复用 `settingsModel` 内嵌子页路由、第 0 行固定 `PinnedTop = 1` 与右上角 `←` / `✕` 控件（在途备份/恢复 `busy` 期间拦截 `✕` 与 `Ctrl+C` 防中断损坏）；
  - `Configuration` 分组采用共享 `groupBand` + `controlRow`：`Repository` 钻取配置 URI、口令文件路径或掩码口令初始化（`init`），`Schedule`（`Manual / 5m / 15m / 30m / 60m`）、`On workspace/session stop`、`Before ah update`、`Include projects`、`Include credentials`（开启时追加单行加密与凭据范围披露）；未保存修改以琥珀色 `warn` 标记，`Ctrl+S` 保存并同步启停 `_backup-daemon`，离开未保存草稿触发二次确认；
  - `Recent snapshots` 分组列出已完成（`harbor-complete`）快照，`b` 立即增量快照，`r` 刷新，按 `Enter` 基于 `(snapshotID, overwriteProjects, generation)` 绑定异步执行 `--dry-run` 预览，使用共享 `choiceRow` 提供 `[1] Restore Harbor state & Profiles only` 与 `[2] Restore Harbor state & overwrite project files` 及 `[x] Stop running sessions before rollback` 确认回滚。
  - 配置已有其他工作区快照的仓库，或在恢复或替换后选择 `b Take over & back up`，均进入同一确认页。页面显示仓库和最近完成的快照。`y` 执行接手，`Esc` 返回原页。快照在确认期间更新时，会显示新快照并再次等待确认。
- **CLI 与跨机恢复重绑定（`ah backup` / `ah restore`）**：完整支持 `restic` + `rclone`（`-o rclone.program`）云网盘与本地/外接 SSD（`TargetFilesystemID` 挂载核验、`skipped_unmounted` 零误创目录）、SQLite `.backup` 在线热备、项目硬链接/拷贝暂存防竞态、`$CODEX_HOME/accounts/` 等宿主路径凭据隔离、同机 `pre-rollback` 兜底快照与本机排除凭据保留、以及异机空目录/`remote prepare --native` 工作区的 `WorkspaceID`、目录 inode、`ClaudeEnvironment`/`AGYEnvironment`、托管 Magpie `CodexCallerOnly`、隔离 Herdr hooks 与 Codex SQLite `threads.rollout_path` 前缀重绑。

验证结果（macOS arm64 + CNB Linux amd64）：
- 隔离 `env -i` 下 macOS arm64 与 CNB Linux amd64 的 `GOWORK=off go vet ./...` 及 `-race` 专项回归组（`TestBackup*`、`TestRestore*`、`TestSettings*`、`TestDistribution*`、`TestHeaderControls*`）全部通过。
- macOS arm64 隔离真实 Herdr `0.9.5` / tmux 四尺寸门禁 `bridge/tests/backup_popup.py`（外层 `160×45 → 105×33`、`100×30 → 57×21`、`80×24 → 41×16`、`60×24 → 46×15`，含在途 `busy` 关窗拦截与等待预览期间四尺寸动态缩放）全部通过，保留 9 帧脱敏 ANSI。
- macOS arm64 隔离 Herdr `0.9.5` / tmux `3.6b` 弹窗使用真实 restic `0.18.0` 验证了外来仓库接手的四尺寸、取消和快照更新后的重新确认，以及实际原地替换后暂停写入、接手并创建首份备份。本地仓库的只读快照列表使用 `--no-lock`。CNB Linux 和 OCI 实仓接手待验证。
- CNB Linux amd64 真实端到端门禁 `bridge/tests/backup_e2e_linux.py`（真实 `restic 0.18.0`、`rclone v1.60.1` 回环 WebDAV、`sqlite3 3.46.1`、`Herdr 0.9.5`、原生 `Codex 0.172.0` 与 `Claude Code 2.1.332`）全部 6 道门禁通过，验证销毁原工作区后从 WebDAV 云端恢复并以原 UUID 真实续接第 2 轮对话携带第 1 轮上下文。

待验证项：
- Unicode 15 PNG 批量重渲染、真实第三方商业网盘线上 OAuth 速率限制、真实已登录 AGY Keychain 跨机手动重登后的 `--conversation` 续接与原生终端像素截图。

### Replace current workspace（2026-12-05）

已实现独立 `w Replace workspace` 入口，只对快照与当前 Profile registry 的 `WorkspaceID` 均有效且不相同的快照显示；原有 `Enter` 回滚流程不变。共享确认页列出来源/当前 WorkspaceID、待替换状态、完整经复核的受管会话清单（长列表通过 `PgUp/PgDn` 查看）、保留共享配置与暂停备份写入；项目文件默认恢复到新同级目录，覆盖现有项目需单独选择并用 `o` 再确认。

恢复复用现有提取和重绑定引擎，在暂存目录校验快照与 Profile/Session 身份后才启动 detached server worker。worker 复核 WorkspaceID 与会话停止清单、停止实际受管会话后切换；日志支持在下一次恢复前回退中断事务，成功时把旧状态与受影响项目文件保存在 `backup/replace-archives/`。通过 `ah backup replace-rollback --job-id <JOB_ID>` 可先预览再用 `--yes` 由服务器恢复旧状态；该过程也保留刚被替换的状态作为下一份回退归档。当前状态目录、远端 `remote-context.json`、Herdr 启动入口与备份仓库配置保留，接手授权保持暂停。

Go mock 覆盖取消、未知/同工作区快照隐藏入口、超过三项的完整停止清单滚动、连接/Conversation 身份保留、相同目录不同 WorkspaceID、预览后目标和停止清单变化、默认新目录、覆盖二次确认、状态切换注入故障回退、detached job 持久结果与旧状态/项目文件回退，以及八种视口 × 彩色/`NO_COLOR`/ASCII。macOS arm64 隔离 Herdr 弹窗验证了本地快照原地替换及后续写入接手。真实客户端、远端入口重连和旧会话打开待验证。

### 同机回滚任务重连

原生隔离 S3 的同机回滚提交后可关闭设置页。重开备份页按 `u` 查看任务进度或完成结果，需要凭据时显示遮罩输入。继续执行沿用保存的任务 ID 和已复核的快照与路径。Go 回归覆盖重新打开、粘贴、过期回复、Unix socket 查询和临时凭据传递。真实弹窗和跨机验收待跑。

## 冲突恢复目标选择与 `Sessions` 停机冲突提示（2026-12-01）

已实现（`bridge/app_ui.go`、`bridge/app_enter_recovery.go`、`bridge/app_review_ui.go`、`bridge/sessions_presentation.go`、`bridge/app_sessions_ui.go`、`bridge/app_view.go`、`bridge/enter_recovery_test.go`、`bridge/tests/query_recovery_real.py`）：
- **共享单选控件 `uiChoiceRow` / `(*uiPage).choiceRow`**：提供统一的单选圆点（`> ●` / `  ○`，ASCII 退化 `> (*)` / `  ( )`）、快捷键角标 `[1]` / `[2]`、主标签与按单元格宽截断的 muted 附注、全行悬停 `selBg` 与不重叠右侧滚动条的点击热区；禁用态隐藏数字角标并使用 `×` / `(x)` + `unavailable` 明确区分（零点击热区），完整支持 `NO_COLOR=1` 与 `AGENT_HARBOR_ASCII=1`。
- **`Choose recovery target` 交互与防跳动**：
  - 保留初始 `recoveryCursor == -1`（必须显式选 1/2 才启用确认），将候选项上方提示固定为 1 行高度（未选时 `warn` 色提示选 1 或 2，选后切换为同高 `section` 色中性提示，彻底消除选中后整页上跳 1 行）；
  - 补全候选项区分元数据：用 grapheme 安全的 `shortConversationID` 展示短 ID（不露完整 UUID，并对标题中嵌入的大小写候选 UUID 做缩写脱敏），修复 `Conversation.Status == "conflict"` 时漏掉 `Originally saved` 的 `ObservedAt` 时间戳，AGY 候选项依次回退读取 `.pbtxt` 注解标题与匹配 `ConversationID` 的 `AGYStatus` 标题/时间；
  - 高度 `>= 16` 时在候选项与只读会话字段间加入共享 `groupBand("Session", "")` 分隔，`44×12` / `46×15` 紧凑高度省去横条以保留全部选项与底栏；
  - 统一 `showRecoveryCommand()` 守卫，确保未选目标前摘要页与 `i Details` 均不提前展示恢复命令；
  - 存在 `b Use recorded model` / `a Use saved conversation` 且主确认动作禁用时，优先排列活跃动作并在 `< 46` 列收紧禁用标签，确保 `Details` / `Cancel` 在 `41`–`57` 列均不丢热区。
- **`Sessions` 停机冲突统一资格判定与可操作提示**：抽出共享 `sessionHasRecoverableConflictChoice`（要求非 External/Archived/Running、无离线告警、已启动、有 Profile 绑定、`Presence` 为 `historical_exit`/`confirmed_exit` 且存在 2 个有效候选），在宽屏右栏预览（非搜索焦态）与 `i Details` 明确提示 `Press Enter to choose which conversation to resume.`，并将 `Sessions` 底栏主动作收敛为满足资格才显示 `Choose recovery target`（否则退回 `Check recovery`）。

验证结果（macOS arm64）：
- 隔离 `env -i` 下 `GOWORK=off go vet ./...` 与 `-race` 专项组（`TestChoiceRow*`、`TestEnterRecovery*`、`TestReview*`、`TestSessionsPreviewStoppedConflict*`、`TestCodexSelection*`、`TestStoppedPreview*`、`TestHeaderControls*`，覆盖 `44×12`/`41×16`/`46×15`/`57×21`/`105×33` 彩色/`NO_COLOR`/`ASCII`、CJK 截断边界、TrueColor `selBg`、滚动条热区边界、Magpie 缺 Profile 窄屏底栏与 AGY `Details` 命令守卫）全部通过。
- 隔离真实 Herdr `0.9.5` / tmux 四尺寸（外层 `160×45`、`100×30`、`80×24`、`60×24`）使用编译版 `agent-harbor` 实测通过并完成 Chrome TrueColor ANSI 重渲染目检，核对宽屏右栏可操作提示、`Choose recovery target` 未选/选 `1`/切 `2` 零跳动、`Session` 分隔条及 `60×24` 紧凑收束。

待验证项：
- `query_recovery_real.py` 实机端到端、Unicode 15 PNG 渲染复核、Linux amd64 / 远端工作区实机、真实登录态 AGY 冲突恢复与原生终端像素截图。

## Claude Code Stage 3（2026-12-01）

| 入口 | 已实现的行为 |
| --- | --- |
| New session | Claude Code 支持 Native 和 Magpie。Native 使用绑定 Profile 的配置和登录。Magpie 显示 Instance 和 API 模型，宽屏使用右栏抽屉，窄屏打开单列选择器。 |
| Magpie 模型选择 | 核验网关的 Antigravity 隔离和禁用账号发现声明，仅显示固定 `<provider>/<model>`。首次应用前，借用已有的辅助路由披露和确认；网关离线、身份变更或缺少隔离时显示原因。 |
| Sessions / Details | 展示记录中的 Magpie 实例和模型，Details 提供配置目录和保存的恢复命令。Sessions 按 `O`，Details 按 `o` 在原实例内换模型。宽屏 Sessions 的 `o` 切换 Context 预览。停止的会话直接保存，运行中需确认停止并恢复原 UUID，Working 状态确认时提示中断。 |
| Resume conversation | 显示原实例、模型、Profile 配置目录和 `claude --resume <UUID>`。网关或模型不可用时可修复后按 `r` 复查，启动失败后可在原页重试。 |

隔离的 macOS arm64 Herdr 0.9.5 / tmux 门禁使用合成 Claude 和回环 Magpie，
通过外层 `160×45`、`100×30`、`80×24`、`60×24` 四种尺寸。
覆盖了模型过滤、缺少隔离声明、辅助路由确认、带会话级 `--settings` 创建、
停止后换模型、模型下架阻断及恢复后提交同一 UUID。Go 测试覆盖 Working 确认、
含糊身份阻断和恢复重试。真实 Claude / Magpie 并发路由与 Linux / 跨机运行
由 [Stage 3 验收条件](claude-code-spec.md#53-阶段-3-验收条件) 单独记录。

## Claude Code Stage 2（2026-11-30）

Profiles 可新建独立 Claude 环境。选择 Claude Code 后，New session 会在有多个
可用 Profile 时显示 Profile 步进器，宽屏可用 Tab 进入右栏抽屉。提交使用旧版
Codex-only 独立 Profile 的草稿时补建 Claude 目录。切换 Profile 或提交失败会清除草稿里的恢复准备选择。
新建与恢复准备按草稿显示独立或共享配置说明。恢复确认按会话保存的 Profile 说明登录和外部写入者的核查范围。

Accounts 优先检查当前 Profile 已有的 Claude 绑定，缺少绑定时使用第一个已注册的
Claude 绑定。核对 `configDirectory` 后显示登录状态，缺少该字段时显示未验证。
页面引导用户在对应 Profile 的 Claude 终端登录。
`r` 与 Codex、Antigravity 一起刷新状态。检查只读，切换 Profile 后丢弃过期结果。

macOS arm64 上，隔离 Herdr 0.9.5 / tmux 与合成 Claude 通过
`160×45`、`100×30`、`80×24`、`60×24` 弹窗验收。覆盖创建两个独立
Profile、切换共享与独立 Profile、按选定绑定启动并准备 hook，以及 Accounts
切换与刷新。旧版 Profile 的实机回归确认 `n` → `Esc` 保持注册表和目录原样，
再次打开后 `Ctrl+S` 补建目录并启动合成 Claude 会话。

双 Profile 的官方账号登录、macOS Keychain、Linux amd64 凭据文件与跨机 SSH
隔离仍待按 [Stage 2 验收条件](claude-code-spec.md#43-阶段-2-验收条件) 验证。

## Claude Code Stage 1（2026-11-29）

仅安装 Claude Code 的工作区可打开 Harbor。新建表单将 Claude 列入
`Supported`，使用专属现有环境 Profile。Connection 和 Model 只读，登录、
模型与目录信任在 Claude 终端处理。恢复准备沿用 Prepare、Skip、Cancel。
未绑定或借用 Codex 环境 ID 的旧 Claude 会话可在 Profiles 核对原配置路径并认领。
Accounts 指引用户回到原生终端。Extensions v2 选中 Claude Profile 时使用
Shared 范围，暂无 Claude 专用范围。

Sessions 在目录信任提示期间显示 Pending ID。正式上报后，恢复确认展示
`claude --resume <UUID>`、Profile 和配置目录。连接摘要变更会提示复核。
冲突选择保留原 UUID 与上报 UUID；Details 展示配置证据和会话切换记录。

macOS arm64 隔离 Herdr 0.9.5 / tmux 3.6b 四尺寸弹窗验证通过。
真实 Claude Code 2.1.332 使用回环 Messages 服务与合成凭据验证目录信任、
正常退出及工作区重启后的上下文恢复、`/clear` 与 `/resume` 切换、
活动写入者、目录替换与缺失 transcript 的阻断。另在真实恢复启动中注入
错误 hook 报告，确认原 UUID 保留并进入冲突复核。Linux amd64、隔离 SSH
远端与真实账号登录仍待实机验证。[验收步骤](../bridge/tests/README.md#claude-code-stage-1)

## Connections › Models › Model Race Web（2026-11-29）

已实现（精简 TUI `bridge/app_model_race.go`、`bridge/app_model_race_ui.go`、`bridge/app_model_race_test.go` + 后台回环 Web 守护进程与零构建前端 `bridge/model_race.go`、`bridge/model_race_http.go`、`bridge/model_race_preview.go`、`bridge/model_race_web.go`、`bridge/raceweb/{index.html,app.css,app.js}`、`bridge/model_race_test.go`、`bridge/model_race_web_test.go` 及 `main.go` / `app.go` / `app_feedback.go` / `app_page_routes.go` / `app_header_controls.go` / `app_magpie_ui.go` / `app_help_ui.go` 注册）：
- **入口与非回归**：在 `Connections`（`Magpie gateways`）保留既有 `Enter`（Manage selected providers）、`s`/`x`/`w`/`b`/`i`/`m` 与 `New session` 流程，为选中已验证 Magpie 实例提供 `o Models`（未验证实例沿用单处禁用原因提示，不进入不可用页面）。进入 `Models` 时通过 `modelRaceInstanceIdentity(r.magpieInstance)` 绑定当前已验证实例身份，若同 ID 同地址被重绑到不同配置身份，立即清空过时目录与搜索词。
- **只读可搜索 `Models` 页（`race-models`）**：异步加载 `Catalog(instanceID)`，无搜索词时复用 `groupBand` 分组（`Routing groups` / 各 provider），`/` 实时过滤（直配 ID/显示名优先于描述模糊命中，文本输入独占 `q`/`?`/`r`/`hjkl` 等字符，逐层 `Esc` 清除/失焦/返回）；底部信息带展示当前聚焦模型的显示名、`SupportedEfforts` 与说明；`r` 刷新、`Enter`（`Race (Web)`）或双击当前行异步拉起/复用后台本地 Race Web 服务并经 `0600` 私有跳转文件打开浏览器（预选当前实例与聚焦模型）；关闭弹窗（`q`/`Ctrl+C`/顶栏 `✕`）不中断后台 Web 服务。
- **后台本地 Race Web 与 CLI（`ah race [status|stop]` / `_race-web`）**：
  - 仅监听 `127.0.0.1` 回环端口，通过 `web.lock` + `web.json` + `web.key`（`0600`）复用或安全停止自有守护进程，默认空闲 30 分钟（无 SSE 客户端且无在途运行）自动退出；通过 `Host` 校验、`/auth` 一次性换取 `HttpOnly; SameSite=Lax` 会话 Cookie 并剥离 URL 令牌、严格 CSP（`script-src 'self'`，无内联脚本）与写接口 `X-Harbor-Race` 头防 CSRF。
  - **自由混搭槽位与自定义题目**：支持 1–8 个独立槽位，每槽自选模型/路由组、`Effort`、可选 `max_output_tokens` 与题型（`Custom` 含可自定义主题变量的 `SVG Draw` 与 `Free Prompt` / `Candy` / `Fingerprint`），提供一键 `1 Route Suite` 与批量应用抽屉；通过 SSE（`/api/instances/{id}/events`）实时流式推送进度、TTFT、总耗时、实际观测路由/fallback 与完整上游失败/截断原因；同轮多槽 `Fingerprint` 共享 3 道 lmfpd 挑战题并在本地评分，`observedRoute` 持续推进 `after=<seq>` 等待路由完成，参考库加载失败只影响 Fingerprint 槽位；独立 SVG 输出经后端校验后以 `data:image/svg+xml;base64,...` 在卡片内原地并排预览；当前会话结果与磁盘历史隔离，支持历史查看与回填。

验证结果（macOS arm64）：
- 隔离环境下 `TERM=xterm-256color LANG=en_US.UTF-8 GOWORK=off go vet ./...` 与 `-race` 专项组（`TestModelRace*`、`TestRaceWeb*`、`TestConnection*`、`TestHeaderControls*`、`TestCatalog*`）全部通过。
- 隔离真实 Herdr `0.9.5` / tmux 四尺寸门禁 `bridge/tests/model_race_popup.py` 及真实无头 Chrome 端到端（`file://open.html -> /auth -> 303`、历史隔离、SVG 变量模板与预览、桌面与窄屏截图目检、零控制台/网络错误）通过，并完成本地 ModelTrace + 真实路由 `Likely gpt-6.2-sol` 实测。

待验证项：
- Unicode 15 PNG 渲染复核、Linux amd64 / 远端工作区实机。

Phase 2 已实现 Connections 独立 `R Race (Web)`、Models 加载失败后仍可打开、
无头访问链接与 SSH 命令持久显示，以及 Web 按 Profile / Magpie 选择默认与逐槽
Target。验证范围为隔离 Go 测试和前端交互烟测。真实 Herdr/tmux、Linux SSH
转发和已登录官方客户端仍待 Phase 2 实机验证。

## 会话参数编辑、Codex 同实例换模型、`ah edit` 与运行中一键重启恢复（2026-11-29）

已实现：
- **服务层与持久化**（`bridge/session_edit.go`、`bridge/store.go`、`bridge/codex_joined.go`、`bridge/magpie_codex.go`、`bridge/codex_options_runtime.go`、`bridge/session_codex_options.go`）：
  - 新增 `SaveSessionCodexUpdate` 与 `SessionMagpieCatalog`：允许对已停止的 Codex 会话更新所有 launch options，并允许 Magpie Codex 会话在同一已记录 Magpie 实例内切换模型与 `Responses format`（不跨 Profile、不跨连接模式、不跨实例、严拒被禁 Antigravity 路由）；caller-only 会话记录 `magpie_model_override` 并在下次 resume 注入 `-c model=...`（未改过的既有会话仍保持原样让 Codex 恢复线程模型），API-only 会话同步更新归属该会话的 `agent-harbor-<id>.config.toml`（保留既有标志与无关配置）。
  - 新增独立 `Setsid` 后台 worker（`_reconfigure-session` / `ReconfigureRunningSession`）：在发送 `SIGTERM` 前完成参数校验、模型目录校验、进程归属与单一无冲突对话恢复前置校验；通过后再执行停进程 → 等待退出落盘 → 保存新参数 → 关闭旧窗格 → 原对话 ID 恢复新窗格（即使从目标窗格自身弹窗发起也不会被中途中断）。
- **CLI 与 Skill**（`bridge/session_edit_command.go`、`bridge/main.go`、`bridge/agent_harbor_skill.md`）：
  - 新增 `ah edit [FLAGS] <SESSION_ID>`：支持 Codex（含 Magpie 同实例 `--model`、`--responses-format`）与 AGY 全量参数修改、`inherit` / `--clear-*` / `--reset`、`--json` 输出，以及 `--restart --yes`（对 `idle`/`done` 运行中会话一键停/改/恢复，默认拒绝 `working` 与 `blocked`）。
  - 更新 `agent_harbor_skill.md`：补齐 `herdr agent send-keys`（`esc`/`ctrl+c`/`enter`）、`herdr pane send-text` 与 `ah edit` / `--restart` 用法，明确禁止用模拟按键盲操作 `/model` 菜单或擅自确认 `blocked` 弹窗。
- **TUI 入口与运行中确认流**（`bridge/app_session_edit.go`、`bridge/app_codex_options*.go`、`bridge/app_agy_options*.go`、`bridge/app_sessions_ui.go`、`bridge/app.go`、`bridge/app_secondary_ui.go`、`bridge/app_header_controls.go`、`bridge/app_review_ui.go`）：
  - `Sessions` 列表 `More…` 与快捷键 `O`（`Shift+O`，不与 `o` 预览展开冲突）以及 `Session details` 的 `o` 对所有受管 Codex/AGY 会话（含运行中）常驻开放 `Options`。
  - Codex Magpie 会话 `Options` 的 `Execution` 顶部新增 `Model` 项并接入 `Responses format` 联动；运行中会话主动作显示 `Apply & restart`，按 `Ctrl+S` 进入单列 `restart-confirm` 确认页（`Working` 展示琥珀色中断告警，`Blocked`/无对话 ID/冲突直接拒绝并说明原因，`Esc` 保留草稿返回编辑页）。

验证结果（macOS arm64）：
- 隔离 `env -i` 下 `GOWORK=off go vet ./...`、专项 `-race` 回归组（`TestSaveSessionCodexUpdate*`、`TestRunningRestartBlockReason`、`TestEditSessionCommand*`、`TestAgentSkillDocuments*`、`TestTUISessionsOptions*`、`TestTUIRunningSession*`、`TestTUISessionEditViewports*`）及全量 `go test -count=1 ./...`（配合原生 `herdr` 复验 `onboarding_test.go`）全部通过。
- 隔离真实 Herdr `0.9.5` / tmux 四尺寸弹窗门禁 `bridge/tests/session_reconfigure_popup.py`（外层 `160×45`、`100×30`、`80×24`、`60×24`）通过，实测编译版 `agent-harbor edit --json` 与弹窗 `More…` → `O` → `Codex options` → 切换模型 → `^S` 保存并落盘。

待验证项：
- 真实运行中 Codex/AGY 客户端的端到端 `ah edit --restart` 与 TUI `Apply & restart` 实机重启恢复、Unicode 15 PNG 重渲染、Linux amd64 / 远端工作区实机与原生终端像素截图。

## Remote SSH 向导多 CLI / 源切换 / 网络诊断与开屏方案 A（2026-11-29）

已实现：
- **Remote SSH 3 步向导升级**（`bridge/remote_install.go`、`bridge/app_remote.go`、`bridge/app_remote_ui.go`、`bridge/cli_install.go`）：
  - 探针新增远端 `npm` 与多 CLI 检测（有 Harbor 时走 `cli status --json`，兼容旧版单对象回退）；Step 2 改用 `groupBand` + `controlRow` 步进器（`Method`、`Source`）与多 CLI 勾选列表（Codex / Claude Code / Antigravity 及折叠 `More CLIs`：Gemini CLI / OpenCode / Pi），**默认全不勾**，右侧摘要主动提示缺 `npm` 或离线传包适用范围。
  - Step 3 调整为先 `Prepare` + `Save machine in Herdr`，再按需安装勾选的 CLI；修复 `firstDiagnosticLine` 被 SSH `Warning: Permanently added...` 吞掉真实报错的缺陷，接入网络失败判定与 `i Full log` 展开。
  - 失败恢复按断点复用已成功步骤（不再重下 Harbor 或重复保存机器），CLI 网络失败时优先提供 `m China mirror`、`s Local upload`、`d Skip CLI & done`、`r Retry`。
  - `installCLIWithSource` 放开非 Codex 的 npm 客户在官方源与中国源的通用安装。
- **开屏启动方案 A**（`bridge/onboarding.go`、`bridge/app_secondary_ui.go`、`bridge/app_sessions_ui.go`、`bridge/app.go`）：
  - 开屏仅校验硬依赖 `Herdr 0.9.5`，不再因未安装 Codex/Antigravity 阻断进入工作区；空 `Sessions` 底栏新增 `c CLI clients` 快捷入口直达多客户端管理页。

验证结果（macOS arm64）：
- 隔离 `env -i` 下 `GOWORK=off go test`（Remote / Onboarding / CLI 回归组及全量 `go test -count=1 ./...` 核验）与 `go vet ./...` 通过。
- 隔离真实 Herdr `0.9.5` / tmux 弹窗门禁 `bridge/tests/remote_ssh_popup.py` 四尺寸（`160×45`、`100×30`、`80×24`、`60×24`）通过。

待验证项：
- 真实 CNB/Linux 服务器端到端建连与切中国源实测、Unicode 15 PNG 重渲染与原生终端像素截图。

## Sessions 打开时定位当前会话（2026-11-29）

Sessions 首次加载按 Herdr 提供的打开前窗格、工作区 socket 和监听实例匹配当前观测到的会话。目标在折叠组内也会出现在可视区域。普通 shell 或无法匹配的窗格仍从首行开始。用户移动光标后，后台刷新按会话 ID 保持选择。

macOS arm64 上使用真实 Herdr 0.9.5 / tmux 3.6b 和合成会话，在 `160×45`、`100×30`、`80×24`、`60×24` 验证折叠组中的会话直接选中，也验证了 External、普通 shell 和刷新后的光标位置。这个改动的 Linux、远端工作区及真实客户端场景尚未验证。

## Sessions 父子调用树与折叠冒泡（2026-11-29）

已实现（[设计规格](sessions-hierarchy-spec.md)）：
- **会话层级持久化与自动继承**（`bridge/store.go`、`bridge/service.go`、`bridge/session_hierarchy.go`、`bridge/launch.go`、`bridge/process_facts.go`、`bridge/session_commands.go`、`bridge/agent_harbor_skill.md`）：
  - 在 `sessions.json` 新增可选字段 `parent_session_id`、`root_session_id`（创建时历史根）、`role`（去 `@` 规范化 1–16 非空白字符），在 `createSessionIntent` 同一次 `withSessions` 写锁事务内完成父会话校验与 `RootID` 推导，`ah sessions --json` / `ah show` / `ah new --pane --json` 透出。
  - 启动受管客户端进程时注入 `AGENT_HARBOR_SESSION_ID`（纳入 `keptProcessVariables`）；`ah new` 新增 `--role`、`--standalone`、`--parent`，默认自动继承父会话（兼容运行中旧 pane 的 managed socket 身份与活跃进程兜底，绝不挂到已停旧会话；TUI 弹窗 `New session` 默认不自动继承）。
- **任务簇树引擎、跨生命周期归组与交互**（`bridge/session_hierarchy.go`、`bridge/app.go`、`bridge/app_sessions_group.go`、`bridge/app_sessions_ui.go`、`bridge/app_view.go`、`bridge/app_style.go`）：
  - 默认 `Tree` 模式先建树并按整棵簇的最高活跃态归入 `Active`/`Stopped`（父活子停与父停子活留在 `Active`，全停入 `Stopped` 且默认折叠），再执行搜索过滤（含 `role` 匹配并临时展开匹配后代的祖先）；`Pin` 整簇上浮，`Show N more` 按成员自身状态判定整簇折叠资格且不腰斩树；支持 `Space` 折叠/展开（子行折起直接父节点并移焦）、`z`（保留既有收组优先，再收当前子树）、`Z` 全部折展、`t` 切换 `Tree`/`Flat`、以及不重叠的 `fold:<id>` 鼠标点击热区（点击已选父行折叠箭头只折展不触发 Enter）。
  - 宽窄屏统一按单元格计算列宽与渐进省略（有树时所有顶层状态点严格垂直对齐，无树零额外缩进；最大 2 层缩进、3 层以上停在第 2 层使用 `↳`；展开态父行不堆数字，折叠态右侧按 `◆N` > `⚠N` > `◐N` + `+total` 冒泡；`i Details` 仅为有层级/角色会话展示 `Role`/`Parent`/`Lineage`/`Subagents`；完整支持 `NO_COLOR` 与 `AGENT_HARBOR_ASCII=1`）。

验证结果（macOS arm64）：
- 隔离 `env -i` 下 `GOWORK=off go vet ./...` 与 `-race` 专项回归组（`TestSessionHierarchy*`、`TestSessions*`、`TestStatusGrouper*`、`TestMouse*`、`TestLiveRefresh*`、`TestSessionCommand*`、`TestNewSession*`、`TestActionState*`、`TestStoppedPreview*`、`TestHeaderControls*`）全量通过。
- 隔离真实 Herdr `0.9.5` / tmux 四尺寸弹窗门禁 `bridge/tests/sessions_hierarchy_popup.py`（外层 `160×45`、`100×30`、`80×24`、`60×24`）通过，采集 10 帧脱敏 ANSI 并核对宽窄对齐、展开/折叠冒泡、Details Lineage、`t` 切 Flat 与折叠箭头点击。

待验证项：
- 全量 `go test -count=1 ./...` 回归、Unicode 15 PNG 重渲染、Linux amd64 / 远端工作区实机与原生终端像素截图。

## `New session` 双栏工作台、`Options` 步进器、`CLI clients` 与顶栏控件合流（2026-11-28）

已实现：
- **共享控件与统一焦点语法**（`bridge/app_ui.go`、`bridge/app_style.go`）：新增 `controlRow` 与 `inlineInputRow`，将 `New session` 与 `Options` 统一到 `Sessions`/`Settings` 同款的 `> ` + `brand` 青绿前景焦点（鼠标悬停独占 `selBg` 底色，零空图标缩进浪费）；内联可切项展示 `◀ 值 ▶`（聚焦态）/`‹ 值 ›`（非聚焦态）或分段条 `◀ [Codex] · Antigravity ▶`，钻取项展示尾部 `›`，支持 `:prev`/`:next`/`:seg:i` 鼠标直点与 `AGENT_HARBOR_ASCII=1` 等宽退化。
- **`New session` 双栏工作台与顶栏 `← / ✕` 放开**（`bridge/app_new_workbench.go`、`bridge/app_new_ui.go`、`bridge/app_directory.go`、`bridge/app_header_controls.go`、`bridge/app_feedback.go`）：
  - 宽屏（`>= 90` 列且 `height >= 15`）采用左配置骨架（`Workspace` / `Runtime` 分组 + 底部实时 `Ready · ^S Create` / 缺项诊断）+ `│` + 右侧动态上下文抽屉；移除旧版 6 个彩色字段 emoji；放开 `New session` 全系页面与草稿 `Options` 的右上角 `←` / `✕` 控件并固定第 0 行标题栏不随滚动条滚走。
  - `Client`、多 Codex `Profile` 与 Codex `Connection`（`Native` / `Magpie`）支持原位 `←/→`（`h/l`）及鼠标分段秒切；只读项（AGY 的 `Connection`、Native Codex 的 `Model`）暗灰显示且 `↑/↓` 自动跳过，点击给出单行原因提示。
  - `Name` 支持单行原位 `[…]` 输入编辑（普通字符含 `hjkl`/`r`/`q`/`?`/`!` 严格留在输入框，`Esc` 恢复原值，`Enter` 保存）。
  - 宽屏按 `Tab`（或 `Project`/`Model` 按 `Enter`/`→`）激活右侧实时抽屉（`Project directory` 含输入过滤与 `←/→` 父子目录浏览，移除撞 tmux 前缀的 `^B`；`Magpie gateways`；分组 `Model` 与内联 `Reasoning` / `Effort` 档位条；`Options` 快调列表，含同步接入 `main` 的 AGY `Status line`），`Tab`/`Esc` 退回左栏；窄屏自动退化为紧凑单列。
- **`Options` 与 `CLI clients` 协同升级**（`bridge/app_codex_options*.go`、`bridge/app_agy_options*.go`、`bridge/app_cli*.go`）：
  - Codex 与 AGY `Options`（含 AGY `Status line`）全面接入 `◀ 值 ▶` 步进器、未保存改动琥珀色（`warn`）标记、草稿 `✕` 未保存二次确认、双栏通底 `│` 分隔线、`Tab` 左右栏焦点切换及右栏候选项鼠标单击即应用。
  - `CLI clients` 左栏改用共享 `groupBand("Installed", ...)`，右栏去重合并标题与状态行并突出可升级/可安装提示；宽屏下待更新/未安装项按 `Enter` 直达主动作确认页，`i` 查看完整 SHA-256 技术详情；支持从 `New session` 按 `c` 直跳 `CLI clients` 并在 `Esc` 后原样带回新建草稿。

验证结果（macOS arm64，跟进 `main` `925e9dd` 后实测）：
- 隔离 `/private/tmp` 干净环境下 `GOWORK=off go vet ./...`、专项 `-race` 回归组（含 `TestHeaderControls*`、`TestNewSessionWorkbench*`、`TestAGYStatus*`、`TestCodexStatus*`）及全量 `go test -count=1 ./...` 通过。
- 隔离真实 Herdr `0.9.5` / tmux `3.6b` 四尺寸门禁 `bridge/tests/new_session_workbench_popup.py`、`bridge/tests/header_controls_popup.py` 与 `bridge/tests/cli_clients_popup.py`（外层 `160×45`、`100×30`、`80×24`、`60×24`）通过。

待验证项：
- Unicode 15 PNG 批量重渲染、Linux amd64 / 远端 SSH 工作区实机与原生终端像素截图。

## 弹窗右上角回退与关闭控件（2026-11-29 更新）

已实现：
- 按页面层级渲染顶栏窗口控件（`bridge/app_header_controls.go`、`bridge/app_style.go`）：复用第 0 行标题栏右侧，零新增高度与嵌套边框。常规宽度下每个按钮为 **5 列宽**（极窄 `< 20` 列退化为 3 列），主 Tab 及不可取消等待页渲染右缘对齐的 `  ✕  `（`win:close`，`#6E383C` 暗红底 + `#ECECF2` 亮白粗体，悬停 `#B84A52`），有上级入口的子页面（含 `Archived`、`Settings` 子页、`New session` 工作台及 `Options`）在左侧 **0 间距无缝并排** 渲染 `  ←  `（`win:back`，`#4B505F` 灰蓝底 + `#ECECF2` 亮白粗体，悬停 `#80D8CF` 青绿底配深字），总宽 10 列、右缘直达 Harbor 弹窗 `Width-1` 列。`NO_COLOR` / `AGENT_HARBOR_ASCII=1` 退化为 `[ ← ][ ✕ ]` / `[ < ][ x ]`（悬停 `[>←<]` / `[>✕<]`）。
- 手机触控容错与防误触：按钮正下方第 1 行在没有任何现有可点击控件且无可见正文（忽略最右列 1 格非交互滚动条）时，热区隐形向下扩展至第 1 行（`5×2`，界面无额外边框/底色），不抢占 Tab 或正文点击。点击 `←` 一步退回上级，点击 `✕` 清理在途任务并退出弹窗（`Settings` 或 `Options` 未保存修改先告警再关闭）。
- 长文档固定顶栏与滚动条避让（`bridge/app_ui.go` `PinnedTop`）：`secondaryDocument`、`reviewLayout`、`Connections`、`Accounts`、`Settings` 绑定页、`Extensions Discover`、`New session` / `Options` 与 `Remote` 详情/进度页固定第 0 行标题栏不随正文滚出视口，右侧比例滚动条 `scrollRail` 自第 1 行起绘制。

验证结果（macOS arm64）：
- 隔离 `env -i` 下 `GOWORK=off go vet ./...`、专项 `TestHeaderControls*`（含 TrueColor 色值、无缝贴合、第 1 行容错热区与 Tab/正文防误抢、无色与 ASCII 6 尺寸零溢出）全部通过。
- 隔离真实 Herdr `0.9.5` / tmux 四尺寸弹窗门禁 `bridge/tests/header_controls_popup.py`（原生 `codex`，外层 `160×45`、`100×30`、`80×24`、`60×24`，含窄屏第 1 行空白容错点击关闭）全量通过。

待验证项：
- `bridge/tests/render_terminal.cjs` Unicode 15 批量重渲染（本轮以真实 Herdr ANSI 捕获经 Chrome ANSI 渲染目视复核）、Linux amd64 / 远端工作区实机与原生终端像素截图。

## AGY 原生风格会话底栏、Codex/AGY 整体+单轮双缓存与 Codex 右栏预览接入（2026-11-28）

已实现：
- **整体（Session 累计）+ 单轮双缓存命中率（Codex + AGY）**：
  - Codex（`bridge/codex_statusline.go`、`bridge/codex_statusline_cache.go`）：底栏默认展示整条线程累计缓存命中率（优先取 `thread.usage.total` 的 `cache_read_input_tokens / total_input_tokens`，回退 bound Profile rollout 最新 `total_token_usage`），同时保留单轮累计差值（`Turn cache`）落入本地快照。
  - Antigravity CLI（`bridge/agy_statusline_transcript.go`、`bridge/agy_statusline.go`）：参考 `antigravity-context-viewer` 的加权累计口径（`sum(cache_read) / sum(input + cache_write + cache_read)`），优先对当前对话 `/brain/<conversation_id>/.../transcript.jsonl` 做只读按步去重扫描（按 `size + mtime` 缓存，严拒跨对话/任意宿主路径，且快照零落盘 `transcript_path` 与正文），无 transcript 时回退到 `0600` 快照内的按步去重累加；底栏与收起态右栏预览展示整体命中率，展开 `o Context` 与 `i Details` 同时展示整体与单轮（`Cache 71% (turn 90%)`、`Session cache` / `Turn cache`）。
- **Codex 底栏脱敏快照喂入 Harbor `Sessions` 右栏预览与 `Details`**（`bridge/codex_statusline_snapshot.go`、`bridge/service.go`、`bridge/sessions_presentation.go`、`bridge/app_view.go`、`bridge/session_records.go`）：
  - `ah _codex-statusline` 通过后台通道异步节流原子写入 `0600` 白名单快照（`<bridgeHome>/runtime/codex-statusline/<ws>/<sid>/<run>.json`，不阻塞 MCP `resources/read`，不落盘 `thread.name`/提示词/凭据，校验确认 `thread_id` 与冲突态，删会话同步清理）；对 `Inherit` 模式下的受管 Codex 会话（含恢复会话）提供 bound Profile rollout 只读被动兜底。
  - `Sessions` 宽屏右栏收起态展示实时观测模型（含 `Fast`）、`Ctx % · Cache <overall>% · updated` 及已确认计费行（`Codex 5h/7d` 或 `OpenRouter $4.20 balance` / `Waiting for route`）；按 `o Context` 展开同时保留配置的 `instance/group` 与实时观测模型、窗口容量及单轮缓存 `Cache 74% (turn 89%)`；`i Details` 新增对齐列宽的 `CODEX STATUS` 分区。
- **AGY `Status line` 选项（默认 `Inherit`）与 AGY 原生单流风格底栏**（`bridge/agy_options.go`、`bridge/app_agy_options.go`、`bridge/app_agy_options_ui.go`、`bridge/agy_statusline.go`）：
  - `Antigravity options`（`Workspace` 分组）与 CLI `--client agy --status-line inherit|harbor` 新增 `Status line`（默认 `Inherit`）：`Inherit` 在无用户自定义脚本时传 `--quiet` + `stack_with_default: true`，100% 保留 `agy` 原生内置底栏，同时继续静默记录 `0600` 快照供 `Sessions`、`Accounts` 与自动标题消费（用户配了 `settings.json` `statusLine` 时仍原样 `--chain` 透传）。
  - 选 `Harbor` 时设 `stack_with_default: false`，输出贴合 `agy 1.5.19` 真机原生极简配色（`#66686d` / `#686a6f` / `#ecc87a` `auto` 金 / `#97999c` 模型与档位灰）的单流底栏：自动拆分去重 `Gemini 4 Neon · high`，宽屏保留左侧 `? for shortcuts` 与右侧对齐信息流，中窄屏（`100` / `80` / `60` 列）按实时 `terminal_width` 在 ` · ` 边界自动折行并缩写目录，完整保留目录、CJK 标题、`ctx`、整体 `cache` 与当前模型组 `5h / 7d` 额度，不再硬切尾部字段。

验证结果（macOS arm64）：
- 隔离 `env -i` 下 `GOWORK=off go vet ./...`、专项 `-race` 回归组（`TestAGYStatus*` + `TestAGYTranscript*` + `TestCodexStatus*` + `TestAGYOptions*` + `TestCodexOption*` + `TestSessions*`）及全量 `go test -count=1 ./...` 全部通过。
- 编译版 `agent-harbor _agy-statusline` 与隔离真实 Herdr `0.9.5` / tmux 四尺寸（`160`、`100`、`80`、`60` 列）实测通过：覆盖 AGY 四尺寸底栏折行、`Sessions` 右栏 Codex 收起态（`Cache 74%`）与 `o Context` 展开态（`Cache 74% (turn 89%)`）、以及四尺寸 `Details` `CODEX STATUS`；共 10 帧脱敏 ANSI 捕获经 Unicode 15 渲染器生成 PNG 并逐帧目视复核对齐无误。

待验证项：本机 `./bridge/dev-run.sh` 真机已登录 AGY `Inherit` / `Harbor` 切换实测、真实官方 Codex 线上额度、Linux/远端工作区实机与原生终端像素截图。

## Sessions 运行中会话移除（2026-11-29 更新）

- `x` 打开确认页。运行中显示 `Stop and remove` 和当前状态，`Working` 明示任务会中断；说明改为关闭目标窗格并移除 Harbor 记录（不再提及关闭当前弹窗）。Enter 或点击底栏确认，Esc 返回原会话。确认后由独立进程等客户端退出并取得启动锁，关闭目标窗格，移除记录和预览。从别的窗格发起时，成功后默认**保留弹窗打开**、回到 `Sessions` 列表并切焦相邻行，同时显示 `Stopped and removed <名称>.`；从目标会话自身窗格发起时，关闭该宿主窗格会由 Herdr 连带关闭挂在其上的弹窗，移除流程仍正常完成。停止或删除失败时，仍打开的弹窗显示原因。已停止和 Archived 会话沿用 `Remove record`。
- macOS arm64 隔离 Herdr 0.9.5 / tmux 3.6b 覆盖外层 `160×45`、`100×30`、`80×24`、`60×24`（`sessions_stopped_preview.py` 与 `stop_remove_clients.py`），验证取消、等待、启动锁交接、从目标窗格自删与从另一窗格删除后弹窗留在列表、以及历史保留。拒绝退出或窗格已有其他前台任务时，记录和窗格均保留。Codex 与 AGY 测试客户端均通过。真实登录 AGY、Linux 和远端工作区待验证。[测试入口](../bridge/tests/README.md#sessions-stopped-preview)

## Harbor Codex 会话底栏（2026-11-28）

已实现：
- Session 级启用选项（`bridge/codex_options.go`、`bridge/app_codex_options.go`、`bridge/app_codex_options_ui.go`、`bridge/app_view.go`、`bridge/session_commands.go`）：在 Codex `Options` 的 **Advanced** 分组（`Writable dirs` 下方）新增 `Status line`（取值 `Inherit` / `Harbor`，默认及旧会话均为 `Inherit`，不放入 `Profiles → Codex defaults`）；支持新建会话与已停止会话 `Details → o` 编辑、左右键快调、`Ctrl+S` 应用并按 Profile 记忆（`LastCodexOptions`）、`New session` Options 摘要展示 `Harbor status line`、`Details` 仅在选 `Harbor` 时展示 `Status line: Harbor`，并支持 CLI `ah new --status-line inherit|harbor`。
- `Inherit` 可直接保存，启动时保留 Profile 原有 `tui.status_line` 和自定义 provider，跳过 Harbor footer 探测、注入和 MCP 桩写入。显式选择 `Harbor` 时，保存和启动检查绑定 Profile 的 Codex `0.174.0+`、`tui_extensions_statusline` 和可执行回调。启动时仅为隔离 Profile 准备默认禁用的 MCP 桩。`--no-daemon` 与私有 App Server 使用完整注册，`--remote` TUI 使用开关和选择器。条件不足直接返回错误，显式启用的异步窗格须收到启动回执后才报告成功。
  - New session 内联切换使用 Options 的同一保存流程。预检通过才应用草稿，失败时保留当前控件与草稿并显示具体原因。显式 Harbor 窗格的父子进程使用同一启动截止时刻，取消时关闭未确认的请求。
- 内置 Go stdio MCP provider（`bridge/codex_statusline.go`、`bridge/codex_statusline_cache.go`、`bridge/codex_statusline_magpie.go`）：
  - `resources/read` 先验证 URI、状态和 renderer 版本，再用内存数据生成 `UiTree`。rollout、账号检查、Magpie 和快照写盘全部在后台处理，读请求不等待这些工作。协议错误由 MCP 返回，Codex 负责提示。
  - 根行用 `wrap: "wrap", justify: "start"`，按 `config.statusline_items` 重绘支持的身份字段，长标题用 `maxLines: 1`，空标题省略，`Fast` 去重。之后追加 `Ctx`、`Cache`、`<N> TPS` 和成组计费段。无色终端保留同一布局。
  - `Ctx` 切模后等待新的窗口或用量。底栏优先用快照累计 input/cache 计算 `Cache`，后台读取绑定 Profile rollout 补累计和已完成主回合的缓存率，并供 Sessions 快照使用。
  - TPS 按当前回合累计 `output_tokens` 正增量除以采样的活跃耗时。仅 `working`、`thinking` 连续采样区间计入完整耗时，状态切换时有输出才估算至多一秒，`waiting` 暂停计时。分母至少一秒，覆盖两次轮询之间完成的短回合。首次采样建立基线，空闲与下一轮初始阶段保留最近有效读数，切线程、切模型、计数缺失或回退时隐藏。
  - **官方额度与 Magpie 归属**：Native 与 caller-only 官方裸模型从 Codex 额度快照换算 5h / 7d 剩余比例（基于有效原始读数按 `>=70%` 绿 / `30%–<70%` 琥珀 / `<30%` 红独立着色、显示取整，缺窗单显 `—`）。Harbor 切号前立即遮蔽旧额度，直到自有 App Server 确认所选登录与匹配额度。Harbor 外部的 `auth.json` 变更由后台检查发现。Magpie 第三方与路由组按 `(threadID, selectedModel)` 隔离确认主路由（拦截辅助流量 `kind!=main`、阻止 `A→B→A` 复用旧 `route.id`、支持路由组回退成员刷新与网关重启 ID 归零），查 `/v1/magpie/quotas?kept=1`，同供应商多把独立 key 仅在 `/v1/magpie/usage/requests` 按 `route_id` + `session` 唯一匹配钱包时显示金额，否则显示 `<Provider> balance —`。

活跃 TPS 在 macOS arm64 用真实 Codex `0.174.0`、tmux `3.6b` 与回环模型复测通过。`--no-daemon` 和私有 App Server + `--remote` 各完成 11 次 MCP 读取，往返峰值分别为 `0.70 ms` 和 `1.36 ms`。`auth.json` FIFO 存在期间持续轮询并在换成普通文件后继续刷新。两轮合成回复后在空闲轮询与窗口调宽时保留 `5 TPS`。正式 `ah new` 验证通过隔离 Profile、自动标题、快照和正常退出。原生 `0.172.0` 验证通过显式 Harbor 退出 `1`、`Inherit` 渲染自定义 provider、旧 renderer 返回 `-32602` 并停止轮询。[复测入口](../bridge/tests/README.md#codex-status-line)

2026-12-06 的分钟吞吐版本在 macOS arm64 用真正的 Codex `0.174.0`、tmux `3.6b` 与回环模型复测。`--no-daemon` 和私有 App Server + `--remote` 各完成 7 次 MCP 读取，Go provider 往返峰值分别为 `0.58 ms` 和 `0.33 ms`。`auth.json` FIFO 阻塞期间继续轮询，两轮合成回复后显示输出速率。另通过正式 `ah new` 验证隔离 Profile 的禁用 MCP 桩、自动标题、当前 run 的 `0600` v1 快照与正常退出。用真正的 `0.172.0` 验证显式 Harbor 启动退出 `1`、`Inherit` 可启动，以及直接调用 provider 的旧 renderer 收到 `-32602` 后提示 `/statusline` 并停止轮询。[复测入口](../bridge/tests/README.md#codex-status-line)

审计修复后，两种 `0.174.0` 启动方式各完成 9 次读取，峰值分别为 `0.59 ms` 和 `0.38 ms`。两组都在无写端的 `auth.json` FIFO 存在时继续轮询，随后换成普通文件并继续刷新。`0.172.0` 的 `Inherit` 实际渲染了 fixture 自定义 provider。正式 `ah new`、旧 renderer 拒绝和 fixture 进程退出检查全部通过。[复测入口](../bridge/tests/README.md#codex-status-line)

二轮审计的隔离 Go 回归覆盖显式 Harbor 的 `resume --pane` 和 `edit --restart`、取消与回执提交的两种顺序、切号后首条未预热 MCP 读取、切模时旧轮询先看到的新路由，以及缺失必填可空字段的 `-32602`。这轮覆盖使用模拟 Herdr、App Server 和额度数据。上面的真实客户端试验为此前结果。

2026-11-28 历史验收（旧实现，macOS arm64，真实 Codex `0.172.0` + Herdr `0.9.5` + 模拟回环网关）：
- 隔离 `env -i` 下 `GOWORK=off go vet ./...`、专项 `-race` 回归组（`TestCodexStatusLine*` + `TestCodexOption*` + `TestCodexWindow*`，覆盖选项校验/UI/Details、停机编辑、注入与旧版回退、阈值边界与 `NO_COLOR`、多调用单轮缓存与 rollout 隔离、官方↔第三方↔另一第三方↔官方、`A→B→A`、辅助流量、多 key 钱包归属、路由组回退、多 pane 隔离、网关重启/断连与切号遮蔽）以及全量 `go test -count=1 ./...`（198.77s）全部通过。
- 真实隔离 Codex `0.172.0` 实测验证：`--no-daemon` 与私有 App Server + `--remote` 均成功加载编译版 `agent-harbor _codex-statusline`；`Inherit` 保留既有用户 `status_line_provider`，`Harbor` 仅在本次运行覆盖且 `config.toml` 零写入 Harbor 键（仅 Codex 自身记录 `screen_reader_detection_done = true`）；实测 `Waiting for route` → CJK `/rename 调研会话状态栏实现` + 实时回合完成 → `Ctx 17% · Cache 89% · OpenRouter $4.20 balance` + `Fast`，以及 `--no-daemon` + `NO_COLOR=1` 下 `Codex 5h — / 7d — left`；验证外层 `160×45`、`100×30`、`80×24`、`60×24` 及 `60→120` 实时 resize 均保留全部核心字段与原生输入框/快捷键。
- 隔离真实 Herdr `0.9.5` / tmux 弹窗验证 `New session → Options` 四尺寸（`160×45`、`100×30`、`80×24`、`60×24`）的 `Status line` 切换与 `Ctrl+S` 应用摘要；共 9 帧脱敏 ANSI 捕获（实机 Codex 5 帧 + Herdr 弹窗 4 帧）经仓库 Unicode 15 渲染器（`bridge/tests/render_terminal.cjs --check-divider`，`60×24` 带 `--rows 24`）重渲染为 PNG 并逐帧核对通过。

待验证项：
- 真实已登录官方 ChatGPT 账号的线上 5h/7d 实时扣减与双账号原窗热切（本机不触碰用户日常账号）；
- 真实第三方供应商余额接口与实机 Magpie 多 key 在线路由；
- Linux amd64 / 远端工作区实机与原生终端像素截图。

## Codex Magpie `Model` 选择器内联思考强度与列表整理（2026-11-28）

已实现：
- 模型目录补充真实元数据：`catalogModel` 新增可选 `Description`、`DefaultEffort`、`SupportedEfforts` 与 `EffortDescriptions`（均 `omitempty`，不影响既有 `/v1/models` CLI 输出）；`cachedCodexModelsIn` 从 Codex `models_cache.json` 解析模型说明、`default_reasoning_level` 及各档 `supported_reasoning_levels[].description`，`ProfileMagpieCatalog` 额外 best-effort 从 `/v1/codex/models` 回填 Magpie 模型的说明与档位元数据（失败不阻塞目录加载）。
- `New session › Magpie · Model or routing group`（`new-catalog`）列表降噪与分组对齐：未输入搜索词时按来源使用共享 `groupBand` 分组（`Codex` / `Routing groups` / 各 provider），左侧保留完整精确 ID 并按可见最长 ID 动态计算 `FieldColumn` 对齐；彻底移除每行末尾重复刷屏的 `Reasoning: ...` 与重复 provider/同名标签（如 `aihub · aihub`、`shuaiapi · shuaiapi`、`via magpie` 样板文案），右侧仅展示真实模型说明、路由组目标、`Lite` 标记或非样板能力说明（如 `text only: ...`）；搜索态维持扁平模糊匹配排序与高亮。
- 内联 `Reasoning` 档位条与独立 Codex 说明：复用与 AGY 共享的 `formatInlineChoiceBar`（窄屏以当前选中 `[level]` 为中心滑动裁切确保选中项与 `◀`/`▶` 可见），列表下方以细分隔线引出 `Reasoning` 条与真实 Codex 档位说明（优先使用模型自身的 `EffortDescriptions`，缺失时回退到独立 Codex 文案，不再与 AGY/Gemini 说明混用；`Inherited` 注明模型默认档位或草稿档位不兼容提示），再与弱化的 `muted` 披露文案拉开层次；支持 `↑/↓` 选模型、`←/→`（非搜索焦态含 `h/l`）直调强度。
- 确认、同步与持久化：回车应用同步更新 `draft.Model`、`draft.CodexOptions.ReasoningEffort` 并经 `RememberCodexOptions` 持久化；主表单 `Model` 行展示 `model · effort`，`Options` 摘要在 Magpie 模式下去重不再重复展示 `Reasoning`，`Options` 编辑器内继续保留双向同步的 `Reasoning`；`Esc` 取消不污染原草稿。

验证结果（macOS arm64）：
- 隔离 `/private/tmp` 环境下 `GOWORK=off go vet ./...`、定向 `-race` 回归组（`11.87s`，含 `TestCodexCatalogInlineReasoningBarSearchSyncAndSizes` 覆盖分组、去重、真实 Codex/Magpie 模型与档位说明、5 尺寸 `160×45`/`100×30`/`80×24`/`60×24`/`46×12` 及 ASCII 零溢出、`TestEnrichCatalogEffortsAndCachedCodexEfforts`、`TestTicket06*`、`TestAGYOptionsTUI*`、`TestCodexOptions*`）以及全量隔离 `go test -count=1 ./...`（`203.14s`）全部通过。
- 隔离真实 Herdr `0.9.5` / tmux 四尺寸弹窗（`160×45 → 105×33`、`100×30 → 57×21`、`80×24 → 41×16`、`60×24 → 46×15`）使用原生编译 `agent-harbor` 与合成多组 Magpie 网关实测通过：验证 `Routing groups` / `aihub` / `shuaiapi` 分组横条、动态列对齐、零重复标签与 `text only:` 能力说明、真实 Codex 档位说明（`Greater reasoning depth for complex problems`）及 `model default: low`、四尺寸滑动窗口无截断、回车后主表单 `Model` 行 `aihub/gpt-6.2-sol · high` 与 `Options` 行 `Inherited · Responses Lite` 无重复。

待验证项：
- Unicode 15 PNG 重渲染（本机 `/private/tmp` 旧 playwright 目录已被系统清理，本次已核对四尺寸真实 Herdr/tmux 纯文本/ANSI 捕获）、Native Codex 模型选择（当前 Native 下 `Model` 行保持只读）、真实上游 Magpie 网关与 Linux/远端工作区实机。

## Antigravity CLI 新建表单、模型拉取与启动选项整理（2026-11-27）

已实现：
- `New session` 主表单对 AGY 理顺：`Connection` 改为不可点只读说明行（不再进入单选项死胡同子页）；`Model` 改为直接可交互并打开独立选择器（`new-agy-model` / `new-agy-model-custom`，打开 AGY 表单或切换至 AGY 时预拉），按模型族折叠展示（如 `Gemini 4 Neon`、`Orchestrator` 及独立模型）并支持底部内联 `←/→`（`h/l`）切换 `Effort` / `Variant`、`/` 搜索、`r` 刷新、`Inherited` 与 `Custom…`；`Options` 行摘要不再重复展示 `Model`；`Name` 子页使用 `Automatic Antigravity title (optional)` 占位文案。
- `agy models` 可靠拉取与后台静默刷新：查询超时由 `4s` 放宽至 `30s`，解析器处理 `\r` spinner 覆写行避免吞掉首个模型，并按 `EnvironmentID` + `agy --version` 在 `<bridgeHome>/runtime/agy-models-cache.json`（`0600`，24h TTL）做只含模型 ID/显示名的本地缓存；采用 stale-while-revalidate 策略，缓存超过 24h 或 `agy` 版本变更时仍先立即展示既有缓存列表并在后台静默刷新（刷新失败不清空既有列表），`r` 手动刷新同样保留当前列表不置空。
- 启动选项补齐与防冲突：新增 `Permissions`（默认 `Inherited`，可选 `Skip approvals` 对应 `--dangerously-skip-permissions` 并注明高风险与系统 denylist/`/plan` 保留）；在 `Context` 分组新增 `Auto compact`（默认 `Inherited`，预设 `60%`/`75%`/`80%`/`90%` 及 `Custom…` 支持正整数 token、`K`/`M` 缩写或 `1%–100%`，按会话注入官方 `AGY_CLI_AUTO_COMPACT_OVERRIDE` 环境变量，不改 `settings.json`）；当所选模型 ID 自带档位后缀（如 `gemini-4-neon-high`）时，`Effort` 联动同族变体切换或标为 `Fixed`、校验拒绝冲突组合且不输出重复 `--effort`；`RememberAGYOptions` 剥离 `AdditionalDirs`，避免 `--add-dir` 跨项目串味。
- 自动标题 `.pbtxt` 只读兜底：当 `agy` `statusLine` 省略 `conversation_title` 时，按已验证 `conversation_id` 与绑定的 `HistoryIdentity` 只读 `<history>/annotations/<id>.pbtxt` 顶层 `title`（含 prototext 八进制 UTF-8 转义，拒绝软链/路径穿越/损坏文件），仍优先认 `statusLine.conversation_title` 且绝不供应恢复身份。

验证结果（macOS arm64）：
- 干净隔离环境下 `GOWORK=off go vet ./...`、AGY/新建表单/自动命名 `-race` 回归组（41.10s，含 `TestAGYModelsCacheAndNewSessionModelPickerSearchAndSizes`、`TestAGYOptionsTUIEditorNewFormStoppedSessionAndCodexSwitchIsolation` 五尺寸 `160×45`/`100×30`/`80×24`/`60×24`/`48×12` 渲染零溢出与搜索输入、`TestParseAGYAnnotationTitle`、`TestAGYAutoTitleAnnotationFallbackAndGuards`）及全量 `go test ./...`（216.30s）全部通过。
- 本机实测 `agy models`（`1.5.18`，约 22s 冷启动）返回 23 个模型（含 `\r⠋ Fetching available models...` 首行），解析格式已由单测覆盖。

待验证项：
- 本次调整后的 `New session`（`Model` 选择器 + 只读 `Connection` + 新版 `Options`）与自动标题 `.pbtxt` 兜底的隔离真实 Herdr/tmux 四尺寸弹窗重采与 PNG 目视复核、本机 `./bridge/dev-run.sh` 真机新建 AGY 会话实测，以及 Linux / 远端工作区实机。

## Antigravity CLI M4 第一档：`Accounts` 被动状态展示与串行切号协调（2026-11-27）

JSON 导入入口为 `Accounts → Antigravity → I Import JSON`，详情页同样可用。它交给 `ah accounts import-agy --prompt`，单账号只需提供一个 JSON 文件路径，随后确认。隔离 Herdr/tmux 在外层 160×45、100×30、80×24、60×24 验证了单文件流程及取消后返回。真实账号导入仍待验证。

已实现（仅启用第一档；第二档 `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1` 文件凭证多账号保持关闭/暂缓）：
- 替换 `bridge/app_accounts_ui.go` 中的 `Antigravity: Not supported` 为被动只读状态展示与串行手动切号协调（`Claude Code` 保持 `Not supported`）；全路径**零额外 Google / CloudCode HTTP 请求、零 OS Keychain 与 OAuth token 读取**。
- 被动快照消费（`bridge/agy_accounts.go`）：仅从 `<bridgeHome>/runtime/agy-statusline/<ws>/<sid>/<run>.json` 聚合受管 AGY 会话中经过校验的最新 M2 脱敏快照（过滤空账号/损坏/越权/非受管文件），在 `Accounts` 列表与 `Antigravity account details` 展示观测到的 `email`、`plan_tier`、全部额度桶（`remaining_fraction` 转百分比并按 `>=70%` 绿 / `30–69%` 黄 / `<30%` 红着色，宽屏带进度条；`remaining_amount` 保留原始数值与单位，绝不强转百分比；`disabled` 灰显；附带重置时间）、快照时间戳与陈旧提示（`>=30m` 标黄 `stale`），以及显式共享 OS Keychain 作用范围说明与 Tier-2 禁用说明。无快照时按 `tui.md` 展示单处暗灰空状态，提示打开 AGY 会话或运行 `/usage` 刷新。
- 串行手动切号协调：选中 Antigravity 行（或详情页）按 `s` 触发 `Switch account` 时，复用 Codex 同源的 Herdr 实时活跃态核查（`checkManagedSessionsIdle`）检查全部受管 AGY pane：
  - 任一受管 AGY pane 处于 `working` / `blocked` / `starting`：进入 `Waiting to switch Antigravity account` 等待/取消页（`Esc` 或点击 `Cancel switch` 干净取消并保留既有快照，忽略过时重试；转为空闲后自动放行）；
  - 任一受管 AGY pane 活跃态为 `unknown` / 无法核实或 Herdr 不可达：立即拒绝切号并在 `Account action result` 明确说明阻塞会话名与原因（`Antigravity account switch was not started`），不会死等；
  - 全部受管 AGY pane 确认空闲（或 0 运行中）：进入 `Switch Antigravity account` 官方手动切号引导页，如实披露共享 OS Keychain 与 Harbor 无法拦截外部 `/logout`，提供逐步 `/logout` + 浏览器 OAuth 重登说明；原生 `agy` 可用且通过直连校验（拒绝网关与 `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1` 等非 Keychain 覆盖）时提供 `Enter Open official agy`（启动前再次复核全部受管 AGY pane 空闲，退出后刷新被动快照并如实汇报）。
- 双客户端与 AGY-only 导航兼容：保留 Codex 既有全部行焦点、两步点击、额度刷新、切号、登出与重置卡流程；无 Codex Profile 或 Codex `Unavailable` 时自动聚焦 Antigravity 行；双客户端下 `j`/`k`/`↑`/`↓` 与鼠标可在 Codex 与 Antigravity 之间顺畅切换。

验证结果（macOS arm64）：
- 隔离 `GOWORK=off go vet ./...`、M4 + AGY + Accounts `-race` 回归组（38.60s，覆盖零 HTTP 出口拦截、多会话/多 run 最新快照聚合与异常文件忽略、两类额度桶着色与原值单位、陈旧与缺失空态、`NO_COLOR`/`AGENT_HARBOR_ASCII=1`、真实 Unix socket Herdr 活窗 `working` 等待/取消/转空闲、`unknown` 与混合态立即拒绝、`AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1` 阻止直启、双客户端 Codex 非回归）以及全量 `go test -count=1 ./...`（179.80s）全部通过。
- 隔离真实 Herdr `0.9.5` / tmux `3.6b` 四尺寸弹窗（`160×45 → 105×33`、`100×30 → 57×21`、`80×24 → 41×16`、`60×24 → 46×15`）经 `bridge/tests/antigravity_smoke.py --fixture-launch`（验证本机原生 `/Users/jesse/.local/bin/agy 1.5.18` 不触碰宿主 Keychain）全量通过：实测 `Accounts` 空态、零活窗切号引导、M2 实测双桶快照（`84%` + `resets in 2d 0h` + `320 credits`）展示、`Antigravity account details` 详情以及活窗 Herdr 活跃态拦截/空闲引导；20 帧脱敏 M4 ANSI 捕获经 `bridge/tests/render_terminal.cjs`（Unicode 15-graphemes，`--check-divider`，`60×24` 带 `--rows 24`）渲染为 PNG 并逐类目视核对无裁切、错位或配色回归。

待验证/暂缓项：
- **暂缓**：独立系统用户 / 隔离 Keyring 下真实登录态 Google Keychain 多轮对话与真实切号实测（按单 Google 账号锁定决定暂缓，不触碰宿主 Keychain）；M4 第二档（`AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1` 文件凭证隔离多账号，按决定保持禁用/未实现）；Linux / 远端工作区实机与原生终端像素截图。

## Antigravity CLI M3 启动选项（`New session → Options` 与停机会话编辑，2026-11-27）

已实现：
- 独立持久化结构 `agyOptions`（与 `codexOptions` 及 Codex Profile 默认值彻底解耦）：支持 **Execution** 分组（`Model` 经 `agy models` 异步加载并带 4s 超时与未登录优雅回退，始终提供 `Inherited` 与 `Custom…` 手动输入且绝不阻塞创建；`Effort` 支持 `Inherited / low / medium / high / xhigh / max`；`Mode` 支持 `Inherited / accept-edits / auto / plan`；`Sandbox` 支持 `Inherited / On`）与 **Workspace** 分组（可重复 `Additional dirs` 路径规范化与去重校验）。
- 持久化、草稿记忆与停机会话编辑：AGY 会话记录保存独立 `agy_options` 副本；按 AGY Profile 记忆上次应用的默认草稿（`last_agy_options`，`Ctrl+S` 应用才落盘，`Esc` 取消不覆盖已有默认，切换 `Codex ↔ Antigravity CLI` 保持 `CodexOptions` 与 `AGYOptions` 互不串改）；复用共享 `Options` 双栏（`width >= 90` 且正文 `>= 13` 行）/ 窄屏单列编辑器，同时支持 `New session → Options` 与已确认停止 AGY 会话详情页按 `o` 编辑下次启动参数（保存返回详情页并重置滚动以立即显示保存提示）。
- 官方 CLI 参数拼接：新建与 `--conversation <ID>` 恢复时与 M2 `--settings` 并行拼入精确官方 flags（`--model`、`--effort`、`--mode`、`--sandbox`、可重复 `--add-dir`），绝不创建或改写 `~/.gemini/antigravity-cli/settings.json`。
- `Sessions → Details`（`i`）与 `Resume conversation` 确认页（含 CLI 恢复确认）清晰区分「保存的下次启动覆盖项」（`SAVED LAUNCH OVERRIDES` / `Saved overrides`）与 M2 快照记录的「最近实测模型/模式」（`ANTIGRAVITY STATUS` 的 `Observed model` / `Observed mode` 及确认页 `Last observed`）。

验证结果（macOS arm64）：
- 隔离 `GOWORK=off go vet ./...`、M3 + AGY + Codex Options `-race` 回归组（28.59s，含选项校验/规范化、`agy models` 解析与未登录/超时回退、Profile 记忆与跨客户端隔离、启动与恢复 argv 拼接及 `settings.json` 零改动、停机会话 `o` 编辑、5 尺寸 TUI 渲染与 `Details`/恢复确认分离）以及全量 `go test -count=1 ./...`（182.76s）全部通过。
- 本机原生 `/Users/jesse/.local/bin/agy`（`1.5.18`）隔离 `HOME` 校验接受 Harbor 生成的 `--settings` + `--model` + `--effort` + `--mode` + `--sandbox` + 可重复 `--add-dir`（含 `--conversation <ID>` 恢复参数组合），`agy models` 未登录时迅速返回清晰提示，且零创建/改写 `settings.json`。
- 隔离真实 Herdr `0.9.5` / tmux `3.6b` 四尺寸弹窗（`160×45 → 105×33`、`100×30 → 57×21`、`80×24 → 41×16`、`60×24 → 46×15`）经 `bridge/tests/antigravity_smoke.py --fixture-launch` 全量通过：验证 `New session → Options` 编辑/取消/应用与 `profiles.json` 草稿记忆、启动 argv 精确透传 M3 参数、M2 遥测与 `Details` 清晰分离 `SAVED LAUNCH OVERRIDES` 与 `ANTIGRAVITY STATUS`、停机会话 `o` 编辑并保存下次参数，以及 `Resume conversation` 确认页分离展示 `Saved overrides` / `Last observed` 与恢复 argv 更新后的 M3 flags（叠加 M1 恢复三分支 none/same/conflict）；16 张脱敏 M3 ANSI 捕获经 `bridge/tests/render_terminal.cjs`（Unicode 15-graphemes，`--check-divider`，`60×24` 带 `--rows 24`）渲染为 PNG 并目视核对无裁切、错位或配色回归。

待验证项：Linux / 远端工作区实机；独立系统用户 / 隔离 Keyring 下真实登录态 `agy 1.5.18` 的在线 `agy models` 与多轮恢复（按单 Google 账号锁定决定暂缓，不触碰宿主 Keychain）。

## Antigravity CLI M2 官方 `statusLine` 桥接（2026-11-27）

已实现：
- 内置纯 Go 子命令 `ah _agy-statusline`（零 Node/Python 依赖、零网络请求、不读 OAuth token / Keychain），解析官方 `agy` `statusLine` JSON stdin，计算上下文占用（`context_window.used_percentage` 与 `context_window_size`）、单轮缓存命中率（仅在 `cache_creation_input_tokens == 0`、已验证独立计数第一方模型族 Gemini / Claude / GPT-OSS 且非忙碌期零读数时按 `cache_read / (input + cache_read) * 100%` 计算；其余边界诚实显示 `--` 并记录不可用原因，绝不沿用上一轮缓存值）与官方两类额度桶（`remaining_fraction` 转百分比并按 `>=70%` 绿 / `30–69%` 黄 / `<30%` 红着色；`remaining_amount` 保留原始数值与单位，绝不强转百分比），严格遵循 `NO_COLOR` 与 `AGENT_HARBOR_ASCII=1`。
- 本地脱敏原子快照（`0600`）：按 `WorkspaceID / SessionID / RunToken` 存于 `<bridgeHome>/runtime/agy-statusline/<ws>/<sid>/<run>.json`（临时文件 `0600` + fsync + 原子 rename），严格白名单仅存 `conversation_id`、`conversation_title`、`model`、上下文/缓存数值与不可用原因、`quota` 原始字段、`email`、`plan_tier`、`agent_state`、时间戳，禁止落盘任何消息正文、transcript 路径/内容或 OAuth/API 凭据。
- 会话级 `--settings` 注入与既有 `statusLine` 链式透传：AGY 启动与 `--conversation <ID>` 恢复时通过 `--settings` 传入会话级 JSON，绝不创建或改写 `~/.gemini/antigravity-cli/settings.json` 或项目 `.gemini/settings.json`；若用户配置了自定义 `statusLine`（且未 `enabled: false`），先记录快照再将原始 stdin 字节原样透传给用户命令并完整保留其输出与 `padding`/`stack_with_default`。
- Harbor UI 消费与自动标题同步：`Sessions` 宽屏右栏摘要与 `i Details`（`ANTIGRAVITY STATUS`）展示模型、Context %、Cache %、两类 Quota 桶及更新时间；未手动重命名的 AGY 会话经 `verifiedForegroundRun` 核实归属当前受管前台 run 后自动同步 `conversation_title` 到 Harbor 名称及 Herdr pane/tab 标题（复用 Codex 手动改名锁定语义，且标题绝不供应恢复身份）；当 `statusLine` 上报的 `conversation_id` 与已保存引用不一致时仅在列表/预览/Details 显示 `Review` 警告且阻止自动标题同步，绝不覆盖保存引用或绕过 Herdr `PreInvocation` hook 身份校验。

验证结果（macOS arm64）：
- 隔离 `GOWORK=off go vet ./...`、M2 + AGY + Sessions + Preview + Auto-name `-race` 回归组（28.10s，覆盖缓存命中率全部边界与无跨轮沿用、两类额度桶着色与 `NO_COLOR`/`AGENT_HARBOR_ASCII=1`、`0600` 原子快照白名单与跨 run/session/workspace 隔离、用户 `statusLine` 链式透传与零配置污染、预览/Details/不匹配警告、自动标题同步与手动改名锁定）以及全量 `go test -count=1 ./...` 全部通过。
- 本机原生 `/Users/jesse/.local/bin/agy`（`1.5.18`）隔离 `HOME` 校验接受 Harbor 生成的 `--settings` inline JSON 且零创建/改写 `settings.json`；编译版 `ah _agy-statusline` 实测彩色、`NO_COLOR=1 AGENT_HARBOR_ASCII=1` 及 `0600` 脱敏快照通过。
- 隔离真实 Herdr `0.9.5` / tmux `3.6b` 四尺寸弹窗（`160×45 → 105×33`、`100×30 → 57×21`、`80×24 → 41×16`、`60×24 → 46×15`）经 `bridge/tests/antigravity_smoke.py --fixture-launch` 实测通过：验证 `--settings` 驱动真实 `ah _agy-statusline`（同时覆盖 `remaining_fraction` 84% 绿标与 `remaining_amount` `320 credits`）、`0600` 脱敏快照、Herdr 前台自动标题同步、宽屏右栏预览与四尺寸 `i Details` 滚动展示，以及 M1 恢复三分支（none/same/conflict）；8 张脱敏 ANSI 捕获经 `bridge/tests/render_terminal.cjs`（Unicode 15-graphemes，`--check-divider`，`60×24` 带 `--rows 24`）渲染为 PNG 并逐张目视核对无裁切、错位或配色回归。

待验证项：Linux / 远端工作区实机；独立系统用户 / 隔离 Keyring 下真实登录态 `agy 1.5.18` 多轮真实对话（按单 Google 账号锁定决定暂缓，不触碰宿主 Keychain）。

## Antigravity CLI M1 原生接入与双向 Magpie 隔离（2026-11-26）

已实现：
- 本地工作区发现官方原生 `agy`（映射 Herdr `antigravity_cli` → `agy`，同时在 `nativeClientProgram`、`Draft`、`Create`、`validateProfileLaunch` 显式拒绝直接使用 Herdr 别名 `antigravity_cli` 绕过 AGY 校验），仅装 `agy` 无 `codex` 时依赖检查直接放行且 `New session` 自动选中 `Antigravity CLI` 与共享 `Antigravity environment` Profile；禁止为 `agy` 启用 Magpie。
- 启动与恢复前双向防护：拒绝 `AGY_LLM_GATEWAY_*` 前缀（含 `AGY_LLM_GATEWAY_PROXY_URL`）、`GOOGLE_GEMINI_BASE_URL`、非系统 Keychain/ADC 凭据覆盖环境变量（`AGY_CLI_FORCE_FILE_TOKEN_STORAGE`、`AGY_ACP_FORCE_FILE_STORAGE`、`AGY_ADC_AUTH`、`ANTIGRAVITY_CREDENTIAL_SCOPE`、`AGY_CDE_ENTERPRISE_AUTH`、`AGY_CDE_SEAMLESS_AUTH`），以及磁盘级 `admin_settings.json` 与 user/project `settings.json`（含 UTF-8 BOM）中的网关、`modelProvider: "gemini"`、ADC 开关、空白/非对象/损坏 JSON 配置（按 Google 文档被 CLI 忽略的其他未知字符串 `modelProvider` 不误拦），不静默剥离 `GEMINI_API_KEY`；不锁 `agy` 可执行文件 mtime/inode 以兼容正常升级。
- `New session` 选中 `Antigravity CLI` 时明示共享 OS Keychain 登录无法核验 Harbor 外部手动切号；`Conversation recovery` 显式提供 `Prepare` / `Skip` / `Cancel`；TUI 与 CLI 恢复确认页在确认前均展示已记录共享 Profile 名、精确启动命令 `agy --conversation <ID>`（窄屏确认页显示 `Command` 并在 `i Details` 展示完整命令）以及共享 OS Keychain 登录与外部写入未核验，CLI 恢复入口同样执行精确参数校验；仅新 run 同 ID `PreInvocation` 上报才确认恢复，无上报保持待复核，不同 ID 保留原引用并进入冲突复核。
- 多 Profile 与既有会话回归保护：新建表单在多 Codex Profile 下切到 `Antigravity CLI` 再切回 `codex` 时恢复原 Codex Profile 并重载对应 `CodexOptions`；仅有旧非 AGY 会话记录（如旧 `claude` 记录）且 `CODEX_HOME` 为空时继续初始化共享 `Existing environment`；AGY 先初始化且尚无 Codex Profile 时，默认 `ah new`（Codex）与弹窗 `Antigravity CLI → Codex` 切换均按 `EnsureProfiles` 同口径保留既有 `CODEX_HOME`；`Profiles` 页选中 AGY Profile 时底栏与键盘 `d` 同步禁用 Magpie default；选中 AGY Profile 后，`Extensions` 以单栏暗灰折行说明仅支持 Codex Profile，隐藏搜索框与不可用的 `Discover`/`Plugins`/`Add`/`Update`/`Refresh` 动作。
- Magpie 侧：托管实例启用 `MAGPIE_ANTIGRAVITY_ISOLATION=1` 并在根路径 `GET /` 与 `GET /api/hello` 均暴露 `antigravity_isolation: true`（打开管理 TUI 时拿 AGY 实际数据/配置目录而非整棵用户 `$HOME` 校验重叠，且打开已核验外部网关管理窗口时原样继承其 `MAGPIE_ANTIGRAVITY_ISOLATION` 设置）；本地补丁收敛在宿主配置/登录 shell 自动探测禁用、后台预热/已存 Google 账号/旧迁移记录与 Antigravity 插件自动更新及宿主加载屏蔽、以及目录与网关出口（`sharedAll` / `perKeyBarred`）拦截，不改写上游 `host.js` 或手工 CLI 命令；旧托管实例缺少该能力时拒绝新建、启动、恢复、目录（含 `ah models --url` 及其 `/`/`/v1`/`/v1/` 合法变体）与管理并提示显式重启；外部实例在 API-only 模式下过滤 Harbor 目录及传给 Codex 的 `/v1/codex/models`（含 `responses_format=lite`）且失败直接 fail-closed，已登录（caller-only）Codex 要求网关同时声明 `codex_caller_only: true` 与 `antigravity_isolation: true`。

验证结果（macOS arm64 + CNB Linux amd64）：
- **macOS arm64**：Harbor 隔离 `go vet ./...`、核心 `-race` 回归组（43.55s，含外部隔离网关管理环境继承校验）与全量 `go test -count=1 ./...`（198.09s）全部通过；Magpie `0.1.4786-harbor-dev` 瘦身补丁（11 个 Go 咽喉挂点仅 +123 行生产代码 + 2 个单测文件，零 JS / CLI 改动）4 包单测（`appdir` / `plugin` / `provider` / `gateway`，含 `GET /` 与 `/api/hello` 双标志、宿主配置/登录 shell 零回读、旧迁移记录与插件自动更新跳过、插件目录过滤、路由组过滤）及从零构建后的真实二进制负向校验通过。
- **macOS 四尺寸弹窗与 Unicode 15 PNG 复核**：`bridge/tests/antigravity_smoke.py` 在启动前校验原生 Mach-O/ELF 二进制并在停机前核对夹具根内 `(st_dev, st_ino)` socket 归属；隔离真实 Herdr `0.9.5` / tmux `3.6b` 四尺寸（`160×45 → 105×33`、`100×30 → 57×21`、`80×24 → 41×16`、`60×24 → 46×15`）同时覆盖仅装 `agy` 的新建/Hook 准备/恢复确认与 `i Details`，以及双客户端（`codex` + `agy`）下多 Profile 切回 `Profile B`、`Profiles` 按 `d` 防护和 `Extensions` 动作隐藏；共 **20 张**脱敏 ANSI 捕获（`new` / `setup` / `recovery-confirm` / `switch-codex` / `extensions-agy` × 4 尺寸）均经 `bridge/tests/render_terminal.cjs`（Unicode 15-graphemes）渲染为 PNG 并逐张目视核对无异常。本机 `agy --version` 核验为 `1.5.17`。
- **macOS Phase 0 端到端恢复门禁补全（2026-11-27）**：`bridge/tests/antigravity_smoke.py` 补齐 `Resume conversation` 按 `Enter` 后的完整三分支端到端验证（校验本机原生 `~/.local/bin/agy 1.5.18` 而不触发系统 Keychain，并在隔离夹具内编译运行原生 Go Mach-O `agy` 夹具记录精确 `os.Args` 并调用真实 `$HOME/.gemini/config/hooks.json` 的 `PreInvocation` hook `herdr-agent-state.sh`）：在全部四尺寸（`160×45`、`100×30`、`80×24`、`60×24`，含双客户端回归）下依次实测通过——(A) 精确收到 `["agy", "--conversation", "<saved-ID>"]` 且无 `PreInvocation` 上报时保持 `needs_review` 未确认并保留原保存 ID；(B) 触发同 ID `PreInvocation` 上报后确认 `recovery=ready`、`status=observed`；(C) 触发异 ID `PreInvocation` 上报后保留原保存 ID、进入 `status=conflict` 并在 UI 显示 `Conflict` 与 `Choose recovery target`（`Originally saved` / `Last reported`）。同步修复 `bridge/identity_candidate.go` 在客户端退出清空 `agent_session` 时可能覆盖已记录 `conflict` 状态的缺陷并补充回归测试；隔离 `go vet ./...`、AGY/恢复 `-race` 回归（190.35s）与全量 `go test -count=1 ./...`（172.45s）全绿。
- **CNB Linux amd64**：使用锁定校验和的 Linux `herdr 0.9.5`（`sha256=ae627579...`）、瘦身补丁构建的 Linux `magpie 0.1.4786-harbor-dev` 与 `tmux 3.5a` 完成实机验收：Linux 四尺寸 `antigravity_smoke.py`（8 组 Prepare/Skip，`105×33` / `57×21` / `41×16` / `46×15`）全绿；Linux 真实 `magpie` 负向验证通过（预置 `migrations.json`/`plugins.json`/`providers.json` 下 `GET /` 与 `/api/hello` 均返回 `antigravity_isolation: true`，`/v1/models` 与 `/v1/codex/models` 仅返回 `['group/mixed', 'safe-api/safe-model']`，直连/别名与纯 Antigravity 组均返回 404，混合组仅转发安全上游 `blocked=0, safe=1`）；Linux `go vet ./...`、核心 `-race` 回归组（101.82s）与全量 `go test -count=1 ./...`（94.61s）全部通过。

待验证项：远端工作区实机；独立系统用户 / 隔离 Keyring 下的真实已登录 `agy 1.5.18` 同一对话多轮续接（因当前仅单一个人 Google 账号，已按用户决定暂缓，不阻塞 M1 签收）。

## Connections → Remote machines 与 3 步 SSH 添加向导（2026-11-27）

已实现：
- `Connections` 顶栏下新增二级切换条（`Magpie gateways | Remote machines`，窄屏缩写 `Gateways | Remote`，`m` 键或点击切换，顶层保持 5 个 Tab 且 `←→/hl` 仍切主 Tab），`Magpie gateways` 原有交互回归未受影响。
- `Remote machines` 宽屏（`>= 90` 列且正文 `>= 10` 行）采用左列表 + 单竖线 `│` + 右详情分栏：左栏展示已保存机器、单字形语义状态（`●`/`○`/`!`）与 SSH 目标，支持 `/` 搜索与滚轮；右栏展示 SSH target、Session、Profile ID、Executable、错误诊断与 Herdr 侧边栏使用提示。窄屏退化为单列 + 单行摘要，`i` 打开滚动 Details 页，`Enter`/`c` 异步重连，`r` 刷新，`d` 打开显式移除确认页（按 opaque Profile ID 移除并明示远端任务继续运行）。
- 3 步渐进式添加向导（`a` 打开，全程 OpenSSH 密钥 / `~/.ssh/config`，无密码框）：
  1. `1 Target`：自动解析 `~/.ssh/config`（含 `Include`、过滤通配与 `Match` 块）实时模糊筛选，支持直接输入 `user@host[:port]` 或粘贴 `ssh -p ...` 命令，右侧实时预览解析结果与默认机器名。
  2. `2 Check & setup`：异步非阻塞 SSH 探测远端 OS/架构与 Harbor；若远端已装 Harbor 直接调用 `<harbor> cli probe codex [--state ...] --json` 获取权威 `cliStatus`（开发阶段假定最新 Harbor，不做旧版兜底）。提供「复用已有 Harbor / 远端直连 `install.sh` / 本机代下校验后 SSH 上传」与对齐的 Codex 安装模式，自定义路径与版本收进可折叠 `Advanced`（`a` 切换，`n` 改名）。
  3. `3 Connect`：通过通道流式更新分步进度（校验 SSH → 可选安装 Harbor → `cli probe codex` → 可选 `cli install codex` 或本机 `cliDownloadPackage` + SSH 上传 `.tar.gz` + `--from-archive --sha256` → `remote prepare --native` → `herdr machine add`），`Esc` 取消上下文，失败时支持 `s` 一键在远端下载与本机上传间切换重试。
- CLI 同步扩展 `agent-harbor remote probe --ssh HOST [--port PORT] [--state PATH] [--json]` 与 `remote add --port / --install none|auto|remote|local`，保留既有 `remote add --binary` 快速路径兼容。

验证结果（macOS arm64 + 真实 CNB Linux amd64 双机实测）：
- 隔离 `/private/tmp` 环境全量 `go test ./...` 通过（`197.2s`），`go vet ./...` 与 `-race` 专项+回归测试（含 `ssh_config_test.go`、`remote_install_test.go`、`app_remote_test.go`、`remote_test.go` 及 `Connections / Mouse / Search / Shortcuts / Feedback` 回归）通过，包含 `cliDownloadPackage` 真实调用本地 `httptest` 源 + SHA-256 校验 + SSH 管道上传与 `--from-archive --sha256` 验证，以及 `160×45`、`100×30`、`80×24`、`60×24`、`45×15` 窄编辑/点击命中与 `NO_COLOR` / `AGENT_HARBOR_ASCII=1` 零溢出断言。
- 隔离真实 Herdr `0.9.5` / tmux 弹窗门禁 `bridge/tests/remote_ssh_popup.py` 通过，覆盖外层 `160×45`、`100×30`、`80×24`、`60×24` 四尺寸的 `Magpie gateways` 回归、`Remote machines` 列表、`1 Target`、`2 Check & setup`、`Advanced` 折叠与 `?` Help；另补采真实连上 `CNB-Live` 后的宽窄列表与移除确认页，共 21 帧脱敏 ANSI 捕获在 CNB 经仓库 Unicode 15 渲染器（`bridge/tests/render_terminal.cjs`）生成 PNG 并逐帧人工复核对齐、分隔线与底栏无溢出（属终端重渲染，非原生像素截图）。
- 真实 Mac arm64 → CNB Linux amd64（Debian glibc 2.41）跨主机 OpenSSH 实测全链路通过（本地使用隔离 `/private/tmp` 状态目录）：真实 `remote probe --ssh cnb --json`；真实从 GitHub Releases 本地代下 `v0.1.0-dev.15-linux-amd64` + SHA-256 校验 + SSH 上传安装到 `/root/.local/share/agent-harbor/current/`；更新 Linux 最新 `agent-harbor` 后真实运行远端 `cli probe codex --state --json`（识别 `codex 0.172.0 npm compatible`）；真实 `remote add CNB-Live --ssh cnb --install auto --native`、`remote list --json`、`remote status CNB-Live --json`（`reachable`）与 `remote remove`；真实跨平台下载官方 Linux `codex-package-x86_64-unknown-linux-musl.tar.gz` + SSH 上传 + 远端 `cli install codex --from-archive --sha256 --json`（安装为 `harbor-managed`、`compatible` 且 `app_server/remote_socket/no_daemon` 全绿）。该轮实测抓出并修复了 CLI 强加 `-o StrictHostKeyChecking=yes` 覆盖 `~/.ssh/config`（导致 CNB 等临时容器失败）的问题。

未验证项：原生终端像素截图。

## Settings → CLI 客户端管理（2026-11-27）

已实现：
- `Settings → Environment & Profiles` 新增 `CLI clients` 条目（位于 `Profiles & environments` 下方，顶层仍保持 5 个 Tab），摘要显示 Codex 版本及安装/更新概览，Enter 进入 `⚓ Harbor › CLI clients`，Esc 返回 Settings 并保焦原行。
- 宽屏（`>= 90` 列且正文 `>= 8` 行）采用左右双栏加单竖线 `│` 布局：左栏动态列出 Codex、内置声明客户端（`Claude Code`、`Pi`、`Gemini CLI`、`OpenCode`）、Herdr `integration.list` 发现项与自定义注册项的兼容状态、当前版本与更新/进行中提示（`↻ Updating 38%`）；右栏显示聚焦项的状态、版本、自动推断的安装来源（Cellar/Caskroom/node_modules/standalone）、路径、能力检查（Codex 的 `app-server` / `--remote` / `--no-daemon`）与实时更新进度/日志。窄屏（`< 90` 列，含 `60×24`）自动退化为单列加单行摘要与固定两行底栏。
- 交互与安全边界：Enter / 二次点击打开只读 `Details`（或正在更新时直接进入实时进度页 `cli-updating`）；`u` 打开显式更新/安装确认页（Codex 支持 `m` 在系统更新与 Harbor 托管校验包间切换），确认后在后台无焦点 Herdr tab 启动更新并进入实时进度页（展示 4 步进度/进度条或实时命令输出流），按 `Esc` 返回列表继续后台执行，按 `f` 切去查看后台 tab，按 `x` 终止子进程组并关闭 tab；更新成功后自动关闭后台 tab 并刷新状态，失败时保留后台 tab 便于排错。`p` 打开共享输入框设置或清空自定义可执行路径（校验失败留页报错，状态文件损坏 fail-closed）；`c` 强制检查远端更新，`r` 立即重探本地二进制，`?` 打开上下文帮助。异步消息带 generation 防乱序覆盖。
- CLI 能力：`agent-harbor cli status|probe|check|install|update|set-path|clear-path [--json]` 共用同一 Go 内核，支持跨平台 `--os/--arch --download-only` 下载与 SHA-256 校验，供后续 `remote-ssh-tui` 复用；Codex 与非 Codex 启动路径统一按捕获的 Profile 环境及自定义/托管覆盖解析。

验证结果（macOS arm64）：
- 隔离环境 `go vet ./...`、`-race` 专项与回归测试（含 `cli_manager_test.go`、`app_cli_test.go`、`settings_test.go`、`extensions_test.go`、`cli_version_test.go`）及全量 `go test ./...` 通过。
- 隔离真实 Herdr `0.9.5` / tmux 弹窗门禁 `bridge/tests/cli_clients_popup.py` 通过，实测外层 `160×45`、`100×30`、`80×24`、`60×24` 四尺寸的 Settings 入口、宽窄切换、Details、更新确认、无效路径拦截、Help 与 Esc 返回，以及本地 `cli probe codex --json` 输出。
- 真实公网与本机 `PATH` 隔离实测通过（临时 `--state` / `XDG_CACHE_HOME` 并在退出后清理）：真实探测全部 5 个本地 CLI（Codex `0.172.0` npm、Claude Code `2.1.322→2.1.332` standalone、Pi `0.80.6→1.6.1` npm、Gemini CLI `0.32.1→0.71.1` Homebrew、OpenCode `2.3.0→2.4.2` standalone）；校验 Claude Code 真实 `manifest.json` 与 `darwin-arm64`/`linux-x64` `HEAD 200`；实测完整下载并校验 179 MB 官方 `codex-package-aarch64-apple-darwin.tar.gz`，经 `os.OpenRoot` 解包安装并在 `PATH=""` 下通过能力探测。该轮实测抓出并修复了 `v` 前缀 semver 解析、Homebrew Node 全局 `node_modules` 来源误判、以及 300 MiB 下载上限和 3 分钟下载超时过小问题。

未验证项：`remote-ssh-tui` 远端调用联调（该分支尚未开工）、Linux/远端实机运行、真实 Claude/npm/Brew 在线原地升级执行及原生终端像素截图。

## Sessions 停止前最后画面与 Codex Service tier（2026-11-26）

已实现：
- 主动停止前单屏抓取：在 `Stop process` / `ah stop-session` 通过全部权限与进程归属校验后抓一屏，发 `SIGTERM` 前重新核验会话记录、进程组、启动令牌与 Profile 归属；在 `ah stop` 关闭自管 Herdr 前，以共享总超时上限（默认 3 秒，并发抓取并复用前后观测核对）对可验证归属的受管会话批量抓取。空屏、超限、身份不明、超时或写入失败均不阻止原有停止流程，也不改变停止和恢复的权限检查；普通弹窗热更新不额外抓取。
- 私有状态落盘与归属隔离：每个受管会话仅在私有 Harbor 状态目录 `stopped-previews/<session_id>.json`（目录 `0700`、文件 `0600`）保存一张，记录抓取时间及会话／`run_token`／socket／pane／tab／terminal／CLI／Profile 归属。落盘前复用 `parsePreview` 的控制序列过滤、512 行与 64 KiB 限制并保留安全 SGR 颜色，读取时再按当前终端颜色配置与 `NO_COLOR` 重新过滤；不存原始 RPC 响应，不进 `sessions.json`、日志或 `sessions --json` 导出。External 不保存；删除会话采用两阶段暂存清理（写 `sessions.json` 前在同目录重命名暂存，写盘失败自动回滚恢复原快照，清理失败则阻止删记录），避免破坏会话与快照状态一致性；启动新运行后清理旧文件（清理失败在 stderr 告警，同时读取端仍按 `run_token` 与活跃进程检查拒绝复用上一轮画面）。
- 宽屏停止态展示与降级：宽屏选中可匹配的 Stopped 会话时在右栏原位渲染快照，分隔线轻标 `Last screen · HH:MM`（跨日 `Jan 2 15:04`，跨年 `2006-01-02 15:04`），支持右栏滚轮查看上方裁切行（`↑ N above`）与 `truncated` 标记；不增加后台轮询。无匹配快照保留现有 `Terminal stopped`（或 `Terminal not currently observed`）；窄屏不读盘、不改布局。
- 会话 Codex Options 新增 `Service tier`（`Inherited` / `Fast` / `Flex` / `Ultrafast`）：放在 Execution 组 `Reasoning` 下方，支持新建会话、停止态编辑、左右键快调、摘要与 Details 展示及 Profile 记忆（`LastCodexOptions`），通过 `-c service_tier="..."` 传入 Codex；不加入 `Profiles → Codex defaults`。

验证结果：
- macOS arm64：`go vet ./...`、`-race` 专项测试（含 `stopped_preview_test.go` 删除清理失败 fail-closed、批量总超时与单停抓屏、`codex_options_test.go` / `app_selector_ticket06_test.go` / `magpie_responses_test.go`）及全量 `go test ./...` 通过；隔离真实 Herdr `0.9.5` / tmux `3.6b` 门禁 `bridge/tests/sessions_stopped_preview.py` 通过（外层→内层 `160×45→104×33`、`100×30→56×21`、`80×24→40×16`、`60×24→45×15`），6 帧脱敏 ANSI 经仓库 Unicode 15 渲染器通过 `--check-divider` 并逐张复核 PNG。真实 `codex 0.172.0` 隔离验证 `-c service_tier="fast|flex|ultrafast"` 生效，并验证 `flex` 会话内 `/fast` 行为。
- CNB Linux amd64（`go 1.26.3`、Herdr `0.9.5`、tmux `3.5a`）：`go vet ./...`、`-race` 专项测试与全量 `go test ./...` 通过；隔离真实 Herdr 门禁 `bridge/tests/sessions_stopped_preview.py` 直接运行通过（无 `/private/tmp` 或 `file` 依赖，以服务进程更换与空 `agent.list` 验证重启），外层→内层尺寸同为 `160×45→104×33`、`100×30→56×21`、`80×24→40×16`、`60×24→45×15`，保留 6 帧脱敏 ANSI 捕获。

未验证项：远端 SSH 工作区实机、真实长会话客户端（Codex/Claude）主动停止画面、Magpie 上游对 `service_tier` 的透传与原生终端像素截图。
[验收步骤](../bridge/tests/README.md#sessions-stopped-preview)

## Codex Responses 格式（2026-11-25）

新建页选 Codex 和 Magpie 后，Options 的 Execution 组在 Reasoning 下方显示
Responses format。新建页的 Options 摘要显示生效格式，目录未验证时显示
Format unverified。Enter 编辑，Ctrl+S 应用 Options，Esc 取消本层。Lite 不可用时
保留该选项并说明原因。换线路后回到 Automatic。Details 和恢复确认页显示已保存
的格式，恢复仍要求保存的 Lite 线路可用。

隔离 macOS arm64 使用 Herdr 0.9.5、Codex 0.172.0 与 Magpie 0.1.4786 源码候选。
默认转发设置下，模拟线路通过三种格式、组路由 Lite 禁用及同一对话恢复。真实
aihub 通过三种格式、Lite shell 调用及同一对话恢复。真实 Codex 与模拟 OAuth
验证登录态目录及 Lite 转发。现有 Options 的原生路径、Profile 默认设置及
Magpie 路由组恢复通过独立回归。Linux、远端和更新后的发布包待验证。
[验收步骤](../bridge/tests/README.md#responses-lite)

## Sessions Pin、Archive 与组内折叠（2026-11-25）

已实现：
- Pin / Unpin（`P`）：持久化保存并在所属组（`Active` / `Stopped`）顶部显示 `📌`，不设全局 Pinned 组、不重复列出，状态变化时跟随移动，筛选照常生效；External 不提供 Pin。
- Archive / Unarchive（`A` 归档、`g` 打开独立 Archived 视图、`u` 取消归档）：执行归档时持有会话锁并重新核验当前 Herdr 运行态，仅允许 `not_started` / `historical_exit` / `confirmed_exit`，拒绝 `Idle`、`Done`、运行中及暂时观察不到/离线记录。不停止进程、不调用客户端归档、不改对话、Profile、连接或 Pin。Archived 视图中 `Enter` 打开 Details（不启动/恢复），必须先显式 Unarchive 才能走启动或恢复流程。
- Remove record（`x`）：普通列表与 Archived 视图共用确认页与运行保护，只删 Harbor 记录，不删客户端历史、终端或项目文件。
- 组内折叠：`Active` 仅折叠明确观测为 `Idle`/`Done` 的未置顶普通记录；`Stopped` 仅折叠 `historical_exit`/`confirmed_exit`/`not_started` 的未置顶普通记录；每组默认展示 5 条可折叠记录，超出显示 `▸ Show N more`。Pin、需要关注记录与当前选中项不被自动收起；`External` 和 `Archived` 不折叠。`j`/`k` 仅走可见行；`Enter` 在操作行原位展开为 `▾ Show less`；深处可用底栏 `z Collapse group` 收起并回焦操作行；搜索匹配所有折叠项；刷新不重置展开状态或悄悄换焦。

验证结果（macOS arm64）：
- Go `go vet ./...` 与 `-race` 回归（含 `app_sessions_organize_test.go` 持久化、重新核验、118 条纯键盘跨组/展开/深处收起/搜索/刷新、宽窄列对齐及 ASCII 降级）全部通过。
- 隔离真实 Herdr `0.9.5` / tmux 实机门禁 `bridge/tests/sessions_organize_popup.py` 通过（110 条记录，覆盖外层 `160×45`、`100×30`、`80×24`、`60×24` 弹窗），12 帧带色 ANSI 均经仓库 Unicode 15 渲染器生成 PNG 并逐帧核对：验证纯键盘跨组、折叠 Idle 会话切 `working` 后重新露出且 Herdr 进程组未动、展开前后宽窄列对齐、深处 `z` 收起回操作行、搜索折叠项、Pin 持久化、Idle 拒归档、Archive/Unarchive 保留原对话/Profile/Magpie 连接与 Pin，以及 Archived 中 Remove 不删客户端历史文件。

未验证项：Linux/远端工作区实机、原生终端像素截图。

## Codex Options 双栏编辑

新建会话、停止会话的启动选项和 Profile Codex defaults 共用编辑器。宽屏左侧按
Execution / Context / Advanced 显示当前草稿，右侧显示聚焦字段的候选及说明。
上下键选字段，左右键快调 Execution 和 Context，Reasoning 只使用当前模型返回的级别。
Enter 在右栏编辑，确认或取消后回到原字段。窄屏和矮窗使用单列。Writable dirs
可连续修改，Done 接受列表；Ctrl+S 才应用整页。窗口和压缩阈值独立。

macOS arm64 的隔离 Herdr 0.9.5、Codex 0.172.0、Magpie 0.1.3528-harbor-dev
通过外层 160×45、100×30、80×24、60×24 弹窗验收。覆盖键盘快调、鼠标选择推理、
候选取消、数值校验、目录提交、Profile 保存和 Native/API-only Magpie 恢复，
使用隔离的模拟提供商。Go 回归另覆盖编辑中缩窗和过期异步结果。Linux、远端及真实
provider 未验证。

## Sessions 彩色只读终端预览（2026-11-23）

宽屏摘要的 `o Context` 原位替换项目上下文。第一行会话名/Working 保持不动；第二行收起只显示项目目录名，展开显示 `~` 家目录缩写与中间截断的长路径，分支锚在路径旁。第三行收起显示 CLI、连接和模型末段，模型过长从左截断；展开补全路由前缀，并让适用的 Profile 尽量同行。字段按实际列宽续行，不固定总行数，诊断单独放末行。展开需要留出八行预览，空间不足时沿用 `i` Details，搜索框内的 `o` 仍是输入。Git 查询只读所选 Session 工作目录的 `HEAD`，与读屏和动画分开；无 Git 仓库则省略分支，分离 HEAD 显示短提交号，不查工作区脏状态。

已实现 Sessions 宽屏双栏预览、窄屏两行列表、统一列表/滚轮几何、ANSI 安全解析与
宽度裁切、加载/空屏/停止/断连占位，以及按 pane/socket/run/Profile 核验的可取消读取。
选择切换立即清屏，150ms 防抖，单一在途读取；窄屏、Help、离页和挂起时不读屏。Working
图标呼吸和选中项文字扫光由独立 UI 时钟驱动，五秒实测 2 次预览 RPC，动画不增加 RPC。

macOS arm64 隔离验收使用 Herdr 0.9.5、原生 Codex 0.169.0、Magpie 0.1.3528-harbor-dev、
tmux 3.6b；真实 Native 与 Magpie 回合均在未聚焦的 Sessions 预览中显示。弹窗外层/实际
内层为 `160×45/104×33`、`100×30/56×21`、`80×24/40×16`、`60×24/45×15` 和矮窗
`160×20/104×13`。ANSI 帧经仓库 Unicode 15 渲染器通过，保留脱敏多帧 Working、Native、
Magpie、Stopped、External 和 Offline 证据。

新版摘要使用相同五种尺寸，在隔离 Herdr 0.9.5、Codex 0.172.0 和 tmux 3.6b 复测。
外层 `160×45`、实际弹窗 `104×33` 的合成会话确认模型末段、展开后 Profile 同行、诊断末行，
窄屏读屏 RPC 为零。Go 回归另验证少一列才换行、中文模型名从左截断及长路由续行。

仍缺：Linux/远端真实客户端运行证据、真实授权账号回合、像素级原生终端截图；Native/Magpie
弹窗 fixture 的 provider 回合使用隔离 loopback 合成 provider。Herdr 同 pane 内短暂挂起/换
前台进程的读取语义已按用户决定接受为“读取此刻 pane 画面”，不作为串屏缺陷处理。

## 5-Tab 重排、omp 风格双栏 Settings 与 Extensions 管理（Milestone B，2026-11-23）

| 入口 | 交互与状态 |
|---|---|
| 顶层导航与 Profiles | 顶栏更新为 5 个高频 Tab：`🚢 Sessions` · `🧩 Extensions` · `🐦 Connections` · `👤 Accounts` · `⚙ Settings`。`Profiles` 收进 `Settings → Environment & Profiles`（Esc/选定返回 Settings），全局保留 `p` 快捷键直达。单 Profile 时 `Sessions` / `Accounts` / `Extensions` 弱化 Profile 字段露出，多 Profile 时自动显示当前短名。 |
| Settings（omp 风格双栏） | 宽屏（`width >= 76`）左侧为可鼠标点击的分区导航列（当前分区用光标 `brand` 粗体高亮，非当前分区暗灰），右侧分列各区与下划线标题（当前光标所在分区条目亮白，其余分区暗灰）。已改但未保存项整行用黄色（`warn`）标示；底部灰字说明当前聚焦项；存在未保存修改时尝试 `Esc`/切页在灰字上方弹出醒目红色（`bad`）`⚠ Unsaved changes` 提示（再次 `Esc` 放弃）。窄屏（`width < 76`）隐藏左侧分栏，退化为单列。 |
| `🧩 Extensions` | 首页先显示本地 Skills，再异步合并 Codex `skills/list`；同一弹窗内按 Profile 短期缓存，`r` 强制刷新。`d` 打开 Discover，输入框接收 `hjkl`，结果留在 Harbor 内，`a` 安装选中项。首页 `a` 的关键词进入 Discover，仓库来源交给 Skills CLI。`u` 更新，`x` 确认后卸载。`b` 打开 Plugins 占位页，`m` 进入 Marketplaces 占位页，`Esc` 逐级返回。两个占位页只有导航。 |

Milestone B 历史验证（含当时的 Plugins 实现）：
- Go `go vet ./...` 与 Milestone B + Settings + UI 全组 `-race` 回归（含 `TestScanLocalSkillsDeduplicatesSymlinkAndReadsProfileToggle`、`TestResolveSkillsCLIPriority`、`TestBuildPluginSyncPlanDiffsManifestOnly`、`TestExtensionsUIToggleSyncAndNavigation`、`TestSettingsTwoColumnOmpStyleUnsavedAndNarrowMode`、`TestSettings*`、`TestAccounts*`、`TestProfile*`、`TestSessions*`、`TestMouse*`）全部通过（19.2s）。
- 隔离真实 Herdr `0.9.5` + 原生 Codex `0.169.0` 实机验证 8 步全绿：5-Tab 导航、发现共享 `~/.agents/skills/demo-review` 与 Codex 内置 skills、在 Default Profile 用 `Space` 切换为 `Disabled`、`Extensions` 外层 `160×45`/`100×30`/`80×24`/`60×24` 四尺寸排版与滚动条不裁字、宽屏双栏 Settings 与底部灰字说明、Settings → Profiles 新建 `Work` 后 `Esc` 直返 Settings、改键黄字高亮 + 首次 `Esc` 红字 `Unsaved changes` + 窄屏 `60×24` 隐藏左栏 + 二次 `Esc` 放弃、切到 `Work` Profile 验证 `demo-review` 保持 `Enabled` 且出现 `y Sync plugins`。

B.1 当前状态和待验证项见[Extensions 交接记录](extensions-handoff.md)。

## 会话槽位自动跟随与 Sessions 分组降噪（Milestone A，2026-11-23）

| 入口 | 交互与状态 |
|---|---|
| Sessions 列表 | 复用 Accounts 的共享灰色分组横条（`groupBand`），底层抽离可扩展的 `sessionGrouper` 接口，本期内置 `Active` / `Stopped` / `External` 三组（空组隐藏）。受管记录固定紧凑 2 行（主行名称 + Herdr 语义状态 + 可选短状态码 `[Conflict]`/`[No ID]`/`[Review]`/`[Offline]`；副行用低饱和色区分项目名、客户端、连接，单 Profile 时隐藏 Profile 名和顶部冗长后缀）。外部未托管进程（如 `agy`）仅显低调灰色 `External`，不再生成黄色警告行。 |
| 窗口内切对话 | 已核实前台运行内 `/resume`、`/agents`、`/new` 切到新合法对话并触发 hook 时自动跟随最新对话，在 `conversation.history` 记录切换轨迹（Details 可见），保持 `ready`；双活撞同一 UUID 仍标 `conflict`；升级前遗留旧 `conflict` 保留显式二选一。 |
| Enter 恢复确认 | 正常 `ready` 停止会话保留轻量一次确认页，`Current login and other writers: unverified.` 由黄色降为低调 `muted` 灰字。`--no-daemon` 回退窗口与旧窗口保持诚实上报，不自动关窗重开。 |

macOS arm64 隔离验证：
- Go `go vet ./...` 与 Milestone A 全组 `-race` 回归（含 `TestCandidateVerifiedInWindowSwitchFollowsAndRecordsHistory`、`TestCandidateDuplicateActiveConversationMarksConflict`、`TestStatusGrouperPartitionsAndHidesEmptyGroups`、`TestStatusRoleAvoidsYellowForNormalLiveStates`、`TestSessionsGroupedLayoutNoiseReductionAndNavigation`、`TestProfileNative*`、`TestMouse*`）全部通过。
- 隔离真实 Herdr `0.9.5` + 原生 Codex `0.169.0` + Magpie `0.1.3528-harbor-dev`：`query_recovery_real.py --enter-recovery` 通过（含活窗口聚焦、遗留旧冲突二选一恢复与旧 shell 保留）；隔离实机 `/new` A → B 窗口内切换通过（自动跟随 B、记录 `herdr-hook` 轨迹、外层 160×45 / 100×30 / 80×24 / 60×24 实时弹窗验证 `Active` 分组与零黄字状态、退出后 Enter 精确恢复 B 历史且确认页无黄字告警）。
- 仍待验证：Linux / 远端工作区实测、真实线上账号切换、Unicode 15 渲染 PNG 截图基线（本次在真实 Herdr/tmux 四尺寸直接校验了带色 ANSI 文本与 RGB 序列）。

## Codex 权限与 Magpie 选模型（2026-11-20）

| 入口 | 交互 |
|---|---|
| New session → Options | 底部说明随当前字段变化。Sandbox 和 Approval 的候选也各有说明。Context window 指向 Codex `/status`，Auto compact 和 Post-turn compact 分别说明各自的触发规则。 |
| New session → Model | 有已选实例、可用默认实例或唯一已验证实例时直达目录。目录打开就能输入，方向键选结果，Enter 应用，Ctrl+O 换实例。实例有歧义或目录读取失败时给出可选实例。 |

Go 界面回归覆盖默认实例、直接搜索和应用、取消恢复、目录失败与小窗口。隔离 PTY 用模拟实例和生产界面验证了四种尺寸的直接搜索、应用和字段说明。Codex 0.169.0 的 stdio App Server 验证收到 500,000 和 Full access / Never。直启 Codex 的 `/new` 实测换了会话 ID，`/status` 仍显示 500K、Full access 和 high。

macOS arm64 的隔离 Herdr/tmux 验收通过了 Native 和 API-only Magpie 路由组的原会话恢复、新窗口 `/new` 和四尺寸 Options。Codex 拒绝远端终端传入 Writable dirs，也拒绝恢复时从终端传入 Sandbox 和 Approval。两类参数都由私有 App Server 在对应启动路径提供。0.169.0 的恢复窗口执行 `/new` 时，实测保留了窗口、推理和可写目录，Approval 回到 Ask for approval。服务端使用的是模拟提供商。

## 工作区快捷键（2026-11-20）

Settings 按动作列出 Herdr 前缀、Harbor、Magpie、新建会话和设置。
Enter 打开绑定列表，可添加、修改或删除单个键位。改动先存为草稿，
Ctrl+S 校验并热加载。冲突提示显示已使用键位的动作。升级保留旧绑定，
默认仍用 Ctrl+B，新建会话的直达键按需设置。

CNB Linux amd64 使用打包的 Herdr 0.9.5、原生 Codex 0.170.0 和隔离
tmux。在 160×45、100×30、80×24、60×24 实走鼠标与键盘编辑、重复绑定
提示、取消、保存、双前缀、替换前缀和重启。验证了 `prefix+a` 与
`Ctrl+G` 打开同一个 Harbor 弹窗，`Ctrl+T` 打开 Magpie，`Ctrl+N`
打开新建会话表单。取消表单后会话列表为空。彩色和无色模式均通过，
也检查了 Harbor 内的 Settings 搜索返回和传统 `n` 入口。
macOS 和远端客户端此次未实测。
[验收步骤](../bridge/tests/README.md#workspace-shortcuts)

## Accounts 原窗口切号（2026-11-20）

Accounts 通过 Herdr 检查受影响的 Codex 窗口，忙时显示正在等哪个窗口，Esc 取消。结果页先显示 Profile 保存的登录，再显示各窗口是否采用；旧窗口没有专用 App Server 不再导致空闲状态被误判。不登录仍保留原账号列表。

隔离 macOS arm64 用原版 Codex 0.170.0、Herdr 0.9.5、codex-auth 0.4.0 和 Magpie 0.1.3528-harbor-dev 复测。Native 和已登录 Magpie 均通过忙时等待、取消和同窗口 A → B；Native 下一条请求带 B，Magpie 仍用原提供方凭据，官方额度请求带 B。外层 160×45、100×30、80×24、60×24 均检查等待和结果页，另在四尺寸实走已存登录与不登录。Native App Server 与 API-only Magpie 的原对话恢复和启动选项通过回归。请求均发到本地模拟服务，真实授权账号和远端仍待测。[验收步骤](../bridge/tests/README.md#accounts-popup)

## Accounts 未登录选项（2026-11-19）

`Not signed in` 和已存账号在同一张表里。已存账号按 `s` 应用，Enter 仍打开详情。未登录行用 Enter 或再次点击进入确认，Esc 回到原行。确认登出后打勾，保留已存账号；仍没有实测账号在线刷新时，不能根据这个勾号判断当前窗口的登录。

macOS arm64 用隔离 Herdr 0.9.5、Codex 0.170.0 和 codex-auth 0.4.0，在外层 160×45、100×30、80×24、60×24 测试空账号、两步点击、取消和 A → 未登录 → B → A。Go 回归检查额度保留和按准确账号键切换。没有改动会话活动拦截；这次弹窗验收未用真实账号，也没有在有其他 Codex 窗口运行时切换。[验收步骤](../bridge/tests/README.md#accounts-popup)

## Enter 恢复（#21 决定 1）

Sessions 显示 Enter 将进入终端、恢复对话或选择恢复目标。原运行已结束时，Enter 先只读检查旧 pane。能核实原 shell 时直接进入一次确认，恢复后旧 shell 仍在。无法确认时正文显示原因和 Recheck。只有已核实目标 pane 才显示 View old terminal。

旧冲突在同一页列出 Originally saved 和 Last reported。上下键或 j/k 选择，Enter 确认，Esc 回原选中行。鼠标首次点击选中，再点当前行等同 Enter。完整引用与原始证据放 Details。确认前重查目标、运行、Profile 和连接。交接终端前检测到的启动失败可在同页 Retry recovery，保留已选目标。客户端接管终端后的报错显示在新终端。

macOS arm64 上用隔离 Herdr 0.9.5 和 Codex 0.170.0 在外层 60×24（无色）、80×24、100×30 和 160×45 实机通过。覆盖 Sessions 活会话单行、既有 Stop process 确认和取消、旧 shell 保留、确认过期、禁用 hooks 和冲突选择。160×45 的已选目标在缩到 60×24 再放大后仍在。此前 100×30 的并行验收有一次 Codex 0.169.0 在交接后报 `Interrupted system call`，用 0.170.0 串行复跑未复现。[验收步骤](../bridge/tests/README.md#enter-recovery-21-decision-1)

用 Magpie 0.1.3528-harbor-dev 停止隔离网关，确认错误留在恢复页。网关重启后按 Enter 重试，恢复同一对话、Profile 和连接，保留旧 shell。验收使用合成提供方。

## 不停机升级 Harbor 弹窗（2026-11-19）

已有工作区第一次运行新版 `ah` 时迁移可识别的快捷键、状态命令和插件入口。macOS arm64 隔离实测从 Harbor dev.8 升级到本地候选，最终复测使用 Herdr 0.9.5 和 Codex 0.170.0。脚本路径运行生产安装器和 `ah update`，并验证热加载及插件注册失败后的回滚。Homebrew 7.0.15 在独立前缀实跑 `brew install`、`brew upgrade`、`brew cleanup`，确认旧 keg 已删除。两种路径均验证旧弹窗继续运行，关闭重开后使用新版，Herdr 与 Codex PID、原 pane 和未发送草稿保留，自定义快捷键仍可用，并能从新版弹窗启动受管 Codex。Linux 的不停机升级实测仍待验证。[验收步骤](../bridge/tests/README.md#live-popup-upgrade)

## Codex 启动选项与 Profile 默认值（2026-11-19）

| 入口 | 操作与结果 |
| --- | --- |
| New session → Options | 在 Model 和 Name 之间进入独立字段页。上下键选择，Enter 编辑，Ctrl+S 应用并记忆，Ctrl+R 清为继承，Esc 取消未应用修改并返回 Options 行。Native 与 Magpie 共用同一环境绑定的记忆。 |
| Profiles → Codex defaults | `c` 编辑所选 Codex 环境的三个窗口/压缩字段。`p` 选择要检查的项目，`r` 重读保存值。显示选中字段的生效来源；共享环境保存前确认作用范围。 |
| Sessions → Details | 保存的窗口和 Codex 实际报告的窗口分别显示；无法核实对话和运行归属时不报猜测值。已确认停止的 Codex 会话可按 `o` 编辑下次启动参数，不改对话或连接。 |

合入 Enter 恢复后，隔离 macOS arm64 Herdr/tmux 实走四种尺寸的新建表单与 Options，检查无效数字留在编辑器、推理候选随模型、应用后重开保留、取消不覆盖记忆、共享 Profile 默认值保存。80×24 复测了恢复目标选择和保留旧 shell。

macOS arm64 和 Linux amd64 用 Herdr 0.9.5、Codex 0.170.0 和 Magpie 0.1.3528-harbor-dev，通过 Native、Magpie 路由组和 Native owned App Server 的同一对话恢复。两成员目录容量不同，恢复请求仍携带原对话历史。`/status` 报告 11,400 token 窗口、推理 high、workspace-write 的附加目录和 never；编辑停止的 Native 会话并恢复后报告 15,200。使用合成提供方，不覆盖真实 ChatGPT 登录、joined 官方供应商或真实远端工作区。[验收步骤](../bridge/tests/README.md#codex-options-and-defaults)

合并后的 macOS 路由组复测有一次在到达输入框前报 `Interrupted system call`。用独立 PTY 直接启动 Codex 即可复现：Codex 在后台初始化终端时收到 `SIGTTOU`，切到前台并继续运行后退出；在执行前交接前台则正常。这段终端交接逻辑早于 Options。后续修复在执行客户端前完成交接，并在退出或执行失败时还原前台。真实 PTY 回归在旧逻辑上失败；修复后，回归测试、管道启动以及 Native 和 Magpie 路由组的同一对话恢复在 macOS arm64 和 Linux amd64 均通过。

## Codex Accounts 401 与登录续期（2026-12-03）

已实现。额度请求返回 401 时，Accounts 在对应账号行显示 HTTP 401，Details 给出处理方式。手动 `r` 会在当前登录的过期得到确认时让官方 Codex 尝试续期。未选中账号继续使用自己的已保存凭据，按 `s` 选中后可续期并重新查额度。新建已登录的 Magpie 会话也会尝试续期，核对同一账号后再继续。

保留上一轮的 401 直到该账号收到新的额度结果，名单缓存不会盖掉这个错误。Go 回归覆盖有旧余量的失败账号。隔离 Herdr 在 60 列暂停未选中账号的请求，确认该行仍显示 401，同时当前账号保留上次额度。

Codex 分组使用共享 Bubbles spinner。刷新文字立即出现，动画延迟 175 ms，并在查询完成或离开总览时停止。四种外层尺寸的彩色与无色场景均在隔离 Herdr 中暂停请求，确认 spinner、旧额度和 401 可以同时显示。另验证单账号超时、重试和详情的最后查询时间。

Codex 总览把 `r` 标为 `Refresh all`，刷新中显示 `Refreshing all quotas…`。两处都指当前 Profile 的额度批次，选择光标仍可用于打开某行详情。

光标移到 401 行时，Enter 显示为 `Login help`。详情根据该登录状态提供 `s Use this login`、`r Retry renewal` 或 `n Sign in again`，并说明切号或重登的作用。Go 回归覆盖三个入口，隔离 Herdr 在四种尺寸验证查看详情、保留当前账号，以及从详情显式选用过期登录后恢复额度。

首次自动刷新遇到请求失败时，该行显示 `Request failed`，详情可以直接用 `r Refresh all quotas` 重试。隔离测试用随包 codex-auth 先模拟无 HTTP 状态的请求失败，随后为同一账号返回 401，确认另一账号的额度正常显示。

macOS arm64 用真实 Codex 0.172.0、Herdr 0.9.5、tmux 和随包 codex-auth 0.4.0 对接本地合成额度与 OAuth 端点。四种外层尺寸验证 A 正常显示额度、B 返回 401，以及刷新后选中账号保持一致。验证过期 B 选中后续期，切回 A 后继续显示 B 的额度，及 A 在本地到期和服务端报到期两种情况下续期。连接随包 Magpie 新建会话时，过期的 A 续期后仍以同一账号建立 caller 连接。Native 会话切号的忙时等待、取消和同对话第二回合另有隔离验证。真实账号及 Linux、远端仍待实测。 [验收命令](../bridge/tests/README.md#accounts-popup)

## Accounts 登录被阻止（2026-11-19）

已修复：同一 Profile 的会话活动无法确认时，凭证写入会被阻止。结果页先说明哪个会话阻止了操作及原因；未检查登录时不显示 `Login: unconfirmed`。返回 Accounts 保留原账号和额度；若操作已开始并实际重查，则使用重查结果。

macOS arm64 隔离 Herdr/tmux 用合成账号在 dev.7 复现返回后账号行消失，在修复版本的 160×45、100×30、80×24、60×24 验证提示和返回流程。保留合成 ANSI；未提交真实账号授权，也未停止用户会话。

## Accounts 重开弹窗的额度刷新（2026-11-18）

已修复。新弹窗在 API 查完前显示账号池的同账号缓存或本地额度快照。已显示的 API 额度优先保留到新结果到达。缺少快照的窗口在等待时显示 `...`，完成后仍无数据才显示 `N/A`。兑现重置卡继续要求 API 当前结果。

macOS arm64 的隔离 Herdr 弹窗在 160×45、100×30、80×24、60×24 使用合成 codex-auth 数据验证首次进入、切页回来和延迟刷新，宽屏也验证退出并重开弹窗。Go 回归覆盖无缓存、缓存与本地数据，以及保留已显示的 API 额度。真实账号此次未验。

## 导航、点击和刷新（2026-11-18）

- 已实现。顶层页面用左右键或 h/l 切换，上下键或 k/j 移动光标或滚动。Tab 和 Shift+Tab 不再切焦点。搜索和编辑框照常接收普通字符。Accounts 添加登录改为 n。
- 已实现。列表点击先按现有光标判断，点击其他行只移动光标，再点击该行执行 Enter 对应的动作。使用同一组悬浮和已选样式。底栏动作直按键或点击即执行，危险操作仍走确认页。
- 已实现。新建会话按 Profile 和客户端记住 Native/Magpie。同一进程记住已应用的选择，重新打开 Harbor 时读该环境最新保存会话的连接类型。Magpie 实例和模型仍在新建表单中选择。Connections 已移除 u，启动检查也不再读写旧首次运行标记。
- 已实现。应用 Magpie 模型时按 Profile 和客户端持久化实例与模型/路由组；取消创建或重开 Harbor 后仍恢复该组合。进入目录时定位到该项；若它已不可用，创建校验会明确提示重新选择。
- 已实现。Accounts 按完整的客户端环境标识缓存最近一次显示的结果。切回或刷新时保留额度，收到结果后更新。失败的单账号查询仍可在详情检查。过时响应和其他环境的响应不能覆盖当前结果。

macOS arm64 使用 Herdr 0.9.5、隔离 tmux 和合成 codex-auth 响应，在外层 160×45、100×30、80×24、60×24 验证左右切页、额度保留后更新、Accounts 与新建连接的两步点击、Settings 编辑、Help 和返回。可交互 mock 另外覆盖 Native/Magpie 记忆和模拟实例及模型选择。真实账号和远程实机此次未验。

## Accounts 额度（2026-11-18）

Accounts 先显示当前 Profile 的 Codex 保存账号，再从官方端点批量刷新 5 小时余量、7 天余量和重置卡。缺失或刷新失败的窗口显示 N/A，详情中显示账号级错误。列表的 ↻ 表示服务返回了可用卡。方向键选择，Enter 或点击打开详情。详情展示账号、套餐、可用卡数和到期时间。按 u 后用 y 确认，Harbor 为该账号选卡并兑换，随后 Harbor 自动重查。Claude Code 和 Antigravity 仍为占位入口。

macOS arm64 使用隔离 Herdr 0.9.5、Codex 0.169.0、codex-auth 0.4.0 和模拟额度服务，在 160×45、100×30、80×24、60×24 检查实际弹窗。验证详情值列与右边框对齐、卡片日期解析、取消、兑换备用账号的模拟卡、重查及单行失败。真实 ChatGPT 账号和其他平台尚未验证。

Sessions、Accounts、Profiles、Connections 和新建会话的选择列表共用光标、悬浮及已选样式。四种外层尺寸已在隔离 Herdr 实测 Sessions 和 Accounts 的鼠标悬浮与键盘移动。Accounts 另有组合状态回归测试，覆盖当前登录色的优先级和移出后的底色恢复。其余选择列表通过相关 Go 回归。

## 启动检测修正（2026-11-18）

main 移除首次启动的 Local/Magpie 二选一与确认页。依赖齐全直接进入工作区；缺依赖时仅显示 Dependency checks，r 重查成功后继续。不会创建 Session、启动或绑定 Magpie。每个 Session 的连接选择和 Connections 的显式初始化继续使用现有流程。官方 npm Codex 解析到同一安装的原生 payload，版本、启动和 Profile 账号管理复用解析；未知包装器仍拒绝。

Linux amd64 与 macOS arm64 隔离真实 Herdr 0.9.5 / Codex 0.169.0，160×45、100×30、80×24、60×24 已验证缺 Codex、Help、安装 npm payload 后刷新进入、Sessions、新建表单、Connections 与取消 Start gateway；没有创建会话或启动网关。窄屏 Herdr 顶栏隐藏 Harbor 提示，验证使用实际工作区及 popup。ANSI 经 Unicode 15 渲染检查；这是终端重渲染，非原生像素截图。全量隔离 Go 测试及 go vet 通过。本轮未重跑真实账号、模型回合或 Conversation 恢复；历史验收范围不扩展。

视觉结构的逐页对照与统一方案见 [ui-visual-review.md](ui-visual-review.md)。

## 底栏直按快捷键（2026-11-17 最新规则）

用户再次确认底栏是键位提示，不是可 Tab 选中的控件。已移除 `›…‹`，Tab 遍历仅包含输入、列表与导航，不包含保存、返回、确认等 footer 动作。Settings 的方向键/Tab 不会进入 Restore/Save/Cancel；新建表单只遍历五个字段，创建直接 `^S`。目录/连接选择的 Tab 仅切换搜索和列表。确认页直接 Enter 确认、Esc 取消，保留原有输入穿透保护；recovery setup 的 y/s/Esc 决策保留，Enter 取消。

已在四种外层尺寸（160×45、100×30、80×24、60×24）捕获 84 张新版本终端图并经 Unicode 15 渲染，核对实际 `_app` executable 哈希。Help 滚到底后第一次 Up 在四尺寸均移动。原生 Codex 门禁通过创建前取消无记录/无 tab、准备 hooks、正常退出与同一 Conversation/Native 连接精确恢复。macOS arm64 交叉构建通过，隔离 `version` 和代码签名检查通过；真实账号人工验收及跨机器网络、物理睡眠仍待验。

Help 表格与明暗规则沿用下节；本节取代历史记录中“Tab/方向键选择确认按钮”及“安全默认焦点”的描述。全量隔离回归（75.978 秒）及 `go vet` 通过；新增测试证明底栏没有焦点标记和 Tab 目标，直接快捷键仍执行原 service 操作。

## 快捷键与文档层级整改（2026-11-17）

用户指出前轮截图的底栏全部暗灰、动作/导航提示分成两套、分隔点过多，以及 Help 为亮白文字堆叠。本轮修复共享组件：Ctrl 键显示 `^S`/`^R`；可用键位亮白、说明暗灰；动作和导航提示共用一条自动换行流，不再以中点分隔或强制另起导航行。不可用项保留暗灰和文字状态；字段、列表与导航仍保留明确选中状态。

Settings、上下文 Help 与首次启动 Help 使用同一个分组 Key/Action 表格，左列明亮、右列暗灰，说明在单元格内换行，正文使用已有比例滚动条，返回快捷键固定底部。Details、Accounts 错误/说明、连接披露、目录预览与选择器说明共用标签明亮、值/段落暗灰的层级；不改变身份、确认和取消语义。

全量隔离 Go 回归通过（65.991 秒），`go vet ./...` 通过。新增检查覆盖键位/说明分别着色、Ctrl 简写、底栏合流与鼠标命中、窄屏表格宽度和滚动条。本轮截图替代上一轮相同页面的视觉证据；真实账号人工验收和现有环境覆盖仍未进行。

## 实现状态（2026-11-17 更新）

本文后面的表格是 `0934148` 的问题记录，不是完成清单。下表以 `ui/flow-audit` 分支代码为准；下列本轮实现已落地；整体验收仍受末行列出的真实账号和终端场景限制，尚未合入 main。

| 状态 | 内容 |
| --- | --- |
| 已实现 | Harbor 操作按钮移除，改为固定底部快捷键；状态消息不替换底栏；快捷键按组换行；正文、列表按底栏实际高度留出空间；空间不够时显示窗口太小。 |
| 已实现 | 新建 Ctrl+S、Settings Ctrl+S 保存/Ctrl+R 恢复；目录 Ctrl 操作可发现；绑定原环境 Ctrl+Y；不可用操作显示 unavailable（完整原因仍有待统一）。 |
| 已实现 | Profile 默认实例改独立列表，修正 Tab 焦点与 Enter 保存目标；新建名称 Shift+Tab；长文档可滚到最后一行；Settings 删除每字段两行空白。 |
| 已实现 | 新建名称提示改为灰色输入框占位文字，输入后消失；会话重命名、Profile 新建/重命名与旧筛选编辑复用相同输入框；Profiles emoji 仅保留顶层 tab，正文 Profile 字段与页面标题去除重复 emoji。 |
| 已实现 | 参考 omp 18.22.0：搜索框空闲灰框、聚焦淡紫框，⌕ 与真实文本输入光标，灰色 placeholder；底栏统一 ⎋ / ↵ / ⇥ 符号；长列表和文档右侧自动显示比例滚动条，短内容隐藏。 |
| 已实现 | Accounts、Profiles、Settings、Connections、客户端空结果、Start/Resume 审阅移除重复操作说明；空状态统一灰色且不加 bullet。账号限制/路径进 Details，危险后果与连接披露仍保留。搜索输入时隐藏不生效的 Sessions 全局动作提示。 |
| 已实现 | 子任务标题统一 Harbor 路径；Session/Magpie 确认直接按 Enter/Esc，recovery setup 直接 y/s/Esc；方向键和 PgUp/PgDown 滚正文；Settings 有独立 ? Help，非输入页面共享上下文 Help。 |
| 已实现 | 普通成功通知使用普通样式并到期清除，离开任务清除旧反馈；错误在 Details/Help 往返时保留、取消任务时清除；原连接缺失的明确选择披露保留到用户离开该任务。不可用动作仍显示实际原因。 |
| 已实现 | 确认取消统一回列表焦点；Accounts 调用 Profile 选择/取消回 Accounts，选择后重查当前环境；Settings 从调用页打开并返回；More 首项焦点及上下键；搜索先清空再离开输入；共享 footer 布局输出滚动上限，输入/缩放后 clamp。 |
| 已实现 | Profiles 使用现有字段/选中样式；Accounts 分开 Profile、登录状态、已存登录，明确空状态，路径与详细错误放 i Details；空列表 s 给出添加入口；Accounts/Profiles 的 ? 帮助可达。 |
| 已实现 | Review/Working 使用用户动作名；窄屏导航、目录去重保留；Session 无 attention 时两行，有警告时三行，窗口、滚动条和鼠标区域按实际行高计算。 |
| 已实现 | Profiles/Accounts 主层级、空账号、路径 Details 与窄屏导航共用已有组件；Settings Details/Help、恢复 evidence 复用文档壳并保存/clamp 滚动。Profile 鼠标选择不再被空 ID 的只读字段命中区遮住，清除旧动作焦点后 Enter 应用可见 Profile。 |
| 已实现 | 创建前在 popup 选择 Prepare/Skip/Cancel；取消不发布记录或 pane，保留草稿。当前产品入口的 service 工作在命令执行，Working 期间允许缩放且拒绝重复操作。颜色按终端能力降级，NO_COLOR/TERM=dumb 无颜色，AGENT_HARBOR_ASCII=1 使用等宽 ASCII chrome。 |
| 仅方案，未落地 | 早先八张 Profiles/Accounts/Rename/Resume 视觉示意；其中保留按钮的部分已被用户“去掉按钮”决定替代。 |
| 已实际验证 | 原生 Codex/Herdr 的创建、回合和精确恢复；支持 caller-only + Profile isolation 的本地 Magpie 候选通过完整 Profile A/B 并发、历史/SQLite 隔离及跨重启恢复。fixture 使用合成提供方与显式登出环境，不代表真实 ChatGPT 账号授权。 |
| 验收仍待闭合 | 真实账号登录/浏览器授权；外部 Magpie、模型选择、断线重连与终端异常等本轮结果见紧接的续完记录。未验证项不能计为整个 UI 完工；上游候选不代表已接受或发布。 |

当前实现的测试与截图说明见 [视觉报告的实现记录](ui-visual-review.md)。以下保留原始观察，避免把旧问题记录误当作新版本表现。

## 续完实现与验收（2026-11-17）

从 `2752014` 继续修改，未改写或合入 main。创建先解析绑定 Profile，再在其客户端锁内检查 recovery setup；Prepare 只配置该环境，Skip 只对本次首次启动生效，后续恢复仍执行身份检查。取消回草稿，无 Harbor 记录、Herdr tab/pane。CLI 原行式决策仍保留给 CLI，popup 不再退出交给它。

当前产品入口的 Profile 写入/默认值/选择、客户端解析、目录验证和辅助功能确认均通过命令返回带 ID 的结果；UI 不接收重复完成消息，不用旧 model 快照覆盖缩放。真实目录锁等待时 Working 页面仍可缩放，重复动作不执行。旧逐步创建器的兼容代码不是当前产品入口，本轮没有把它当作当前异步行为的证据。

恢复确认保留一次明确 Resume，不增加重复接受步骤；主页面披露当前登录/其他写入者未验证和 routing group 可能变化，Details 展开原始证据。失败保持 Resume 焦点，同页重试使用原 Profile/Conversation/连接。共享空 ID hit 修复来自实际 A/B 门禁，避免鼠标看似选中另一 Profile、Enter 却继续使用旧环境。

构建与验证均在 cnb 独立 checkout、HOME/XDG/Codex、tmux socket、端口和进程进行。最终全量 `GOWORK=off go test ./...` 通过（68.133 秒）。Magpie 从文档固定上游提交应用 caller-only 与 Profile isolation 两个本地补丁构建，对应 appdir/provider/gateway 的 caller-only 回归通过；相同版本字符串不能替代能力检查。完整 A/B fixture 通过真实原生客户端、合成提供方回合、历史/SQLite 隔离，以及选择另一 Profile 时和工作区/网关重启后的精确恢复。

本节后续记录最终四尺寸、色彩和终端证据；未完成的验收保持明确列出。历史截图与测试耗时不覆盖最终源码。

## omp 参考控件与全页减噪（2026-11-17）

本轮按用户提供的实际截图调整所有 Harbor 共享控件；参考本机安装的 omp 18.22.0 对应源码提交 `3e8cff3b7ce19a805c11a26a6dd1703066435851` 的 [ScrollView](https://github.com/can1357/oh-my-pi/blob/v18.22.0/packages/tui/src/components/scroll-view.ts)、[viewport](https://github.com/can1357/oh-my-pi/blob/v18.22.0/packages/tui/src/components/scroll-viewport.ts)、[按键格式化](https://github.com/can1357/oh-my-pi/blob/v18.22.0/packages/tui/src/key-hint-format.ts) 和 Settings selector。未引入 TypeScript 依赖；在既有 Go 组件内实现等价的显示规则，保留 Harbor 调色板。

搜索框共用 Bubbles 文本输入渲染，聚焦时光标落在实际编辑位置，包括空 placeholder 首字符；未聚焦不显示光标。按键显示符号与实际 dispatch 分开，Esc 仍保持清空、离开输入、返回的层级。自动滚动条为单列灰色轨道/现有 brand 色滑块；比例由实际总行数、可见行数与偏移计算，末尾可到达，独立于固定底栏。Profile 列表按实际底栏留出空间；小窗口 tab 保留全部导航目标，展开当前或聚焦项文字。

Accounts 总览只显示 Profile、登录状态、已存账号与一条空状态；技术限制、错误详情移入 Details。Profile emoji 仅位于顶层 tab。Settings 删除默认常驻说明；客户端无结果不再因 Enter 添加第二条说明；Start/Resume 删除复述标题的句子，Stop/Remove 等操作后果及跨提供方披露仍保留。

验证：最终 cnb 隔离全量 `GOWORK=off go test ./...` 通过（60.732 秒）；Profile 可见行数/输入态底栏调整的相关回归通过（8.025 秒）。真实 Herdr 0.9.5 / Codex 0.169.0 在外层 160×45、100×30、80×24、60×24 验证搜索空闲/聚焦/输入/清空、Accounts/Details、Settings、19 个 Profile 的滚动列表、客户端无结果、Connections、帮助长文档与缩放。单独进入 Start 审阅确认无重复正文，未执行启动、真实登录或模型调用。

本次 fixture 的 Herdr、tmux 和工作区进程已清理。证据保留在本地忽略目录 `ui-omp-20261117`，包含实际带色 ANSI、按键事件和仓库 Unicode 15 renderer 再渲染 PNG；不是设计稿或原生像素截图。前面的实现状态表以本节为最新视觉规则；以下续改记录是上一轮的验证历史。

## 续改实现记录（2026-11-17）

在 `ui/flow-audit` 保留前序未提交修改继续实现，未同步、改写或合入 main。代码集中在 `app_feedback.go` 的页面边界处理、`app_ui.go` 的共享滚动上限和底栏，以及 Accounts、Profiles、More、搜索等输入处理。新增 `app_flow_continuation_test.go` 覆盖取消后第一次 Enter、调用页返回、越界滚动、More 和搜索分层；原帮助测试改为有效滚动位置，避免要求恢复越界 offset。

运行使用 cnb 独立源码目录、HOME/XDG/Codex、tmux socket、项目和 Herdr，未登录账号或发模型请求。客户端 Codex 0.169.0，Herdr 0.9.5 本地候选。账号工具缺失的 unavailable 状态和空账号反馈均实际查看。四种外层尺寸为 160×45、100×30、80×24、60×24；以 Herdr 内部弹窗空间为准，80 列仍保留侧栏，60 列侧栏折叠。真实按键包括 Profile 创建/选择、Accounts 调用返回、Settings 取消返回、i Details、? 帮助、s 空账号结果、默认实例取消、客户端 unmatched 搜索的两层 Esc、文档上下滚动，以及 More 上下选择重命名、移除确认取消后第一次 Enter 打开 Start 审阅。没有确认启动该合成会话。

最终共享布局版本的隔离 `GOWORK=off go test ./...` 通过（88.493 秒）；最后两处 Profile 标记/子页图标和客户端空结果不可用提示调整后，相关回归再次通过（0.321 / 0.337 秒），并重建运行检查。真实长帮助在 100/80/60 列到末尾后第一次 Up 均立即移动；160 列该帮助可完整显示，无需滚动。fixture 进程已通过本次隔离 stop 清理。

带色 ANSI 和按键事件保留在本地忽略目录的 `ui-flow-continuation-20261117` 证据包；PNG 是仓库 Unicode 15 renderer 对终端捕获的再渲染，不是设计图或原生像素截图。renderer 新增 80 列识别和 `--rows`，防止 60×24 捕获按旧 60×20 高度裁掉底部。

当时未完成（现状以上表和续完记录为准）：recovery setup 行式交接及取消后的记录语义；所有同步 service 调用异步化；Magpie 确认与 Session 确认的导航全面统一；Settings 的独立 ? 帮助；ASCII fallback/终端颜色能力；完整真实账号、模型调用和精确恢复验收。恢复/停止的真实操作未执行，取消焦点由共享确认路径、状态测试和实际移除取消路径验证，不能当作真实恢复成功。

## 原始走查结论

本次结论：优先修焦点和返回路径，再统一快捷键、表单和确认页，最后压缩布局。上一轮只有合成渲染和模型测试，不能算完整实机验收；以下是补做的 cnb/tmux 实际结果。

## 实际环境和方法

- Harbor 基线 `0934148`，分支 `ui/flow-audit`；没有合入另一个会话的 main 修改。
- cnb Linux，独立 tmux socket、HOME/XDG/Codex/Profile、项目、Herdr 和 Magpie；标准发现端口由本次 fixture 独占，未连接已有用户服务。
- Herdr 0.9.5 本地恢复候选、原生 Codex 0.169.0、codex-auth 0.4.0。Magpie 最初使用旧 0.1.3528-harbor-dev，Manage 被 Profile 能力检查拒绝；只替换本次 fixture 的 Magpie 为已有 Profile isolation 候选后，实际进入上游管理页。相同版本字符串不能证明候选能力相同。
- 真实按键通过 tmux 发送；鼠标用 SGR 事件送入真实 Herdr。每步保存 `capture-pane` 文本和带色 ANSI，步骤号可对应证据。不是 fake service，也不是直接调用 UI Model。
- 实走外层终端 160×45、100×30、80×24、60×24。外层 100 列时弹窗内部只有约 60 列；80 列时侧栏仍在，内部更窄；60 列时 Herdr 隐藏侧栏，内部反而变宽。原先按整个终端宽度渲染，漏掉了这层真实约束。

## 优先修的交互问题

| 优先级 | 实际操作与证据步骤 | 实际结果 | 修法 |
| --- | --- | --- | --- |
| P1 | Profile 默认实例：鼠标选 managed（122），再进入，Tab 走到实例并 Enter（123–125） | 鼠标已保存 managed；再次键盘操作却保存 shared。Tab 到实例没有可见焦点，Enter 使用另一个方向键 cursor。 | 统一焦点、选中值和 mouse/keyboard activation；保存前显示具体 Profile 与实例。 |
| P1 | 恢复确认 → Details → Esc → Esc 回列表 → Enter（170–175） | 第一次 Enter 完全无反应；第二次才进入恢复确认。停止确认取消后也出现一次（157–161）。 | 退出子页时清掉遗留的 review focus，恢复到列表或原按钮。 |
| P1 | 多个 Profile，在外层 80×24 打开 Magpie default，再 PgDown（128–130） | 候选实例都在屏幕外，PgDown 无效。60×24 也复现（131）。 | 默认实例做独立 picker；按真实弹窗尺寸分配可滚动内容，固定操作区。 |
| P2 | Accounts → Choose Profile → 创建/选择 Audit A（51–58） | 选择结束跳到 Sessions，用户还得再按 a 回 Accounts。Settings 从 Accounts 打开后 Esc 也回 Sessions（63–65、94）。 | 保存调用页和局部状态，任务完成/取消回调用页；明确区分顶层导航与子任务。 |
| P2 | 新建名称输入 Shift+Tab（29–30），对比 Rename 输入 Shift+Tab（48–49） | 前者向前跳到 Apply，后者正确去 Cancel。同一个输入操作，反向 Tab 规则不同。 | 统一输入→Apply→Cancel 的双向循环，输入焦点也进入同一套 focus model。 |
| P2 | More 菜单 Down（44–46） | 没反应；Tab 首先跳到顶部 Sessions 标签。菜单无初始焦点，夹着不可见 list 焦点。 | 初始焦点放首个动作；上下键选菜单，Esc 回 More 按钮。 |
| P2 | 客户端搜索 unmatched → Esc → Enter（22–26），对比模型搜索（208–211） | 客户端 Esc 只离开输入、保留 unmatched；空列表仍有 Select，Enter 无反馈。模型/Settings 搜索第一次 Esc 会清空并保留输入焦点。 | 统一 Esc 分层；空结果显示原因，禁用 Select 并提供清空入口。 |
| P2 | Accounts 在 80×24 连续 Down 80 次，再 Up 一次（227–229） | 两帧完全相同。滚动状态超出正文末尾，反向滚动需要消耗积累的空步。 | 更新时就 clamp offset，resize 后也重算。 |
| P2 | 新建 → Create → recovery setup → 取消（36–43） | 离开弹窗、先创建 tab/record，再切换为 yes/skip/Enter 的行式提示；Esc/方向键变成输入字符。取消后留下 Unknown 会话和错误终端，列表又提供 Start session。 | 创建前说明交接与取消结果；setup 使用明确一致的取消约定，失败记录区分“未启动”与未知运行状态。 |
| P2 | 退出 Magpie 管理后进入 New（190–195） | 旧的 Magpie action completed 出现在新建表单，顶掉正常按键提示，还附带 Details。 | 按页面/动作管理通知，成功消息及时消失，不跨任务污染表单。 |

## 快捷键和焦点一致性

以下是实机按过的行为，不是从帮助文本抄出的设计。

| 页面 | ↑↓ / Tab | Enter / Esc | 帮助与问题 |
| --- | --- | --- | --- |
| 首次启动 | ↑↓ 选连接，Tab 走按钮 | Enter review/confirm；Esc 回上级 | footer 却写 ↑↓ scroll（2–5），操作语义不符。 |
| Sessions | ↑↓ 选会话；Tab 穿过导航、按钮、搜索 | Enter 打开/恢复；搜索 Esc 分层退出 | `?` 可用。`p` 能开 Profiles，但帮助漏掉 p；工作区快捷键另由 Herdr prefix 管。 |
| More | ↑↓ 不选动作；Tab 先去导航 | 快捷字母可执行；Esc 返回 | 不符合可见的垂直菜单形状。 |
| 项目选择 | ↑↓ 选目录，Tab 走控件；鼠标选取/滚轮已送入 | Enter 使用，Esc 返回表单 | 三排按钮没有展示各自 Ctrl 快捷键（234–236）；只能看代码才知道 Browse/Recursive/Known/Retry 的组合键。 |
| 客户端选择 | Tab 当作下一项，而非像目录页一样走控件 | Enter 选行；搜索 Esc 不清空 | Search/Select/Cancel 有可点击按钮，但键盘 focus 模型与其他 picker 不同。 |
| 新建名称 / Rename | Shift+Tab 方向不同 | 都用 Enter Apply，但按钮分别靠上、靠底 | 同一个编辑任务用了不同页面壳和焦点规则。 |
| 实例/模型选择 | 上下选，Tab 控件，PgUp/PgDown 滚动 | 搜索 Esc 先清空，再退出输入 | 空模型列表不解释为什么 Acknowledge & apply 不可用（199–200、209）。 |
| 会话 Stop/Resume/Remove 确认 | ↑↓ 在动作间移动 | Esc 取消；Resume 默认聚焦主动作，Stop/Remove 默认取消 | 这个默认焦点区别有理由，应保留；取消后的焦点残留必须修。 |
| Magpie 操作确认 | ↑↓ 滚正文，Tab 才移动按钮 | 默认 Cancel，再 Confirm；Esc 返回 | 与会话确认外观近似，但上下键含义、按钮顺序和位置不同（103–104 对比157–158）。 |
| Accounts | ↑↓ 滚正文，Tab 操作 | s 选择、o 退出登录状态；Esc 返回 | `?` 无响应（52）。无已存账号时 s 仍执行，结果只有 signed-out，缺少“没有可选登录”的说明（59–60）。 |
| Profiles | ↑↓ 选行，Tab 导航/按钮 | Enter 选择；d 进入默认实例 | 默认实例的 Tab 与 Enter 脱节；选中 Profile、当前 Profile、焦点三个状态容易混淆。 |
| Settings | ↑↓/Tab 控件；编辑时输入接管 | Enter 仅接受字段，另需 Save；Esc 取消 | `?` 无响应（66），i 才是 Details。搜索 Esc 先清空，这点比客户端 picker 更一致。 |

工作区快捷键实际验证：在 Settings 把 Harbor `prefix+a` 改为 `prefix+t`，先尝试切页被未保存保护挡住（91），保存后 Herdr 标签改为 `^B t`（93）；关闭弹窗，旧 `Ctrl+B a` 不再打开（95–97），新 `Ctrl+B t` 成功打开（98–99）。Settings 的字段接受、整页保存和导航防丢稿机制有效，不应在改版时丢掉。

建议统一交互约定：Tab/Shift+Tab 总是遍历控件；列表 ↑↓ 选行；文档 ↑↓ 滚动；所有确认页 ↑↓ 选动作，正文使用 PgUp/PgDown；Esc 依次清空搜索、离开输入、退一层；`?` 在非文本输入时始终打开本页帮助。Ctrl+C 保留退出，Ctrl+Z/suspend 另做生命周期验证。

## UI 不一致和视觉问题

1. **表单壳不统一。** 新建名称的 Apply/Cancel 在正文下，Rename/Profile 编辑在底部，Settings 又有 Accept field 和整页 Save。统一固定操作区，清楚区分字段草稿和持久保存。
2. **确认页不统一。** 会话确认按钮垂直靠上，Magpie 确认按钮水平贴底；主动作和 Cancel 顺序也不同。保留按风险决定的默认焦点，统一位置和按键语义。
3. **选中与聚焦混用。** Profile 默认实例是最严重实例；选行标记、按钮焦点和 active Profile 不是同一状态。每页必须明确哪一个是 Enter 的目标，且切页后可见。
4. **页面标题不统一。** `HARBOR`、`Harbor`、有/无锚点图标、`New session`/`Choose client`/`Review query-resume` 并列。`query-resume` 是内部动作名，不该当用户标题。Profile 页缺少与其他主页面一致的图标/上下文。
5. **搜索和提示不统一。** 客户端空搜索没有 no-results 文案；模型搜索亦缺解释；目录 Ctrl 操作不可发现；帮助入口分散在 ?、i、!、Details。成功通知跨页变成带 Details 的异常式呈现。
6. **真实弹窗空间浪费。** 目录页只有一个项目，却同时显示目录行、完整路径、再一次完整路径（234）。搜索框占三行，项目辅助按钮占两排以上；会话每条固定三行，即使第三行为空。80×24 外层下这种固定开销比第一轮全屏渲染更严重。
7. **噪声来自重复字段和说明，不是多层边框。** Harbor 内层只有搜索框边框，但真实环境还套了一层 Herdr popup。应压缩搜索框和重复说明，不要再加卡片边框。上游 Magpie 的长 footer 在弹窗内被裁切（185、187–189）；需要明确上游界面边界，不能假称全由 Harbor 控制。
8. **窄屏丢内容不是单纯变丑。** Profile 默认候选项不可见是功能阻断；长 Profile、project、model 文本被截，很多页没有直接可发现的查看全文入口。60 列侧栏折叠后重新排版也应纳入截图基线。

## 已实走和仍未覆盖

实际走过：首次启动选择/review/cancel；Sessions 空/运行/结束列表、搜索、More、Details、Rename、Stop/Remove 取消；新建目录/客户端/名称/Native-Magpie 切换、实例/模型空结果和非空选择/apply/cancel；Profile 创建/选择/default/大量数据；Accounts signed-out/选择已存登录的空结果/sign-out result；Settings 搜索、字段编辑、未保存导航保护、保存、快捷键重开；Magpie start、进入上游六个页面、q 返回；原生 Codex hook review、真实首轮、退出、同一 Conversation 恢复。

恢复成功的实机证据是 169–177：保存 reference 的确认、Details、取消和重进、Resume 后原来 `AH_LOCAL_FIRST` / `HELLO_FROM_ISOLATED_MOCK` 对话重新显示。这个过程用本地合成 provider，没有真实账号或用户对话。

仍未做：真实账号 Add login/浏览器授权、真实外部 Magpie bind 后的完整旅程、Magpie 连接下真实模型回合和恢复、连接中断/重连、tmux 嵌套/SSH 异常、Ctrl+Z/suspend/panic 清理、实际字体/主题的截图对比。没有把这些标成通过。带色 ANSI 能保留终端样式，但不是屏幕像素截图，也不能单凭它宣称颜色对比度或字体效果验收通过。

前一轮通过的全部 Go 测试只证明旧回归集通过，不证明这些新发现不存在。原始走查阶段没有修改产品 UI，也没有动 main；后续实现见顶部状态表。实机证据和探索脚本保留在本地忽略目录，下面附原来的静态检查记录供对照。

---

# UI flow audit — 2026-11-17

Baseline: `0934148`; isolated branch `ui/flow-audit`. This is an audit of the baseline, before UI fixes or the concurrent main bug fixes.

## Findings

| Priority | Flow / reproduction | Observed problem | Proposed change |
| --- | --- | --- | --- |
| P1 | Profiles → Magpie default → Tab to an instance → Enter | The focused `profile-instance:<id>` is not dispatched by the keyboard handler. Enter saves `profileDefaultCursor` instead. A synthetic reproduction focused `other` but saved the empty shared default and reported success. Mouse and keyboard can save different targets. | Unify keyboard and mouse activation; make focus and selected value explicit. |
| P1 | 30 Profiles → Magpie default at 60×24 | The Profile list and ordinary actions consume the viewport; all default-instance choices fall below the bottom. The page has no document scrolling/reveal mechanism for them. At 80×24 the longer default page can also exceed the viewport. | Open a dedicated instance picker, reserving its action row before allocating list height. |
| P2 | Accounts → repeatedly Down past the end → Up | Rendering clamps the offset but state does not: an offset of 500 becomes 499, leaving the displayed content unchanged. Similar unbounded offsets exist in onboarding, connection subdocuments and settings details. | Clamp stored offsets to the rendered content budget on every scroll/resize. |
| P2 | Sessions → More… → ↑/↓ | The menu shows a vertical action list but ignores arrows; only Tab or direct shortcuts work. `sessionsFocusIDs` also includes an invisible list target on this page. | Use a dedicated menu focus list and support arrows; restore focus to More when returning. |
| P2 | New session → client / instance / model selector → search with no results | Client and instance pickers leave Select enabled without a matching row, and show no explicit no-results explanation. The model picker disables Apply but does not render its reason in the body. | Show an empty-state message and a visible disabled reason; offer clear search/back. |
| P2 | NO_COLOR: top navigation and unavailable actions | The active tab is encoded only by background color; disabled buttons lose their visual distinction and their reasons are generally not shown next to the button. | Add an active-tab text marker and explicit unavailable text/reason. |
| P2 | Shrink to 40×10; many Profiles | No truthful minimum-size state. Profile Back can be clipped; content and actions continue to be silently truncated. | Define the minimum size from essential controls and display a resize message below it. |
| P2 | Profiles create/rename/select/default; client/model selection | Several service calls execute synchronously in key handlers, and the model selector calls `AuxiliaryAcknowledged` while rendering. Disk/locking latency can freeze input or redraw. | Move effects into commands with busy/error state and stale-result protection. This is a code-path risk, not a measured production stall. |
| P3 | Sessions / onboarding / directory picker / Connections | Too much fixed chrome and repeated explanatory text; important data and actions get less space than repeated hints. Exact counts below. | Reduce search to one line when inactive, collapse secondary actions, put extended explanations in Details. |
| P3 | Help, details, review and terminal compatibility | Sessions help omits `p Profiles` and the quit key; first-run footer says arrows scroll although they select choices. Detail pages foreground internal evidence labels. Page rendering always emits raw truecolor escapes when NO_COLOR is absent; no ASCII rendering option was found. | Make hints page-specific; show task information first and evidence on demand; respect detected color capability and provide ASCII fallback. |

Code entry points: `bridge/app_profiles.go` (default activation and layout), `bridge/app_accounts_ui.go` (scroll), `bridge/app_sessions_ui.go` (More and list shell), `bridge/app_new_ui.go` and `bridge/app_selector.go` (empty selectors and effects), `bridge/app_ui.go` / `bridge/app_style.go` (tabs, disabled buttons, painting), `bridge/app_secondary_ui.go` (first-run footer), `bridge/app_view.go` (help/details).

## Density and responsive behavior

- Border nesting depth is **one**, around search only. There is no excessive nested-panel problem. Replace the three-row search box with a one-row search field; do not add more panel borders.
- At 80×24, Sessions spends **6 rows on header/navigation/new/refresh/search and 3 on actions/hints: 9/24, or 37.5%** of height before displaying session data. Each session takes three rows even when its attention line is empty. That leaves five visible sessions.
- At 60×24 navigation wraps to two rows, leaving four session cards. New/Refresh and selection actions occupy another two rows. Two bottom hint lines repeat Enter/search/help; keep one contextual hint row.
- At 100 columns the right preview repeats the selected name and client/connection information already in the list. At 160 columns the same two-column arrangement simply gets wider. Prefer a short primary row with project/connection metadata and show evidence only in Details.
- At 60×24 onboarding uses six vertically stacked action rows plus one hint row; Previous/Next duplicate the arrow-key operation. Remove these two buttons and retain clear arrow hints.
- The directory picker has five rows before its status and three button rows before its results. With a single known directory the full path can appear twice, followed by a preview. Keep Use/Cancel visible; fold Browse/Recursive/Known/Retry into secondary controls and show the full selected path once.
- Connections repeats instance name/status in the row and selected-instance section, then adds a separate lifecycle block and a long repeated action hint. At 60×24 the bottom help is below the viewport. Keep ownership visible but shorten repeated explanations.
- Every session status has the same `●` prefix, which does not distinguish states. The useful state signal is its text; color reinforces it. Selection uses both `›` and a background; these serve monochrome access and need not be removed.

Current layout and suggested density direction:

```text
wide (>=90 columns)                 narrow (60 columns)
Harbor / Profile                   Harbor / Profile
[Sessions] Connections ...          [Sessions] ... (compact navigation)
New  Refresh  Search: ...           New  Refresh  Search: ...
> Name / state | Project            > Name / state
  project      | Connection          project / connection
  connection   | task summary      ...one pane; i opens full details
...            |                   ...
Open  Details  More                Open  Details  More
contextual keys / notice           contextual keys / notice
```

The current Sessions layout already switches to one pane below 90 columns; preserve that useful behavior. Standard 80×24 and 60-column layouts should keep the selected item and essential actions visible. The hard minimum is currently undefined and needs to be established while fixing the page budgets.

## Verification scope

The audit harness generated plain rendered frames for 25 states (150 frames) at six sizes: 160×45, 100×30, 80×24, 60×24, 60×20 and 40×10. Synthetic fixtures contain Unicode/CJK names and no credentials or real conversations. States cover onboarding, list/More, details/help/error, confirmation/evidence, project picker, new-session form/client/name/connection/instance/catalog, Connections/bind, Accounts/busy/result, and Profiles/default/create.

Model-event probes reproduced the wrong default target and Accounts overscroll. The complete isolated `GOWORK=off go test ./...` run passed (86.726s); a focused UI run also passed (53.353s). These are existing regressions tests, not assertions that the audit findings are fixed. A real PTY smoke using the synthetic model exercised an 80-to-60-column resize followed by `q` and Ctrl+C separately: both exited successfully, restored termios, left the alternate screen and showed the cursor. The harness answered terminal background/cursor queries before sending user keys; earlier attempts without that handshake were invalid and are not product failures. Frames and exploratory test code stay in local ignored audit material, not product code.

This does not establish real login, live upstream recovery, browser handoff, network-disconnect timing, mouse behavior inside actual Herdr/tmux, suspend/resume, or panic cleanup. Those require separate isolated real-runtime checks. Color contrast and emoji alignment in an actual terminal were not visually measured; plain frame checks cannot establish them.
