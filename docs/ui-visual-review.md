# Harbor 视觉一致性检查

## 左右箭头组件（2026-12-08）

宽屏 Extensions 的 `Env` 与 `Project` 共用单值步进器。按各自最长候选预留显示宽度，切换环境或项目时四个箭头都留在原列。ASCII 模式显示 `< text >`，窄屏保留紧凑的一行。 用 `dev-run.sh --demo` 在 120 列的 tmux 终端注入鼠标点击，Env 两个箭头始终位于第 7、28 列，Project 位于第 41、55 列。连续点击原坐标仍按对应方向切换。

## 首次打开工作区

欢迎页、恢复向导、回执和接管确认复用共享列布局、控件、步骤条、滚动区和固定底栏。90 列起分栏。窄窗中项目路径、后续步骤、仓库 URI 和完整快照 ID 可滚动查看。默认保留目标机已有项目文件，覆盖选项需再次确认。

Step 2 的青色光标可浏览其他快照，紫色已选快照在短 ID 后保留勾选标记。两种状态重合时用紫色，鼠标悬停叠加灰底。窄窗将恢复摘要折到操作区下方。未保存编辑的确认弹窗居中，底层和顶栏控件一同变暗，点击仅作用于弹窗的两个按钮。Accounts 用紫色、蓝色和橙色标记 Codex、Antigravity 和 Claude Code 的当前账号状态。

Go 渲染验证覆盖 `160×45`、`100×30`、`80×24`、`60×24` 和 `45×15`，包含彩色、`NO_COLOR`、ASCII 及组合模式。共享弹窗另验证 `25×12` 时按钮换行和热区对位。macOS arm64 的隔离 Herdr/tmux 验收捕获了 Step 1 和 New session 的脱敏 ANSI 帧，原生终端像素与 Step 2 真实仓库画面待验收。 [向导渲染测试](../bridge/app_first_run_test.go) · [弹窗渲染测试](../bridge/app_ui_modal_test.go)

## Sessions 会话内容搜索

宽、窄窗的纯内容命中行均在名称后有空间时显示 `· content`。原分栏断点沿用，双栏在终端分割线前显示一行片段，单栏使用已有底部提示行并保留告警优先级。片段正文使用 Harbor 前景色，连续的命中字符共用一个高亮段。混合查询优先摘出依赖正文命中的词。ASCII 前缀为 `/`。

macOS arm64 隔离 Herdr/tmux 检查了外层四个尺寸的彩色和无色 ASCII 帧。18 帧脱敏 ANSI 已用 Unicode 15 重渲染，复看了宽窗标记、预览分割线、窄窗底部片段及 Archived。Linux、远端和原生终端字体像素待验。

抽审修复后重新捕获 `160×45` 双栏和 `80×24` 单栏的彩色脱敏 ANSI，并各导出一张 Unicode 15 重渲染 PNG。两种布局均显示 `· content`，CJK 正文词连续高亮，片段分别落在分割线前和底部提示行。

滚轮修复后复查了四种外层尺寸的实际弹窗帧。滚轮移动列表时，搜索框保留焦点和原查询，随后键入的标点在搜索框中显示。

本轮隔离 Herdr/tmux 在外层 `160×45`、`100×30`、`80×24`、`60×24` 的滚动前后 ANSI 抓帧中，指针所在行均显示 `selBg`。12 帧脱敏 ANSI 已用 Unicode 15 重渲染，复看了四种尺寸的滚动帧。Sessions 用同一组行矩形绘制高亮和发布鼠标命中区。滚动到顶且指针仍命中同一行时，Go 回归验证复用原画面。物理鼠标和原生终端像素待复测。

## `Extensions › 5 Rules & Agents`（2026-12-04）

macOS arm64 隔离 Herdr/tmux 的外层 `160×45` 使用内层 `105×33` 双栏。在外层 `100×30`、`80×24` 和 `60×24` 分别以 `57×21`、`41×16` 和 `46×15` 显示单栏列表和 `Enter` 详情。创建表单显示目标路径，底栏沿用 Extensions 的快捷键样式。

彩色和无色 ASCII 共重渲染 18 帧 Unicode 15 ANSI 捕获，包含 Rules 预览、详情、创建表单及 Hooks 和 MCP 相邻页面。原生终端像素、Linux 和远端显示待验收。

## `Extensions › 3 MCP Servers` 预设（2026-12-05）

宽窗使用共享双栏显示预设列表和说明，窄窗使用单列。确认页用共享步进器切换 Chrome 模式，固定底栏保留添加和返回操作。macOS arm64 的隔离 Herdr/tmux 在外层 `160×45`、`100×30`、`80×24` 和 `60×24` 捕获了彩色和无色 ASCII 帧，并按 Unicode 15 重渲染。检查覆盖预设选择、确认和相邻分类。Linux 和远端待验。

## 合并 main 后的 Accounts 与 Connections（2026-12-04）

账号详情在宽窗保留共享进度条，窄窗显示余量数字或单条 Usage 状态。刷新中的旧额度在列表和详情使用相同的弱化色，窄窗长邮箱可单独占一行，勾号仍与邮箱同行。Antigravity 分组和详情的导入入口沿用快捷栏。

托管实例的 WebSocket 状态使用 `controlRow`，固定底栏将管理入口排在 `v Codex WebSocket` 前。内宽不足 50 列时，管理标签缩为 `Manage`。macOS arm64 隔离 Herdr/tmux 在外层 `160×45`、`100×30`、`80×24`、`60×24` 复测了账号和连接布局，并检查了运行中的 `On next start` 与重启后的 `On`。原生终端像素与远端显示待验收。

彩色及无色 ASCII 的脱敏 ANSI 共重渲染 25 帧（Unicode 15）。目视抽查了宽窗额度条、窄窗长邮箱与旧额度、401 详情和托管实例的窄窗状态行。临时捕获与重渲染文件已清理。

## CNB 实机渲染整改（2026-12-04）

回滚后果与恢复候选证据优先占用窄窗正文，移除影响贴近确认键，Hook 校验贴近 Events。Sessions 窄屏树只展开选中行的次级信息。Unicode 15 重渲中，救生圈字形只占一格，原始捕获为它留了两格。去掉字形后，`RECOVERY` 的右框由第 144 列回到第 145 列，与相邻行一致（列号从 0 起算）。Extensions 窄屏按 `/` 展开搜索，空列表使用单栏。Models 在供应商分组内显示模型变体，Remote 失败时在底栏提供处理键与日志入口，CLI clients 仅在有进度数据时显示百分比。

CNB 定向复看覆盖 Snapshots & backup、恢复与移除、Sessions、Extensions、Connections、New session / Options、CLI clients、Settings、Accounts 和 Profiles。滚动区域复看 ASCII 滚动条，确认页复看无色模式下的后果文案。

## 全仓共享组件底座（Bubbles + Glyph）与旧页面视觉合流（2026-12-03）

这段记录对应 2026-12-03 的实现。当时使用 `Bubbles v1.0.0`，当前版本以 [`bridge/go.mod`](../bridge/go.mod) 为准。

围绕当时的 Bubbles（`textinput`、`viewport`、`progress`）、按需引入适配的 `Glyph` `multi-select`（`bdf0c6214d80`，MIT）与 Harbor 成熟页样板，沉淀出五套正交共享组件（`app_ui_progress.go`、`app_ui_columns.go`、`app_ui_multiselect.go`、`app_ui_inline_bar.go`、`app_ui_list.go`）并将 `secondaryDocument` 迁入统一视口底栏，分两波次完成全仓页面视觉收敛，彻底消灭业务页面中遗留的旧式 `p.field`（`› ` + 整行 `selBg` 底色 + 6 格装饰 emoji 槽位，现存调用 **0 处**）：

- **双栏、列表与滚动条呼吸间距统一**：`New session`、Codex/AGY `Options`、`CLI clients`、`Remote`（列表及 Step 1/2）与 `Extensions` 统一使用 `app_ui_columns.go` 绘制 `>= 90` 列左右分栏、通底 `│` 竖线（ASCII `|`）、`▸ Title`（`brand` 青绿粗体）活动栏头与非活动栏降暗；`< 90` 列（外层 `100×30 → 57×21`、`80×24 → 41×16`、`60×24 → 46×15`）自动折叠为紧凑单列。所有可滚动列表、右栏预览与只读文档在 `< 90` 列溢出出现右侧比例 `scrollRail`（`█`/`│`，当时的 ASCII 为 `#`/`|`）时均强制预留 **1 格右侧安全呼吸留白**，且鼠标点击热区严格止于空白列之前。
- **多选、档位条与只读确认壳统一**：`Remote › Step 2`（`AI CLIs` / `More CLIs`）与 `Extensions › Hooks › Add Workspace Event Hook`（`Events` 勾选框）共用 Glyph 适配的 `uiMultiSelect`，去掉嵌套外框与重复下划线头，统一呈现 `> [✓] Label`（ASCII `> [x]`、`Installed` 标 `✓`、只读标 `·`）并将已选计数合入 `groupBand`。`New session` 模型推理/变体条与 `Extensions` 插件市场筛选条共用 `uiInlineChoiceBar`（`◀ [active] · other ▶`）。会话恢复/停止移除确认页（`app_review_ui.go`）、运行中重配确认、`Magpie gateways` 摘要、`Profiles`、冲突恢复下半部及远端移除确认页统一采用无装饰 emoji 的左对齐只读键值对 `uiReadOnlyKV` + 自适应 `groupBand`（`< 16` 行矮窗自动省去横条保底栏完整可见）+ 固定两行快捷键底栏。`CLI clients` 更新页与 `Accounts` 详情 5h/7d 额度条统一复用 `uiProgressBar` / `renderProgressBar`。

已在 macOS arm64 完成各共享组件与业务页面的多尺寸 × 彩色/`NO_COLOR=1`/`AGENT_HARBOR_ASCII=1` Go 帧回归测试，并通过基于 `popup_harness.py` 的 10 套隔离真实 `Herdr 0.9.5` / `tmux` 外层四尺寸（`160×45`、`100×30`、`80×24`、`60×24`）实机弹窗门禁（属真实终端 PTY 脱敏 ANSI 核验，非原生终端字体像素截图）。`render_terminal.cjs` Unicode 15 PNG 批量重渲染归档、Linux amd64 / 远端 SSH 弹窗视觉复核与原生终端像素截图待补。

本次修复在同样四个外层尺寸复测，并用 Unicode 15 重渲染本次脱敏 ANSI。New session 从 `160×45` 缩到 `80×24` 时，Model 抽屉随搜索框切到单栏。Accounts 登出后仍显示两条保存记录，当前状态标记落在 `Not signed in`。Sessions 搜索中的 `>`、Extensions 滚轮后的确认行和 Profiles 翻页后的光标均覆盖彩色、无色和 ASCII 三种模式。修复后的 Linux amd64 复测待补。

## `Connections › Remote machines` 安装进度页与共享 `Bubbles` 进度条（2026-12-02）

`Add remote machine` Step 3（`remote-add-progress`）接入 `bridge/app_ui_progress.go` 新增的共享 `Bubbles` 进度条 `(*uiPage).progressBar`（`bubbles/progress` `ViewAs`）与 `bubbles/viewport` 驱动的 `withViewportFooter`：第 0 行标题与右上角 ` ←   ✕`（`NO_COLOR` 退化 `[ ← ][ ✕ ]`）及第 1 行步骤路径条固定置顶（`PinnedTop = 2`），下方展示目标主机名与语义色进度条（运行 `brand`、成功 `ok`、取消中/已取消 `warn`、失败 `bad`，ASCII 退化 `#`/`-`）。步骤列表移除旧版每行套壳的 `[ ]`/`[●]`/`[✓]` 括号，收敛为单字形 + 单语义色（`✓` `ok`、`●` `brand` 粗体、`○` `muted`、`×` `warn`、`-` `muted`、`!` `bad`）并在单行内按单元格预算截断主标签与附注；取消中显示琥珀色 `Cancelling setup…` 并置灰底栏 `Cancel`，取消完成后按 `MachineSaved` 诚实区分未保存与已存入 Herdr 侧边栏两种提示，彻底消除把用户取消染红报 `Failed:` 的误导；失败态展开 `i Full log` 时以 `groupBand("Diagnostic log", "<N> lines")` 配合封顶滚动条展示日志。窄屏（`80×24 → 40×16`、`60×24 → 45×15`）自动在进度条与步骤行右侧预留 1 格安全边距，避免百分比或省略号紧贴右侧滚动条 `█`/`│`。

已在 macOS arm64 通过 Go 8 尺寸（含外层与实际弹窗内层）× 彩色/`NO_COLOR`/`AGENT_HARBOR_ASCII=1` 零溢出单测，并在隔离真实 Herdr `0.9.5` / tmux 四尺寸（`160×45`、`100×30`、`80×24`、`60×24`）运行 `bridge/tests/remote_ssh_popup.py`（彩色 + `--no-color` 共 68 帧脱敏 ANSI）逐帧核对成功、失败、保存前取消、保存后取消、日志滚动与重试。Unicode 15 PNG 重渲染、Linux/真实跨机 SSH 与原生终端像素截图待补。

## Connections › Magpie gateways › Codex WebSocket（2026-12-03）

托管实例的 Selected instance 摘要复用共享 `controlRow` 与固定底栏，`v Codex WebSocket` 和可点击状态行在隔离实测的 `160×45`、`100×30`、`80×24`、`60×24` 可见。已检查 Unicode 15 终端重渲染中的 `On next start` 与重启后的 `On`。原生像素与远端显示待验收。

## `Settings › Snapshots & backup` 安全快照与回滚确认（2026-12-02）

`Snapshots & backup` 作为 `Settings` 下 `Environment & Profiles` 的内嵌子页，直接复用 Harbor 深灰底色、固定第 0 行标题栏（`PinnedTop = 1` + 右上角无缝并排 ` ←   ✕` 控件）、`groupBand` 分组横条（`Configuration` 与 `Recent snapshots`）、共享 `controlRow` 内联步进器（`‹ [Manual] · 5m · 15m · 30m · 60m ›` 与 `‹ [On] · Off ›`）、比例右侧滚动条与固定两行底栏。开启 `Include credentials` 时在配置区下方以柔和 `warn` 色单行披露加密凭据范围，未保存修改项沿用琥珀色高亮。快照检查与回滚确认页复用共享 `choiceRow`（`> ● [1]` / `  ○ [2]`，ASCII 退化 `> (*)` / `  ( )`）区分仅恢复 Harbor 状态与覆盖项目源码，窄屏（`80×24 → 41×16`、`60×24 → 46×15`）按单元格宽截断路径与快照元数据，并在异步预览到达后自动重定位焦点行，保持双选项与固定底栏完整可见，完整支持 `NO_COLOR=1` 与 `AGENT_HARBOR_ASCII=1`。

已在 macOS arm64 完成 Go 四尺寸 × 彩色/`NO_COLOR`/`ASCII` 零溢出与鼠标热区单测，并通过隔离真实 Herdr `0.9.5` / tmux 四尺寸门禁 `bridge/tests/backup_popup.py` 核对排版与截断边界。本次运行对备份页和回滚预览的 9 帧脱敏 ANSI 进行了 Unicode 15 重渲染。Linux 弹窗视觉捕获和原生终端像素截图待补。

`Take over backup writes` 复用 `uiPage`、`uiReadOnlyKV`、共享折行与固定快捷键底栏。仓库 URI 宽窗对齐显示，窄窗折行。正文显示最近完成的快照及停用旧写入端的提示，配置仓库时同时提示可先用 `ah restore` 找回会话。底栏 `y` 确认，`Esc` 返回原页。

接手确认页通过彩色、`NO_COLOR` 和 ASCII 的 Go 布局检查。macOS arm64 隔离 Herdr / tmux 弹窗的四尺寸脱敏 ANSI 经 Unicode 15 重渲染，已检查仓库路径、快照 ID 和时间、风险提示及固定底栏。Linux 弹窗与原生终端像素截图待验证。

### Replace current workspace（2026-12-05）

新增确认页复用固定标题、滚动主体、`choiceRow` 项目处理选项和固定底栏。宽屏显示来源/目标 WorkspaceID、将替换的状态、完整待停会话清单与项目处理；窄屏通过 `PgUp/PgDn` 查看长列表和完整说明，底栏始终可见。项目默认恢复到新同级目录；原目录覆盖另有明确选项和第二次确认。

Go 渲染回归覆盖外层及 Herdr 内层八种尺寸（`160×45`、`105×33`、`100×30`、`57×21`、`80×24`、`41×16`、`60×24`、`46×15`）及彩色、`NO_COLOR`、ASCII。macOS arm64 在 `160×45` 的隔离 Herdr / tmux 弹窗完成原地替换。本页脱敏 ANSI 捕获和 Unicode 15 PNG 目检待补。

### Rollback status

状态页使用单列、固定标题与底栏。等待凭据时显示遮罩输入和继续动作，运行中显示当前阶段，完成后显示快照结果。Go 渲染回归覆盖 `105×33`、`57×21`、`41×16` 和 `46×15`。真实弹窗视觉验收待跑。

## 冲突恢复目标选择与 `Sessions` 停机冲突提示（2026-12-01）

`Choose recovery target` 接入 `bridge/app_ui.go` 新增的共享单选控件 `choiceRow`，延续 Harbor 深灰底色、`> ` + `brand` 光标、`selBg` 鼠标悬停与固定两行底栏：未选态以 `  ○ [1]` / `  ○ [2]` 与 `warn` 顶部提示明确区分于静态说明，选定后切换为同高度 `section` 提示与 `> ● [1]` / `> ● [2]`（ASCII 退化 `  ( )` / `> (*)`，禁用态退化 `  ×` / `  (x)` + `unavailable` 且隐藏角标），切换选项时行位置零跳动。候选项以 `shortConversationID`、时间戳和（Codex/AGY）标题横向串联并按单元格宽度无折行截断，右侧热区止于滚动条列之前。高度 `>= 16` 时使用 `groupBand("Session", "")` 将交互选择区与只读 `Profile`/`Project`/`Client`/`Connection` 字段清晰区隔，`44×12` 与 `60×24`（内层 `46×15`）紧凑高度省略横条确保双候选与底栏完整可见。`Sessions` 宽屏右栏对可二选一的停机冲突在告警行下以单行 `value` 色展示 `Press Enter to choose which conversation to resume.`（最小分栏右宽 54 列内不截断，搜索焦态自动隐藏）。

已在 macOS arm64 完成 Go 五尺寸（`44×12`/`41×16`/`46×15`/`57×21`/`105×33`）× 彩色/`NO_COLOR`/`ASCII` 零溢出与 TrueColor `selBg` 单测，以及隔离真实 Herdr `0.9.5` / tmux 四尺寸（外层 `160×45`、`100×30`、`80×24`、`60×24`）实机捕获与 Chrome ANSI 重渲染目检。Unicode 15 PNG 重渲染、Linux/远端工作区实机与原生终端像素截图待补。

## Claude Code Stage 3（2026-12-01）

- New session 复用 Connection 步进器。Magpie 模式下增加 Instance 和 API Model，复用网关与模型抽屉和窄屏选择页。模型选择页在主动作旁保留辅助路由披露。
- Change model 复用可搜索列表，Sessions 用 `O`（也在 More…），Details 用 `o`。宽屏 Sessions 页脚的 `o Context` 切换预览。运行中应用改动时复用重启确认页，Working 显示中断警告。恢复确认及阻断页显示原网关、模型和 UUID。
- macOS arm64 的隔离 Herdr 0.9.5 / tmux 四尺寸弹窗，以外层 `160×45`、`100×30`、`80×24`、`60×24` 捕获合成数据。使用 Unicode 15 重渲染的 40 张快照全部通过 `--check-divider`，Codex / Antigravity 新建工作台也通过四尺寸回归。
- 图像为 ANSI 重渲染。真实 Claude / Magpie 请求和原生终端像素截图有各自的验收范围。

## Claude Code Stage 2（2026-11-30）

Claude Profile 步进器与抽屉复用 Codex 控件，窄屏保留单列步进。独立和共享配置
说明随草稿切换，窄屏折行。恢复确认沿用原文档页。有 Claude 绑定时，Accounts 在
44 列及以上的横条显示 Profile 和登录状态，44 至 59 列截短 Profile 名称。更窄时横条显示
`Native terminal`，下方仍显示登录状态和指引。

macOS arm64 上，隔离 Herdr 0.9.5 / tmux 四尺寸弹窗共 29 帧脱敏 ANSI
通过 Unicode 15 重渲染和分隔线检查。宽屏抽屉及 57 列、46 列的 Accounts
画面已复核。Go 渲染测试覆盖 58、44、43 列、`NO_COLOR` 与 `AGENT_HARBOR_ASCII=1`。
Linux、远端弹窗与原生终端像素截图仍待验证。

## Claude Code Stage 1（2026-11-29）

Claude 沿用 New session 的客户端选择、只读字段、共享底栏和窄屏单栏。
恢复准备与确认沿用文档页和双候选选择。窄屏截断的命令和路径可在 Details
查看。Accounts 的 Claude Code 分组显示 Native terminal，说明登录由原生
终端管理。

macOS arm64 上使用隔离 Herdr 0.9.5 / tmux 3.6b，外层到弹窗内层实测为
`160×45 → 105×33`、`100×30 → 57×21`、`80×24 → 41×16` 和
`60×24 → 46×15`。New session、恢复准备、恢复确认、Details 与冲突选择
共 20 帧脱敏 ANSI 通过 Unicode 15 重渲染和分隔线检查。Go 渲染测试覆盖
五种尺寸、无色与 ASCII。Linux 与远端弹窗、原生像素截图仍待验证。
[验收步骤](../bridge/tests/README.md#claude-code-stage-1)

## Connections › Models › Model Race Web（2026-11-29）

TUI 侧收束为单一只读可搜索 `Models` 页（`race-models`），沿用 Harbor 深灰表面、语义色板、第 0 行固定路径标题（`PinnedTop = 1` + 右上角 `←` / `✕` 控件）、`groupBand` 分组横条、比例右侧滚动条、底部模型 `Efforts`/说明信息带与固定两行底栏（`↵ Race (Web)  r Refresh  ⎋ Back`），完整支持 `NO_COLOR=1` 与 `AGENT_HARBOR_ASCII=1`。

重交互的 Model Race 棋盘整体迁移至随二进制内嵌的本地回环 Web 工作台（`bridge/raceweb/`），沿用 Harbor 深灰 + 青绿 `#7DD3C8` 视觉语言：单行顶栏切换已验证 Magpie 实例与查看历史；命令栏提供 `+ Add slot`、`1 Route Suite`、`Batch apply` 抽屉与列数切换；每张槽位卡独立配置路由（可搜索分组下拉）、`Reasoning effort`、`Max tokens` 与题型（`Custom` 含可自定义主题变量的 `SVG Draw` 与 `Free Prompt` / `Candy` / `Fingerprint`），原地流式展示 TTFT、耗时、实际观测路由/Fallback、完整上游报错及安全沙盒内联 SVG 预览（亮/网格/暗底色块、放大弹窗、复制与 `.svg` 下载）。

已在 macOS arm64 通过 Go 7 尺寸（`160×45` 至 `36×12`）× 彩色/`NO_COLOR`/`ASCII` 零溢出测试、隔离真实 Herdr `0.9.5` / tmux 四尺寸实测、无头 Chrome 桌面/窄屏截图目检（0 控制台/网络报错）及本地 ModelTrace 真实路由指纹实测。Unicode 15 PNG 重渲染与 Linux / 远端工作区实机待补。

Phase 2 在 Connections 和 Models 顶部显示可用 Esc 收起的 Race Web 访问区。
窄屏将端口、SSH 命令与登录 URL 换行，溢出时可滚动。Web 顶栏及槽位共用
Target 分组样式，并在结果和历史卡显示 Native / Magpie 来源及 AGY 清理警告。
已覆盖 60×24 隔离 TUI 渲染及前端交互烟测。Phase 2 的实机视觉捕获待补。

## 会话参数编辑、Codex 同实例换模型与运行中重启确认（2026-11-29）

`Sessions` 列表 `More…` 新增 `O Options`（`Shift+O`，保留 `o` 用于右栏上下文展开），`Session details` 的 `o` 对已停止与运行中的 Codex/AGY 会话均可见。Magpie Codex 会话 `Options` 复用既有双栏/单列 `controlRow` 步进器与分组横条，在 `Execution` 顶部新增 `Model`（含右栏候选说明与 `Lite` 标记，修改后琥珀色 `warn` 标亮并同步刷新 `Responses format` 可用性与 `Reasoning` 选项）；运行中会话的底栏主动作显示 `^S Apply & restart`，按 `Ctrl+S` 切换为单列 `restart-confirm` 确认页（对齐展示状态、Conversation ID、新选项摘要与 `Working` 琥珀色中断警示，固定底栏 `↵ Stop, apply & resume  ⎋ Back`）。窄屏（`80×24` / `60×24`）退化为单列 + 比例滚动条，标题按顶栏 `←  ✕` 预留宽度自然截断，完整支持 `NO_COLOR` 与 `AGENT_HARBOR_ASCII=1`。

已在 macOS arm64 完成 Go 四尺寸（`105×33`/`57×21`/`41×16`/`46×15`）彩色与 `NO_COLOR`+`ASCII` 零溢出回归，以及隔离真实 Herdr `0.9.5` / tmux 四尺寸（外层 `160×45`、`100×30`、`80×24`、`60×24`）实机捕获（`bridge/tests/session_reconfigure_popup.py`）。真实运行中客户端热重启恢复、Unicode 15 PNG 重渲染、Linux/远端实机与原生终端像素截图待补。

## Remote SSH 向导多 CLI / 网络诊断与开屏精简（2026-11-29）

`Connections › Remote machines › Add` 的 Step 2 统一采用 `groupBand`（`Server check` / `Harbor` / `AI CLIs` / `Advanced`）与共享 `controlRow` 步进器（`Method`、`Source`）+ 多 CLI 勾选行（默认全不勾），在 `160×45`、`100×30` 宽屏左右双栏展示 `Setup summary` 与能力/缺 `npm` 提示，`80×24`、`60×24` 窄屏自动退化为单列与比例滚动条，`Method`/`Source` 与主要 CLI 名称在 41 列弹窗内不截断。Step 3 在失败态增加网络问题黄色诊断提示、`i Full log` 折叠日志区与分场景恢复底栏（`m China mirror`、`s Local upload`、`d Skip CLI & done`）。

已在 macOS arm64 完成四尺寸隔离 `app_remote_test.go`（彩色 / `NO_COLOR` / `AGENT_HARBOR_ASCII=1`）及真实 Herdr `0.9.5` / tmux `bridge/tests/remote_ssh_popup.py` 验收通过；真实远端 SSH 实机、Unicode 15 PNG 重渲染与原生终端像素截图待补。

## Sessions 打开时定位当前会话（2026-11-29）

复用列表原有的 `>` 和强调色。目标折叠时会显示该行，其他会话仍按原分组折叠。窄屏使用现有滚动逻辑让目标行及其元数据进入可视区域。宽屏预览从该会话开始。

在 macOS arm64 上用隔离 Herdr 0.9.5 / tmux 3.6b 捕获四种尺寸，已用 Unicode 15 渲染并核对光标和目标行。Linux、远端工作区及原生终端像素截图尚未验证。

## Sessions 父子调用树与折叠冒泡（2026-11-29）

`Sessions` 列表默认以单主树呈现父子调用关系，保留既有 `Active`/`Stopped`/`External` 分组横条、语义配色、双栏预览与固定两行底栏，无新增边框或星级/装饰 emoji。列表无父子关系或切换至 `Flat`/`Archived` 时保持零额外缩进；存在父子簇时为顶层会话统一预留 2 格折叠位（`▾`/`▸` 或空白），使独立会话与父会话的状态圆点严格垂直对齐。父行标题加粗，子节点以淡灰 `├─`/`└─`（ASCII `|-`/`\`-`）与 `│` 缩进最多 2 层（第 3 层起对齐第 2 层并以 `↳` 标示），可选 `@role` 以柔和 `section` 色位于状态点后且窄宽优先省略；展开态父行右侧不堆数字，折叠态仅在右侧以既有符号按紧急度冒泡（红 `◆N` > 琥珀 `⚠N` > 橙 `◐N` + 灰 `+total`，ASCII `!N`/`~N`/`+total`）。窄屏（`< 90` 列，如 `60×24` 内层 46 列）维持两行单栏，第 2 行元数据按深度对齐（封顶 8 列）且与右侧比例滚动条零重叠；`fold:<id>` 热区与标题区互不重叠。

已在 macOS arm64 隔离真实 Herdr `0.9.5` / tmux 四尺寸（`160×45`、`100×30`、`80×24`、`60×24`）通过 `bridge/tests/sessions_hierarchy_popup.py` 并逐帧核对脱敏文本/ANSI（覆盖折叠冒泡、展开 2 层树、Details Lineage、Flat 切换与箭头点击），以及 Go 6 尺寸（含 `45×15`）与 `NO_COLOR`/`AGENT_HARBOR_ASCII=1` 零溢出测试；Unicode 15 PNG 重渲染、Linux/远端实机与原生终端像素截图待补。

## `New session` 双栏工作台、`Options` 步进器、`CLI clients` 与顶栏控件合流（2026-11-28）

`New session` 与 `Options` 淘汰早期 `›` + 整行 `selBg` 底色及 6 个彩色字段 emoji，统一收敛至 `Sessions` / `Settings` 同源视觉语法：键盘光标使用 `> ` + `brand` 青绿前景（`#80D8CF`），`selBg`（`#3A4050`）专供鼠标悬停，未保存修改项沿用 `warn` 琥珀色（`#DAB77E`），已应用值使用亮白/淡紫区分于暗灰 `Inherited`。共享 `controlRow` 以 `◀ 值 ▶`（聚焦）/`‹ 值 ›`（非聚焦）与分段条 `◀ [Codex] · Antigravity ▶` 明确表达左右快调能力，以尾部 `›` 表达抽屉/子页钻取，窄屏右侧预留 1 格安全边距避免与比例滚动条 `█`/`│` 贴合；同步放开 `New session` 全系页面与草稿 `Options` 第 0 行右上角的 ` ←   ✕` 窗口控件并固定第 0 行不随滚动条滚走。

宽屏弹窗（`>= 90` 列，如外层 `160×45` 对应的 `105×33`）下，`New session` 采用 43%/57% 左右分栏与通底 `│` 竖线：左栏以 `Workspace` / `Runtime` 横条组织精简配置项并在底部停靠实时 `● Ready · ^S Create` 状态条；右栏随左栏焦点实时切换 `Project directory`、`AI CLI clients`、`Magpie gateways`、分组 `Model`（含内联 `Reasoning` / `Effort` 条）、`Options` 概览（含 AGY `Status line`）与 `Launch summary`，按 `Tab` 切入右栏时标题亮起 `▸ Title`（`brand` 粗体）且左栏非当前项自动降暗。选中 `Antigravity CLI` 时在底栏上方以单行全宽暗灰完整展示共享 OS Keychain 披露，消除双栏折行截断。`Options` 双栏 `│` 同步延伸至底栏上方；`CLI clients` 左栏改用 `Installed` 分组横条、右栏合并重复状态行。窄屏（`100×30 → 57×21`、`80×24 → 41×16`、`60×24 → 46×15`）自动折叠右栏为紧凑单列，完整兼容 `NO_COLOR` 与 `AGENT_HARBOR_ASCII=1`。

已在 macOS arm64 隔离真实 Herdr `0.9.5` / tmux `3.6b` 下通过 `new_session_workbench_popup.py`、`header_controls_popup.py` 与 `cli_clients_popup.py` 四尺寸实机校验及 Go 7 尺寸零溢出测试；Unicode 15 PNG 重渲染、Linux/远端实机与原生终端像素截图待补。

## 弹窗右上角回退与关闭控件（2026-11-29 更新）

弹窗顶栏控件锚定在第 0 行标题栏最右侧（右缘直达 Harbor PTY 的 `Width-1` 列，正下方承接比例滚动条），不增加独立工具栏行或外框：按钮放大为 **5 列宽**高对比色块（`< 20` 列退化为 3 列），主 Tab 渲染 `  ✕  `（`#6E383C` 暗红底 + `#ECECF2` 亮白粗体，悬停 `#B84A52`）；进入带上级入口的子页面时在左侧 **0 间距无缝并排** 渲染 `  ←  `（`#4B505F` 灰蓝底 + `#ECECF2` 亮白粗体，悬停 `#80D8CF` 青绿底配 `#22252E` 深字），总宽 10 列，左侧超长标题预留至少 2 格呼吸间距后截断。`NO_COLOR` / `AGENT_HARBOR_ASCII=1` 退化为 `[ ← ][ ✕ ]` / `[ < ][ x ]`（悬停 `[>←<]` / `[>✕<]`）。长文档滚动时第 0 行固定不动，比例滚动条从第 1 行起绘制；按钮正下方第 1 行空白区域开启隐形向下容错热区（`5×2`），界面不绘制额外边框。注：Herdr 自身弹窗外框在 PTY 左右两侧保留 1 格 `#181825` 边框边距，位于 Harbor 控制范围之外。

已在 macOS arm64 隔离真实 Herdr `0.9.5` / tmux（外层 `160×45`、`100×30`、`80×24`、`60×24`）通过 `bridge/tests/header_controls_popup.py` 并以 Chrome ANSI 渲染目视核对宽屏与 `60×24` 手机窄屏的 `Sessions` 与 `Session details`（属真实终端 ANSI 捕获的浏览器重渲染，非原生终端像素截图）；Unicode 15 `render_terminal.cjs` 重渲染、Linux/远端实机与原生终端像素截图待补。

## AGY 原生风格底栏与 Codex/AGY 双缓存右栏预览（2026-11-28）

AGY `Harbor` 底栏直接对齐本机 `agy 1.5.19` 原生底栏采样色板与排版：深灰底色上保留克制中性层次——左侧 `? for shortcuts`（`#66686d`）在宽屏（如 `160` 列）常驻居左，右侧单流按 `auto · Gemini 4 Neon · high · ~/dev/agent-harbor-workspace main · 调研会话状态栏实现 · ctx 18% · cache 71% · gemini 5h 94% / 7d 82%` 右对齐展开（`auto` 暖金 `#ecc87a`、`plan` 浅蓝 `#89c4e8`、`accept-edits` 柔绿 `#9fd096`，模型与档位拆分为无括号重复的 `#97999c` 中性银灰，`·` 分隔符 `#686a6f`，整体 `cache` `#8fbfb9`，额度百分比按 `>=70%` `#9ccf97` / `30–69%` `#ecc87a` / `<30%` `#e58f8c` 着色）；`100`、`80`、`60` 列收起左侧快捷键提示、`<88` 列将长路径缩为项目目录名，并按 `terminal_width` 在 ` · ` 边界折成 2～3 行，消除旧版窄屏 `…` 截断丢失 `cache` 与 `quota` 的问题。默认 `Inherit` 使用 `stack_with_default: true` + 静默输出，保持 `agy` 原生内置底栏零改动。

Harbor `Sessions` 宽屏右栏预览对 Codex 与 AGY 统一采用双层缓存披露：收起态仅展示简洁的整体累计 `Cache 74%`（配实时观测模型/`Fast`、`Ctx %`、更新时间与计费状态）；按 `o Context` 展开后原位补全窗口容量与单轮命中率 `Cache 74% (turn 89%)`；`i Details` 的 `CODEX STATUS` 与 `ANTIGRAVITY STATUS` 均以 16 列对齐的 `Session cache` / `Turn cache` 分别展示整体与单轮读数。

已在 macOS arm64 捕获 10 帧脱敏 ANSI（AGY 底栏 `160/100/80/60` 四尺寸、`Sessions` Codex 收起/展开对比、Herdr 弹窗 `Details` 四尺寸），经 `bridge/tests/render_terminal.cjs`（Unicode 15-graphemes，`--check-divider`）重渲染为 PNG 并逐张目视核对（捕获了原 `Last turn cache` / `Reported thread` 15 字符标签导致的 1 列右偏并修正为 `Turn cache` / `Thread ID` 严格对齐第 16 列）。真机已登录 AGY 实切、Linux/远端实机与原生终端像素截图待补。

## Sessions 运行中会话移除（2026-11-29 更新）

`Stop and remove` 复用确认页的会话字段和固定底栏。名称下展示状态，`Working` 的中断说明用琥珀色并保留文字提示。确认文案说明会关闭目标窗格并移除 Harbor 记录（保留历史），窄屏折行，底栏仍可见。执行页沿用相同标题和会话名显示等待状态。从其他窗格发起成功后保持弹窗打开、回到 `Sessions` 列表并展示 `Stopped and removed <名称>.`；从目标窗格发起时随目标窗格一同关闭。失败页显示原因、记录保留提示和返回动作。

macOS arm64 隔离 Herdr 0.9.5 / tmux 3.6b 覆盖外层 `160×45`、`100×30`、`80×24`、`60×24` 的确认、进度、成功返回/关窗与超时保护，并经 Chrome ANSI 渲染目视核对 `100×30` 确认页与成功后留弹窗列表页（真实终端 ANSI 捕获的浏览器重渲染，非原生像素截图）。Unicode 15 `render_terminal.cjs` 复核、Linux、远端和原生终端像素截图待补。

## Harbor Codex 会话底栏（2026-11-28）

显式 `Harbor` 底栏使用 Codex `0.174.0+` 的 `UiTree`。根行从左对齐、在字段边界折行，标题最多一行，额度和余额的数字与单位成组显示。状态栏用 Codex 主题角色区分身份字段，沿用 Ctx、Cache 和计费色阶。Cache 与计费之间以 `status-usage` 显示当轮或最近一轮有效的 `<N> TPS`，例如 `68 TPS` 或 `1.2k TPS`。空闲时保留读数，无色时保留同样的层次、数值与单位。

`New session → Options` 与停机会话 `Details → o` 复用既有双栏/单列壳，在 `Advanced` 分组末行新增 `Status line`（`Inherit` / `Harbor`）：`160×45` 宽屏左栏对齐展示、右栏预览候选与说明并保持笔直 `│` 分隔线；`100×30`、`80×24`、`60×24` 退化为单列与比例滚动条及固定两行底栏。

New session 内联 `Status line` 切换遇到预检错误时保留行焦点和已应用的值，并在同一页面显示原因。

活跃 TPS 在 macOS arm64 用真实 Codex `0.174.0` 和 tmux `3.6b` 复测通过。`--no-daemon` 和私有 App Server + `--remote` 均在空闲轮询中保留 `5 TPS`，并在 `160×45`、`100×30`、`80×24`、`60×24` 和 `60→120` 调宽后保留单行 CJK 自动标题、`Ctx`、`Cache` 和完整计费标签。MCP 树保留左对齐与标题单行限制，`NO_COLOR` 时省略颜色属性。[复测入口](../bridge/tests/README.md#codex-status-line)

2026-12-06 的分钟吞吐版本在 macOS arm64 用真实 Codex `0.174.0` 和 tmux `3.6b` 捕获 `--no-daemon` 与私有 App Server + `--remote` 的终端文本。`160×45`、`100×30`、`80×24`、`60×24` 和 `60→120` 调宽均保留单行 CJK 自动标题、`Ctx`、`Cache`、输出速率和完整计费标签。MCP 树核对通过 `justify: "start"`、标题 `maxLines: 1` 和 `NO_COLOR` 下无颜色属性。[复测入口](../bridge/tests/README.md#codex-status-line)

2026-11-28 的 `0.172.0` 布局记录。Codex 会话底栏在 Codex 原生输入框（`› Ask Codex to do anything`）与原生快捷键行（`← for agents · ? for shortcuts`）之间以通栏单流呈现，沿用 Codex 原生主题色角色（`status-model`、`status-path`、`status-thread`、`status-metadata`）与 `·` 分隔，并在其后以可区分色阶追加 `Ctx`（`#c7b7ea`）、`Cache`（`#a4cec8`）和计费段（官方 5h/7d 剩余比例按原始值 `>=70%` `#abd3a4` 绿、`30%–<70%` `#e0bc7d` 琥珀、`<30%` `#eda5a2` 红独立着色，第三方供应商名用 `status-thread`、原币种余额与单位用 `#c5ce9a`，未知与等待态用 `status-metadata`）。宽屏单行展开；`100`、`80`、`60` 列依托 Codex `row.wrap` 在字段边界自动折行，各数值与单位通过 `gap: 1, wrap: nowrap` 子行保持相邻，实测 60 列三行完整保留模型与推理档位、`Fast`、`~` 路径、CJK 会话名、`Ctx`、`Cache` 和计费余额，无断字或贴合缺空格。`NO_COLOR` / `TERM=dumb` 移除全部颜色属性并保留完整英文标签、`left` 与 `balance`。

已在 macOS arm64 隔离真实 Codex `0.172.0` 与 Herdr `0.9.5` / tmux 捕获 9 帧脱敏 ANSI（实机 Codex `waiting-160`、`confirmed-160/100/80/60` 及 Herdr `popup-options-160/100/80/60`），经仓库 `bridge/tests/render_terminal.cjs`（Unicode 15-graphemes，`--check-divider`，`60×24` 带 `--rows 24`）重渲染为 PNG 并逐张目视核对通过（属真实终端捕获的 Unicode 15 重渲染，区别于早先设计样稿，非原生终端像素截图）。真实线上官方账号额度、真实第三方供应商余额、Linux/远端实机与原生像素截图待补。

## Codex Magpie `Model` 选择器内联思考强度与列表整理（2026-11-28）

`New session › Magpie · Model or routing group` 与 AGY `New session › Model` 共用 `formatInlineChoiceBar`（语义色 `label` / `brand` / `muted`、`◀`/`▶` 与 ASCII `<`/`>`、选定项 `[level]`）。列表在未筛选时复用 `groupBand` 按 `Codex` / `Routing groups` / provider 分组，左列按最长 ID 动态计算 `FieldColumn` 对齐，行尾移除刷屏的 `Reasoning: ...` 与重复 provider/同名/样板 `via magpie` 文案，右列直接展示真实模型说明、`Lite` 标记或能力提示（如 `text only: ...`）。列表下方以细分隔线 `───` 引出 `Reasoning` 档位条与真实 Codex 档位说明（优先取自模型 `EffortDescriptions`，不再混用 AGY/Gemini 描述；`Inherited` 附带模型默认档位），宽屏留空行后再展示更弱的 `muted` 披露文案；窄屏以当前 `[level]` 为中心滑动裁切并在 `80×24`/`60×24` 收紧为单行，四尺寸真实 Herdr/tmux 弹窗与 `46×12` Go 单测均零溢出、底栏完整。主表单 `Model` 行展示 `model · effort`，`Options` 行在 Magpie 模式下去重仅展示其余选项与 Responses 格式。

已完成隔离 Go 全量测试（`203.14s`）、五尺寸与 ASCII 渲染回归，以及 macOS arm64 隔离真实 Herdr/tmux 四尺寸弹窗文本/ANSI 核验；Unicode 15 PNG 重渲染、Linux/远端实机与原生终端像素截图待补。

## Antigravity CLI 新建表单 `Model` 选择器与 `Options` 整理（2026-11-27）

`New session` 选中 `Antigravity CLI` 时，`Connection` 降为无 `>` 箭头的只读说明行；`Model` 升级为可回车交互行并展示当前模型显示名（或 `Inherited · Antigravity default`），进入 `New session › Model` 复用共享 `search` + `listRow` + `scrollRail` + 固定底栏（`↵ Select  r Refresh  ⎋ Cancel`），将 23 个原始 `agy models` 折叠为按族分组列表（如 `Gemini 4 Neon`、`Orchestrator` 与独立模型），聚焦多变体模型族时在列表下方渲染 `Effort / Variant  ◀ low · medium · [high] · xhigh ▶` 与 `--model <id>` 预览行，支持 `←/→`（`h/l`）直接切换；后台静默刷新与手动 `r` 刷新期间保留当前列表并在底部低对比度提示 `Refreshing models in background…`。`Options` 摘要不再重复展示 `Model`，编辑页在 `Execution` 分组展示 `Mode` / `Permissions`（含 `--dangerously-skip-permissions` 高风险说明）/ `Effort`（对自带档位后缀模型联动变体或标 `Fixed`）/ `Sandbox`，在 `Context` 分组展示 `Auto compact`（`Inherited`/`60%`/`75%`/`80%`/`90%`/`Custom…`，单会话注入 `AGY_CLI_AUTO_COMPACT_OVERRIDE`），在 `Workspace` 分组展示仅限当次草稿的 `Additional dirs`。停机会话从 `Details` 按 `o` 打开的 `Antigravity options` 同步保留 `Model` 项。

当前已完成 Go 5 尺寸（`160×45`、`100×30`、`80×24`、`60×24`、`48×12`）零溢出渲染与搜索/编辑交互回归测试；隔离真实 Herdr/tmux 四尺寸弹窗重采（Unicode 15 PNG 复核）、本机 `./bridge/dev-run.sh` 真机实测及 Linux/远端实机待补。

## Antigravity CLI M4 第一档：`Accounts` 被动状态与串行切号引导（2026-11-27）

`I Import JSON` 复用 Antigravity 分组的底部快捷栏。隔离 Herdr/tmux 在外层 160×45、100×30、80×24、60×24 核对了入口可见、输入单个 JSON 路径后直接显示确认，以及取消后恢复 Accounts。

`Accounts` 页复用既有 `groupBand` 分区横条、列表光标 `>`、两步点击、语义色与固定两行底栏：保留 `Codex` 表格与 `Claude Code (Not supported)`，将 `Antigravity` 替换为 `Shared OS Keychain`（窄屏 `Shared Keychain`，陈旧时标 `Shared Keychain · stale` / `Stale`）。无 M2 快照时渲染单处暗灰空状态（宽屏单行，窄屏清晰折行保留 `/usage`）；有快照时展示邮箱、套餐与更新时间（`>=30m` 标黄 `stale`），下方逐桶列出额度——`remaining_fraction` 按 `>=70%` 绿 / `30–69%` 黄 / `<30%` 红着色并在宽屏配等宽 `▆` 进度条、`remaining_amount` 保持次级灰白原始数值与单位、重置时间低对比度紧随其后（窄屏自动换行不丢信息），底部单行暗灰注明共享 OS Keychain 与外部 `/logout` 不可拦截边界。`Antigravity account details` 对齐展示账号/来源/自适应列宽的 Quota 桶、范围说明与 Tier-2 禁用说明；`Switch Antigravity account` 展示受管窗空闲结果、当前观测登录、共享 Keychain 范围与四步官方 `/logout` + 浏览器 OAuth 引导；忙碌等待页与未知活跃态拒绝页复用 `Accounts` 等待与结果壳。

已在 macOS arm64 隔离真实 Herdr `0.9.5` / tmux `3.6b` 捕获外层/弹窗内层 `160×45/105×33`、`100×30/57×21`、`80×24/41×16`、`60×24/46×15` 共 20 帧脱敏 M4 ANSI（`m4-accounts-empty`、`m4-accounts-switch`、`m4-accounts-populated`、`m4-accounts-detail`、`m4-accounts-guard` × 四尺寸），经 `bridge/tests/render_terminal.cjs`（Unicode 15-graphemes，`--check-divider`，`60×24` 带 `--rows 24`）渲染为 PNG 并目视核对：空态清晰、两类额度桶色阶与原值区分明确、详情 Quota 标签无截断、窄屏比例滚动条与折行不重叠、固定底栏完整无溢出。真实登录态 Google Keychain 多轮对话/实切（按单账号决定暂缓）、M4 第二档（保持禁用）、Linux/远端实机与原生像素截图待补或暂缓。

## Antigravity CLI M3 启动选项（2026-11-27）

`New session → Options` 与已确认停止 AGY 会话的 `Session details → Antigravity options`（`o`）复用现有 `Options` 双栏/单列视觉规范：弹窗至少 90 列且正文不少于 13 行（`160×45 → 105×33`）时使用左栏分组列表（`Execution` 含 `Model` / `Effort` / `Mode` / `Sandbox`，`Workspace` 含 `Additional dirs`）+ `│` 分隔线 + 右栏候选/目录与说明；`100×30`（`57×21`）、`80×24`（`41×16`）与 `60×24`（`46×15`）退化为单列概览与单列子编辑器，保留对齐字段、光标 `›`、已选 `✓`、未登录 `agy models` 回退灰字说明与固定两行底栏（`^S Apply  ↵ Edit  ⎋ Cancel  ^R Reset to inherited`）。`Sessions → Details`（`i`）在 `WORKSPACE` 下以独立分区 `SAVED LAUNCH OVERRIDES` 展示保存的下次启动 CLI flags，与下方 `ANTIGRAVITY STATUS` 中的 `Observed model` / `Observed mode` 清楚区隔；`Resume conversation` 确认页在 `Command` 下方分别展示 `Saved overrides` 与 `Last observed`。

已在 macOS arm64 隔离真实 Herdr `0.9.5` / tmux `3.6b` 捕获外层/弹窗内层 `160×45/105×33`、`100×30/57×21`、`80×24/41×16`、`60×24/46×15` 共 16 帧脱敏 M3 ANSI（`m3-options-new`、`m3-details-overrides`、`m3-options-stopped`、`recovery-confirm` × 四尺寸），经 `bridge/tests/render_terminal.cjs`（Unicode 15-graphemes，`--check-divider`，`60×24` 带 `--rows 24`）渲染为 PNG 并目视核对：双栏分隔线对齐、单列窄屏五项字段与说明换行完整、比例滚动条与固定底栏无溢出，且 `Saved overrides` 与 `Last observed` 层次清晰。Linux/远端实机、原生终端像素截图与真实登录态 `agy` 多轮对话（按单账号决定暂缓）待补。

## Antigravity CLI M2 官方 `statusLine` 桥接（2026-11-27）

`Sessions` 宽屏右栏摘要在既有 `CLI · Native` 行直接展示 M2 快照观测到的模型名，并在其下新增紧凑两行遥测摘要：第一行展示 `Ctx % · Cache % · updated`（保证在 `160×45` 对应 `105×33` 弹窗的 66 列右栏中永不裁掉更新时间），第二行按字典序展示额度桶（`remaining_fraction` 沿用 Harbor 语义色 `>=70%` 绿 / `30–69%` 黄 / `<30%` 红；`remaining_amount` 以次级灰白展示原始数值与单位，绝不强转百分比），展开 `o Context` 时按共享 `wrapPreviewMetadata` 自动续行并补充窗口容量与账号信息。`i Details` 在 `WORKSPACE` 下方复用无装饰图标的 `ANTIGRAVITY STATUS` 分区与 `kv` 列对齐，展示模型与 effort、上下文百分比与窗口容量、单轮缓存命中率及不可用原因、两类额度桶及重置时间、账号/套餐、状态、上报标题/ID、更新时间与不匹配警告。

已在 macOS arm64 隔离真实 Herdr `0.9.5` / tmux `3.6b` 下捕获外层/弹窗内层 `160×45/105×33`、`100×30/57×21`、`80×24/41×16`、`60×24/46×15` 共 8 帧脱敏 ANSI（`m2-sessions` 与 `m2-details` × 四尺寸），经 `bridge/tests/render_terminal.cjs`（Unicode 15-graphemes，`--check-divider`，`60×24` 带 `--rows 24`）重渲染为 PNG 并逐张目视核对：确认宽屏右栏实时预览与遥测对齐无溢出、四尺寸 `Details` 比例滚动条与固定底栏完整、窄屏名称与字段换行清晰且 `remaining_fraction` 绿标与 `remaining_amount` 原始单位区分准确。Linux/远端实机、原生终端像素截图与真实登录态 `agy` 多轮对话（按单账号决定暂缓）待补。

## Antigravity CLI M1（2026-11-26）

`New session` 选中 `Antigravity CLI` 时复用现有表单字段与固定底栏：标题显示 `Antigravity environment · shared existing environment`，Connection 显示 `Native · official Google / Gemini Enterprise sign-in`，Model 显示 `Native Antigravity configuration (read-only)`，不展示 Codex Options，并在表单下方用暗灰折行提示 `Shared OS Keychain login: external account switches outside Harbor cannot be verified.`。选中 AGY Profile 进入 `Extensions` 时不绑定 AGY Profile、隐藏搜索框与不可用的 `Discover`/`Plugins`/`Add`/`Update`/`Refresh` 动作（仅保留 `p Profile` 与导航），明确提示仅支持 Codex Profile。`Conversation recovery` 与恢复确认页复用共享文档页与确认页排版，恢复确认页展示 `Profile`、`Command: agy --conversation <ID>`（窄屏截断并在 `i Details` 展示完整命令）以及共享 OS Keychain 登录与外部写入未核验提示，在 60 列窄屏下保持完整换行与停靠底栏。Connections 对外部 Magpie 实例展示无法核验路由组成员的提示。

已在 macOS arm64（Herdr `0.9.5` / tmux `3.6b`）与 CNB Linux amd64（Herdr `0.9.5` / tmux `3.5a`）隔离实机校验外层/弹窗内层 `160×45/105×33`、`100×30/57×21`、`80×24/41×16`、`60×24/46×15` 弹窗的新建、Hook 准备、恢复确认页、`i Details`、双客户端多 Profile `Codex ↔ Antigravity CLI` 切回以及 AGY Profile 下 `Extensions` 动作隐藏；macOS 捕获的 20 帧脱敏 ANSI（`new` / `setup` / `recovery-confirm` / `switch-codex` / `extensions-agy` × 四尺寸）已通过 `render_terminal.cjs`（Unicode 15-graphemes）渲染为 PNG 并逐张复核，确认字段列对齐、单处暗灰折行、`80×24` 比例滚动条与固定底栏均无异常。真实已登录 `agy 1.5.17` 隔离 Keyring 恢复（按用户单账号决定暂缓，不阻塞 M1）与远端工作区实机待补。

## Connections → Remote machines 与 3 步 SSH 添加向导（2026-11-27）

顶层导航维持 5 个 Tab；`Connections` 在主 Tab 下方增加轻量子视图切换条（`Magpie gateways | Remote machines`，`< 68` 列缩为 `Gateways | Remote`），无额外外框。`Remote machines` 列表与 3 步向导（`1 Target › 2 Check & setup › 3 Connect`）在宽屏（`>= 90` 列）采用左右双栏加单竖线 `│`，复用共享搜索框、灰色分组横条 `groupBand`、单字形语义状态（`●`/`○`/`!`，ASCII 退化 `*`/`o`/`!`）与固定两行底栏；右栏对齐展示连接预览、探测汇总与 `--native` 边界说明，消除单选行内冗长副文案截断。窄屏（`< 90` 列，含 `60×24`）隐藏右栏，列表保留 1 行聚焦摘要与 `i` Details，向导收束为单列且无截断溢出，全面兼容 `NO_COLOR` 与 `AGENT_HARBOR_ASCII=1`。

已在 macOS arm64 隔离真实 Herdr `0.9.5` / tmux 的外层 `160×45`、`100×30`、`80×24`、`60×24` 运行 `bridge/tests/remote_ssh_popup.py` 采集 18 帧脱敏 ANSI（覆盖 `Magpie gateways` 回归、`Remote machines` 空列表、向导 Step 1 / Step 2 / Advanced 与 Help），另补采连上真实 `CNB-Live` 后的宽窄列表与移除确认页共 21 帧，在 CNB 经仓库 Unicode 15 渲染器（`bridge/tests/render_terminal.cjs`）生成 PNG 并逐帧复核（终端重渲染，非原生像素截图）；同时完成真实 Mac arm64 → CNB Linux amd64 双机 SSH 探测、Harbor/Codex 本地代下上传安装与 `remote add/list/status/remove` 实测；Go 渲染测试另校验四尺寸、`45×15` 窄屏编辑/鼠标命中及无色/ASCII 零溢出。原生终端像素截图待补。

## Settings → CLI 客户端管理（2026-11-27）

顶层导航保持 5 个 Tab；`Settings → Environment & Profiles` 在 `Profiles & environments` 下新增 `CLI clients` 行，沿用 omp 风格双栏与底部灰字说明。进入 `⚓ Harbor › CLI clients` 子页后，宽屏（`>= 90` 列）采用 42%/58% 左右栏与单条 `│` 竖线分隔，无嵌套边框；每行仅用 1 个语义状态字形（`●`/`!`/`○`/`↻` + `ok`/`warn`/`bad`/`muted`/`title`）加版本号、可选 `↑ <latest>` 更新标记或 `Updating 38%` 实时进度。窄屏（`< 90` 列，含 `60×24`）隐藏右栏，底部留 1 行聚焦摘要与固定 2 行底栏，完整路径与 SHA-256 收进 `Enter`/`i` Details；更新确认页按 Enter 进入实时进度页 `cli-updating`（支持 `▆` 进度条、4 步清单与实时日志流，`Esc` 退回列表不中断后台 Herdr tab，`f` 聚焦后台 tab，`x` 取消），复用 `uiPage`/`secondaryDocument`/`textEntry` 共享壳，支持 `NO_COLOR` 与 `AGENT_HARBOR_ASCII=1`。

已在 macOS arm64 隔离真实 Herdr `0.9.5` / tmux 的外层 `160×45`、`100×30`、`80×24`、`60×24` 验证 `bridge/tests/cli_clients_popup.py` 并逐帧检查脱敏捕获（含 Settings 入口、宽窄双栏退化、Details 与更新确认页），Go 渲染回归另覆盖 `45×12` 紧凑尺寸及无色/ASCII 模式零溢出。Linux/远端实机、Unicode 15 PNG 渲染与原生终端像素截图待补。

## Sessions 停止前最后画面与 Codex Service tier（2026-11-26）

宽屏选中带有匹配快照的 Stopped 会话时，右栏沿用原有摘要头、轻分隔线和等宽裁切正文，不新增字段或额外占位行。分隔线右侧以次级灰（`value`）轻标 `Last screen · HH:MM`（跨日显示 `Jan 2 15:04`，跨年显示 `2006-01-02 15:04`），与既有的 `↑ N above`、`truncated` 串联并按右栏宽度截断；ASCII 模式同步退化为 `-` 与 `.`。快照正文保留原始安全 SGR 配色与 Unicode/CJK/emoji 对齐，`NO_COLOR` 同步去色。没有匹配快照时保持原有暗灰 `Terminal stopped`；窄屏（`100×30`、`80×24`、`60×24`）维持单栏两行列表与固定底栏，不展示预览。会话 Options 的 Execution 组在 `Reasoning` 下方新增 `Service tier`（`Inherited` / `Fast` / `Flex` / `Ultrafast`），沿用既有双栏候选、左右键快调、摘要与 Details 展示。

已在 macOS arm64 与 CNB Linux amd64 隔离真实 Herdr `0.9.5` / tmux 的 `160×45`（内层 `104×33`）、`100×30`（`56×21`）、`80×24`（`40×16`）、`60×24`（`45×15`）采集 6 帧脱敏 ANSI，macOS 捕获经仓库 Unicode 15 渲染器通过 `--check-divider` 并逐张核对 PNG；Options 四尺寸与 `48×12` 紧凑尺寸经 Go 渲染回归核对无溢出。远端 SSH 工作区与原生终端像素截图待补。

## Codex Responses 格式（2026-11-25）

新建 Codex + Magpie 的 Options 在 Execution 组显示 Responses format。宽屏候选
沿用右栏，窄屏按 Enter 打开单列候选，停靠底栏保持可见。不可用项置灰并附带文字
状态和原因。新建页显示会话格式，窄屏优先保留格式文字。

隔离 macOS 的 Herdr/tmux 外层尺寸为 160×45、100×30、80×24 和 60×24。
四个捕获画面通过 Unicode 15 重渲染，双栏与单列均可见候选、选中标记和固定底栏。
隔离弹窗回归还覆盖现有 Options 页面。Linux、远端和原生像素截图待验证。
[测试入口](../bridge/tests/README.md#responses-lite)

## Sessions Pin、Archive 与组内折叠（2026-11-25）

Pin 在所属组顶部状态圆点后显示 `📌 `（ASCII 退化为等宽 `P `），并从名称可用宽度扣除相同格宽，保证窄屏右对齐状态列与未置顶行完全对齐。组内折叠操作行 `▸ Show N more` / `▾ Show less`（ASCII 为 `>` / `v`）复用同一光标与悬浮行样式，单行显示且指示符与状态点同列、文字与会话名同列；展开后 `▾ Show less` 原位保留，下方展开项沿用原行布局与列起点，无缩进漂移。宽屏选中操作行时右栏显示分组摘要且不触发 `pane.read` RPC。底栏在深处浏览展开组时显示 `z Collapse group`（窄屏 `z Collapse`），有归档项时显示 `g Archived (N)`，60×20 窄屏仍保留 `? help`。独立 Archived 视图采用子页标题 `⚓ Harbor › Archived` 与无折叠单组列表。

已在 macOS arm64 隔离真实 Herdr `0.9.5` / tmux 的 `160×45`、`100×30`、`80×24`、`60×24` 弹窗校验展开前后列对齐、深处收起和 Archived 视图，12 帧脱敏 ANSI 捕获经仓库 Unicode 15 渲染器生成 PNG 并逐张复核。Linux/远端实机和原生终端像素截图待补。

## Codex Options 双栏编辑

弹窗至少 90 列、扣除底栏后至少 13 行时，左栏保留分组与全部字段值，右栏使用
一条分隔线展示候选及说明。浏览焦点在左栏；编辑时右栏用光标区分正在考虑的候选，
用勾号标记已选值。上方保留路径标题，操作随浏览和编辑状态切换，始终停靠底栏。
窄屏保留分组，Enter 打开单列编辑器。Inherited 保留自己的标签，Context 推荐和
高于请求窗口的提示在候选旁。

隔离 macOS Herdr/tmux 的四种外层尺寸均已实际走查，并用 Unicode 15 重渲染。
160×45 展示双栏，100×30、80×24、60×24 的实际弹窗展示单列。Linux、远端和
原生像素截图未验证。

## Sessions 彩色只读终端预览（2026-11-23）

摘要第二行仿终端提示符：收起时只留灰蓝项目末级目录名和淡紫分支，展开显示完整 Home 缩写路径，路径过长中间截断。第一行名称/Working 不动。第三行用低对比度的 `·` 串起各项，CLI 和模型末段用柔和亮色；展开补全次级色路由前缀，适用的 Profile 也用次级色。不加 `Route:` / `Profile:` 标签，放不下才续行，诊断单独放末行。展开保留预览空间；窄屏列表不额外占行。彩色 Active 状态用同尺寸实心圆，Working 保留明暗呼吸；无色或 ASCII 下继续用可区分的字形。

宽屏在 `W >= 90` 且正文至少 12 行时使用 35%/65% 左右栏；右栏展示当前 pane 的保留
ANSI 颜色、项目/CLI/Native 或 Magpie 元数据和短诊断。窄屏折叠右栏，列表保留名称、
文字状态、项目、CLI 和连接方式。预览不发送输入、不聚焦源 pane、不滚动或调整源 pane。
Working 的图标呼吸与文字扫光不依赖 RPC；`NO_COLOR`、`TERM=dumb`、ASCII 和 reduced-motion
均退化为静态可辨状态。

已通过真实 macOS Herdr/tmux 弹窗与 Unicode 15 重渲染：160/100/80/60 列和 160×20 矮窗，
含 Native、Magpie、External、Stopped、断连、快速 A→B→A 和多帧 Working。新版摘要在同一套
隔离弹窗保留收起和展开的 Unicode 15 重渲染：实际 `104×33` 时 Profile 与路由同行，诊断在其下。
Linux/远端实机、真实线上账号/provider 和原生像素截图未验证；ANSI 证据均为脱敏终端重渲染。

## 5-Tab 导航、omp 风格双栏 Settings 与 Extensions（Milestone B，2026-11-23）

顶层导航保持 5 项（`Sessions` / `Extensions` / `Connections` / `Accounts` / `Settings`），`Profiles` 归入 `Settings` 后不再占顶栏，单 Profile 时 `Sessions` / `Accounts` / `Extensions` 同步弱化 Profile 字段。

`Settings` 参照 omp 双栏视觉层级：宽屏（`>= 76` 列）左列展示可点击分区导航与 `│` 竖线（当前分区使用光标青绿 `brand` 粗体，非当前暗灰），右列当前分区亮白、非当前分区暗灰；修改未保存项使用黄色（`warn`）常驻区分；底部固定灰字（`muted`）选项说明，有未保存改动尝试离开时在其上方插入醒目红色（`bad`）`⚠ Unsaved changes` 提示；窄屏隐藏左列与竖线，保持单列紧凑对齐。

`Extensions` 复用共享 `groupBand` 分区横条、两行 Skills 条目、宽屏右侧预览和比例滚动条。窄屏使用单列，详情通过 Enter 查看。B.1 保留本地快照优先和 Harbor 内的 Skills Discover。Plugins 和 Marketplaces 各显示一行占位说明，操作提示只保留导航。当前验证尺寸和待验证项见[Extensions 交接记录](extensions-handoff.md)。

## Sessions 分组横条、语义色修复与 2 行降噪（Milestone A，2026-11-23）

Sessions 与 Accounts 共用 `(*uiPage).groupBand` 灰色分组横条（无色/ASCII 模式退化为 `── Title (N) ──`）。修复 `statusRole()` 漏掉 `Idle`/`Working`/`Done`/`Starting` 导致所有活窗口掉进黄色的缺陷：`Working` 用柔和绿（`ok`）、`Idle`/`Done` 用平静浅灰（`label`）、`Starting` 用浅蓝（`title`）、仅 `Blocked` 用琥珀黄（`warn`）、`Stopped`/`Not started`/`External`/`Unknown` 用暗灰（`muted`）。

列表项取消 2/3 行跳动，统一固定 2 行并避免底缘半裁切；告警收敛为首行短状态码，长文案收进宽屏右栏预览、窄屏单行底栏提示与 `i` Details。外部进程去掉黄色告警行，仅标低调 `External`。单 Profile 时顶部标题精简为 `⚓ Harbor`，副行隐藏 Profile 尾缀；多 Profile 时显示短 Profile 名。恢复确认页常规 `Current login and other writers: unverified.` 改用 `muted` 灰字。

已在隔离 Go 渲染/鼠标/颜色测试及 macOS arm64 真实 Herdr `0.9.5` + 原生 Codex `0.169.0` 的外层 160×45、100×30、80×24、60×24 弹窗中校验分组、配色 RGB 与对齐；Unicode 15 PNG 重渲染与 Linux/远端实机复核待补。详见[走查记录](ui-flow-audit.md#会话槽位自动跟随与-sessions-分组降噪milestone-a2026-11-23)。

## Options 说明与 Magpie 目录焦点（2026-11-20）

Options 保留七个对齐字段和固定底栏，说明跟随当前字段。Magpie 目录复用搜索框，输入光标与结果行的位置同时可见。没有匹配结果时显示一行空状态。窄窗口仍是单列，目录通过滚动保留路由提示，Ctrl+O 可从输入框切到实例选择。

Go 渲染测试覆盖 160×45、100×30、80×24、60×24 和紧凑尺寸。使用模拟实例在隔离 PTY 验证了目录焦点和键盘操作。在 macOS arm64 的隔离 Herdr/tmux 中捕获了四种尺寸的 Options，Unicode 15 重渲染中七项字段、当前说明和固定底栏均可见。

## 工作区快捷键（2026-11-20）

Settings 复用对齐字段、选中底色、搜索和固定底栏。绑定列表沿用列表光标、
悬浮和滚动条，单键编辑沿用输入框和确认、取消键。窄弹窗保留单列和主导航，
长绑定摘要可在动作列表展开。冲突显示在正在编辑的键位下方。

从 CNB 的实际 Herdr/tmux 弹窗抓取 ANSI，用 Unicode 15 重渲染外层
160×45、100×30、80×24、60×24。检查 Settings 总览、绑定列表、
输入和冲突、Sessions、Magpie 和新建会话。窄屏 Edit、Save 和 Back
保持可见，辅助操作随共享底栏换行。新建会话仍以 Project 为默认焦点。
[实测范围](ui-flow-audit.md#工作区快捷键2026-11-20)

## Accounts 原窗口切号（2026-11-20）

等待和结果复用 Accounts 的正文与底栏。等待页显示会话名和 Esc 取消，不显示滚动提示；结果页先显示保存的账号，再逐个列出受影响的窗口。默认不铺开 Codex home 或已关闭的会话。使用 Unicode 15 重渲染实际 Herdr ANSI 捕获，确认 60×24 下名称和结果换行，取消和返回均可见。四尺寸实机范围见[走查记录](ui-flow-audit.md#accounts-原窗口切号2026-11-20)。

## Accounts 未登录选项（2026-11-19）

未登录行沿用账号表的光标、悬浮和勾号，已登出时不再在 Codex 标题处另报一遍状态。未登录没有套餐或额度，不显示占位数值。确认页列出操作影响的 Profile，沿用固定底栏。检查了四种外层尺寸的实际 Herdr 弹窗和 Unicode 15 重渲染：窄屏保留完整的未登录标签和勾号，过长的邮箱仍可在详情查看。[实测范围](ui-flow-audit.md#accounts-未登录选项2026-11-19)

## Enter 恢复（#21 决定 1）

沿用确认页的配色、字段和固定底栏。单一目标显示在 Conversation 字段，两条冲突候选使用 Sessions 的光标、悬浮和两步点击规则。键位只在底栏显示，完整引用放 Details。窄屏缩短 Sessions 的动作标签，以省略号收起字段长值。60 列无色和从 160 列缩窗的实机画面均显示两条候选和底栏动作。用 Unicode 15 重渲染 ANSI，检查 Sessions、恢复和原有 Stop process 确认页的配色、字段和底栏。[走查与实测范围](ui-flow-audit.md#enter-恢复21-决定-1)

## 不停机升级 Harbor 弹窗（2026-11-19）

隔离 160×45 实际 Herdr 界面验证旧弹窗保留、重开新版、三项自定义快捷键以及 Codex 草稿。升级改变的是弹窗启动入口。实测范围见[走查记录](ui-flow-audit.md#不停机升级-harbor-弹窗2026-11-19)。

## Codex 启动选项与 Profile 默认值（2026-11-19）

Options 与 Codex defaults 共用字段、当前行底色、滚动和固定底栏。字段对齐后，60×24 的单列仍能列出全部七项；新建表单保留原有 Model、Name 和 Create。Profile 默认值的来源独立于可编辑值，避免把项目覆盖误认成保存值。

使用 Unicode 15 渲染合并版隔离 Herdr/tmux 的实际 ANSI 捕获：160×45、100×30、80×24、60×24 的新建表单和 Options，以及推理选择、输入错误、Profile 默认值和会话详情。详情同时显示下一次启动保存的 16,000 和上次运行实际报告的 11,400。80×24 的恢复目标选择仍保留独立页面和原有确认操作。运行验证范围见[走查记录](ui-flow-audit.md#codex-启动选项与-profile-默认值2026-11-19)。

## Accounts 登录被阻止（2026-11-19）

结果页沿用原有布局，先显示阻止原因，再列 Profile 和会话信息。返回保留账号行、当前登录标记和额度列。四种尺寸的实际弹窗验证见[走查记录](ui-flow-audit.md#accounts-登录被阻止2026-11-19)。

## Accounts 重开弹窗的额度刷新（2026-11-18）

缓存额度复用现有数字、进度条和重置时间的显示。无额度快照时以同一列的 `...` 表示正在刷新。检查了隔离 Herdr 四种尺寸的实际弹窗和 Unicode 15 渲染。测试范围见[走查记录](ui-flow-audit.md#accounts-重开弹窗的额度刷新2026-11-18)。

## 导航、点击和刷新（2026-11-18）

共用行样式继续显示键盘 `>`、悬浮底色和已选前景色。Accounts 刷新时保留旧额度列和进度条，新结果到达后原位更新。新增的导航提示共用两行底栏，窄屏优先显示当前动作，完整键位可从 Help 查看。Connections 删除 u 提示，Accounts 使用 n 添加登录。

实际弹窗在 160×45、100×30、80×24 和 60×24 检查 Sessions、Connections、Accounts、Profiles、Settings、新建表单、连接选择和 Help。保留合成数据的 ANSI 捕获，并通过 Unicode 15 渲染核对对齐和裁切。测试范围见[走查记录](ui-flow-audit.md#导航点击和刷新2026-11-18)。

## Codex Accounts 401（2026-12-03）

额度接口返回 401 时，两个额度列合并显示一次琥珀色 `HTTP 401`，其他行保留原列宽和余量。Details 用一个 Usage 字段展示错误和操作提示。再次刷新时，401 保持原位直到收到新结果。当前登录过期时仍保留账号行的勾选，并可用 `s` 重试。外层 160×45、100×30、80×24、60×24 实际操作与 Unicode 15 ANSI 重渲染检查了可读性，其中 60 列还检查了正在刷新时的错误行。真实账号配色与状态仍待实机验证。 [流程与验证范围](ui-flow-audit.md#codex-accounts-401-与登录续期2026-12-03)

等待提示用 Codex 分组横条右侧的共享 spinner 和 `Refreshing all quotas…`。旧额度在同一列以低强调色保留，无旧结果的行显示 `Checking…`，单行超时显示 `Timed out`。四种外层尺寸的运行中彩色帧通过 Unicode 15 渲染检查，无色模式通过同样的键盘流程。

401 行的详情入口标为 `Login help`。操作放在共用底栏，详情正文解释作用。隔离 Herdr 的四种尺寸通过 Unicode 15 渲染检查，窄屏下提示折行且当前操作可见。

请求失败的账号显示 `Request failed`，从 `Quota help` 打开带重试快捷键的详情。收到实际 HTTP 401 后，该行改显示 `HTTP 401` 和登录帮助。

## Codex 本地登出与删除确认（2026-12-06）

本地登出和删除确认沿用已有弹窗。等待转为后台复查时仍可按 Esc。若凭证写入已经开始，弹窗保留操作结果。部分删除失败显示磁盘名册、快照和 active 验证结果。

两个确认页复用 Accounts 的正文、滚动和固定底栏。先显示 Profile，再显示邮箱、workspace 和套餐。workspace 没有名称时显示其 ID。取消和确认均在底栏，Enter 默认取消。Details 的 `x Remove saved login` 与 401 的登录帮助同处共享底栏。窄屏总览缩短为 `x Remove saved`，确认按钮保留完整文案。删除结果回到名册后，其他行保留原额度的列宽和状态。

macOS arm64 的四种外层尺寸（160×45、100×30、80×24、60×24）已在原生 Go 账号池候选包上复验，通过隔离 Herdr 的脱敏 ANSI 核对确认区、底栏及结果换行。Linux 和远端视觉验收待补。 [流程与验证范围](ui-flow-audit.md#codex-本地登出与删除已保存登录2026-12-06)

## Accounts 额度（2026-11-18）

列表共用行样式。键盘位置用 `>` 和青绿色主文字。鼠标悬浮只加整行底色。已选项固定用淡紫色主文字，可与键盘和悬浮叠加。Accounts 把当前登录的 `✓` 放在邮箱右侧，与 `↻` 各占一格。

Accounts 采用 Profile 全景布局。每个客户端以横条分组，Codex 表格显示 Account、Plan、5h left 和 7d left。Account 显示邮箱本地部分的前四个字符、域名，以及已知的工作区名；详情页仍显示完整邮箱。额度数字和进度条按余量着色，20% 及以下红色，21% 至 40% 黄色，41% 及以上绿色。布局按弹窗实际可用宽度计算。工作区名按终端列宽截断。空间不足时，只有光标所在行展开完整的 Account，套餐和额度在下一行保留原列；选中的登录仍用 ✓ 标记，不会仅因选中而展开。中等宽度将灰色重置时间放在数字后面，宽屏再显示进度条。四种尺寸的实际弹窗和失败状态见 [走查记录](ui-flow-audit.md#accounts-额度2026-11-18)。

进度条的彩色填充和深灰底轨都用四分之三格高的 `▆`。5h 按本地时间显示 `12:42 PM`，7d 显示 `Nov 18 Wed 12:42 PM`。有可用卡的邮箱栏显示 `↻`，ASCII 使用 `+`。Enter 打开账号详情，字段值及续行统一对齐，窄屏收紧空行。当前登录标记保留在列表，详情保留登录过期状态。卡片区显示可用张数和已知到期日。确认页保留账号身份和兑换提示。共享快捷键栏最多两行，第二行末尾的 `...` 表示有更多快捷键，完整动作可在 `?` 查阅。四种外层尺寸的实际弹窗已捕获并经 Unicode 15 渲染。

## 启动检测修正（2026-11-18）

main 移除首次启动的 Local/Magpie 二选一与确认页。依赖齐全直接进入工作区；缺依赖时仅显示 Dependency checks，r 重查成功后继续。不会创建 Session、启动或绑定 Magpie。每个 Session 的连接选择和 Connections 的显式初始化继续使用现有流程。官方 npm Codex 解析到同一安装的原生 payload，版本、启动和 Profile 账号管理复用解析；未知包装器仍拒绝。

Linux amd64 与 macOS arm64 隔离真实 Herdr 0.9.5 / Codex 0.169.0，160×45、100×30、80×24、60×24 已验证缺 Codex、Help、安装 npm payload 后刷新进入、Sessions、新建表单、Connections 与取消 Start gateway；没有创建会话或启动网关。窄屏 Herdr 顶栏隐藏 Harbor 提示，验证使用实际工作区及 popup。ANSI 经 Unicode 15 渲染检查；这是终端重渲染，非原生像素截图。全量隔离 Go 测试及 go vet 通过。本轮未重跑真实账号、模型回合或 Conversation 恢复；历史验收范围不扩展。

基线：`0934148`，`ui/flow-audit`。初次检查时本机 main 与该 worktree 相同，执行 `git merge --ff-only main` 返回 Already up to date；用户随后确认无需寻找额外提交。

完整的已实现/部分实现/未实现清单见 [UI 走查状态表](ui-flow-audit.md#实现状态2026-11-17-更新)。下文“初次评审”的建议不代表已经落地，早先八张设计示意也不是产品截图。

## 底栏直按快捷键（2026-11-17 最新规则）

用户再次确认底栏是键位提示，不是可 Tab 选中的控件。已移除 `›…‹`，Tab 遍历仅包含输入、列表与导航，不包含保存、返回、确认等 footer 动作。Settings 的方向键/Tab 不会进入 Restore/Save/Cancel；新建表单只遍历五个字段，创建直接 `^S`。目录/连接选择的 Tab 仅切换搜索和列表。确认页直接 Enter 确认、Esc 取消，保留原有输入穿透保护；recovery setup 的 y/s/Esc 决策保留，Enter 取消。

已在四种外层尺寸（160×45、100×30、80×24、60×24）捕获 84 张新版本终端图并经 Unicode 15 渲染，核对实际 `_app` executable 哈希。Help 滚到底后第一次 Up 在四尺寸均移动。原生 Codex 门禁通过创建前取消无记录/无 tab、准备 hooks、正常退出与同一 Conversation/Native 连接精确恢复。macOS arm64 交叉构建通过，隔离 `version` 和代码签名检查通过；真实账号人工验收及跨机器网络、物理睡眠仍待验。

Help 表格与明暗规则沿用下节；本节取代历史记录中“Tab/方向键选择确认按钮”及“安全默认焦点”的描述。全量隔离回归（75.978 秒）及 `go vet` 通过；新增测试证明底栏没有焦点标记和 Tab 目标，直接快捷键仍执行原 service 操作。

## 快捷键与文档层级整改（2026-11-17）

用户指出前轮截图的底栏全部暗灰、动作/导航提示分成两套、分隔点过多，以及 Help 为亮白文字堆叠。本轮修复共享组件：Ctrl 键显示 `^S`/`^R`；可用键位亮白、说明暗灰；动作和导航提示共用一条自动换行流，不再以中点分隔或强制另起导航行。不可用项保留暗灰和文字状态；字段、列表与导航仍保留明确选中状态。

Settings、上下文 Help 与首次启动 Help 使用同一个分组 Key/Action 表格，左列明亮、右列暗灰，说明在单元格内换行，正文使用已有比例滚动条，返回快捷键固定底部。Details、Accounts 错误/说明、连接披露、目录预览与选择器说明共用标签明亮、值/段落暗灰的层级；不改变身份、确认和取消语义。

全量隔离 Go 回归通过（65.991 秒），`go vet ./...` 通过。新增检查覆盖键位/说明分别着色、Ctrl 简写、底栏合流与鼠标命中、窄屏表格宽度和滚动条。本轮截图替代上一轮相同页面的视觉证据；真实账号人工验收和现有环境覆盖仍未进行。

## 本轮续完状态（2026-11-17）

当前代码已补齐创建前 recovery 选择、子页标题、Settings/通用 Help、确认焦点与滚动、任务反馈边界、两/三行 Session 列表、异步 service 工作与颜色/ASCII 降级。保持现有深灰、青绿、淡紫和字段/输入框；未重新引入操作按钮或新增装饰框。恢复主页面仍显示会影响决定的身份与路由不确定性，长证据放 Details。

实际 Profile A/B 门禁发现只读 field 的空 ID 命中区域遮住后添加的 Profile 行，已在共享 hit 构造处修复，并回归窄/宽页鼠标选择后第一次 Enter 的目标。默认连接列表从已存值初始化，方向键和鼠标选择都清掉旧操作焦点。

最终全量 Go 回归通过（68.133 秒）；真实原生客户端配合合成提供方的 A/B 并发与跨重启精确恢复通过。最新逐项验收与缺口见 [续完记录](ui-flow-audit.md#续完实现与验收2026-11-17)。以下记录及旧设计图是历史，不应覆盖本节或被当作最终实机证据。

## 当前视觉规则：omp 参考控件与减噪

搜索框采用用户给出的空闲/聚焦样式：灰框/淡紫框、⌕、框内灰色 placeholder、真实编辑光标。Profile emoji 只保留顶层 tab。底栏统一 ⎋ / ↵ / ⇥ 显示，仍固定贴底；小窗口仅展开当前/聚焦 tab 的标题。长文档和长列表共用右侧自动比例滚动条，使用现有 Harbor 配色。

所有共享页面一起清理常驻操作说明：Accounts 总览只保留字段和账号列表；重复详情入口说明、反复提醒“怎么操作”的正文、Start/Resume 复述标题的句子删除。客户端无结果只显示一条灰色空状态；危险操作后果和跨提供方披露保留。最终隔离全量 Go 回归通过（60.732 秒），四种外层尺寸实际 Herdr 键盘流程通过。具体源码参考、验证结果及本轮证据见 [最新实现记录](ui-flow-audit.md#omp-参考控件与全页减噪2026-11-17)。以下章节含前轮实现与历史方案，不覆盖本节规则。

## 已实现：移除按钮，快捷键固定底部

根据后续用户决定，操作按钮已移除，操作只显示为底部快捷键；下面的初次评审与布局示意保留为历史依据，其中“保留按钮/操作行”的建议已被本次决定替代。

- Sessions、Profiles、Accounts、Connections、Settings、新建表单、目录与连接选择、编辑、确认和首次启动共用底部快捷键布局。短正文也不会让提示升到页面中部，长正文在底栏上方滚动。
- 窄窗口按“键位 + 操作”整体换行；状态消息不替换底栏。空间不足时显示窗口太小，并保留返回/取消提示。
- 新建表单 `Ctrl+S` 创建，Settings `Ctrl+S` 保存、`Ctrl+R` 恢复默认；字段继续用 Enter 编辑，文本输入保留普通字符。环境绑定增加 `Ctrl+Y` 明确确认。
- 新建名称使用框内灰色占位文字，输入后自动消失；重命名和 Profile 编辑复用输入框。Profiles emoji 仅在顶层导航中保留。
- Profile 的 Magpie 默认实例独立为列表，修正 Tab 焦点与 Enter 保存目标不一致；名称编辑修正 Shift+Tab 方向；列表与长文档扣除实际底栏高度。

验证：cnb 隔离环境 `GOWORK=off go test ./...` 通过（86.547 秒）；最后的文档滚动调整通过对应回归组（1.617 秒）。新增覆盖底栏贴底、宽度、文本输入、直接提交、默认实例目标、长文档滚动的测试。实际 Herdr 0.9.5 / Codex 0.169.0 / 独立 tmux 在外层 160×45、100×30、80×24、60×24 下走过页面导航、Profile 创建/选择、编辑取消、Settings 编辑/保存、重命名、详情、移除确认取消。18 张实际 ANSI 捕获用 Unicode 15 重新渲染并查看；运行资源已清理。该轮验证不包含真实账号登录和真实模型调用。

本次占位文字与图标调整：相关 Go 回归组通过（1.977 秒）；实际隔离 Herdr/tmux 验证空输入显示占位文字、输入后隐藏、清空后重新显示，以及 60 列输入框和 Profiles 图标。

## 续改当前状态（2026-11-17）

本轮实际修改代码：Accounts/Profiles 改用既有字段、分区和选中配色，账号空状态有明确添加入口，完整路径/详细错误移入 i Details；修复调用 Profile/Settings 后的返回上下文、确认取消焦点、More 键盘焦点、搜索 Esc 分层和共享滚动越界；去掉目录列表后重复路径。窄屏导航保留 emoji 和文字，Connections/Accounts 使用短标签。Review/Working 不再显示内部 query-resume 名称。成功消息离开任务清除，错误说明在 Details/帮助往返时保留。

杂乱检查：未增加边框层数；保留 Herdr popup 与必要输入框；删除目录列表后的第三份路径和重复预览；Accounts 总览不再按普通命令输出整段路径与说明。正文空间继续扣除底栏实际换行高度，尺寸不足沿用 Terminal too small。Settings/新建表单及危险确认默认焦点保留。

验证：共享布局版本全量隔离 Go 回归通过（88.493 秒）；最后两处视觉/空结果提示调整后的相关回归通过。已用 Unicode 15 renderer 查看实际带色捕获，未使用旧设计稿作为成果。

已实际走四种外层尺寸及上下文返回、空状态、错误详情、编辑/取消、搜索无结果和缩放。具体验证、剩余工作及证据类型见 [续改记录](ui-flow-audit.md#续改实现记录2026-11-17)。早先示意继续仅作为历史方案；本轮未新增设计图。

## 初次评审（实现前）

结论：保留当前配色、emoji、字段对齐、选中背景和按钮样式，统一页面结构。现在的问题是同一套视觉元素没有共同的摆放规则：新页面退化为普通文本，旧页面本身也存在动作区和提示区漂移。只修某个按钮的颜色或间距，会继续产生例外。

## 对照依据

重新查看了上轮真实 cnb/tmux/Herdr 操作保存的带色 ANSI，将其用仓库 `render_terminal.cjs` 和 Unicode 15 grapheme provider 渲染为 13 张图片，并逐张查看。包括 Settings、Profiles、Accounts、新建、名称编辑、重命名、恢复确认、Magpie 确认、目录选择。

这是**实际终端捕获的再渲染**，保留原来的位置与 ANSI 样式；不是新一轮实际运行，也不是原终端字体的像素截图。四类页面另画了 100×30 / 60×20 共八张设计示意，明确与当前页面区分。

参考本仓库 UI 历史及本地原风格约定：保留 Bubble Tea、Harbor emoji、深灰底、青绿品牌/主按钮、淡紫分区与导航、浅蓝标题、灰色次信息、选择背景；不引入新主题或额外装饰框。历史实现已经有不一致，不能把所有异常都归因于最近新增功能。

## 视觉上具体哪里怪

| 位置 | 当前画面 | 视觉问题 | 调整 |
| --- | --- | --- | --- |
| Profiles | 标题、导航、Current、两段解释、列表、五个按钮、说明与键位紧挨在顶部；下面几乎全空 | 所有文字同等亮度，缺少内容分组；按钮像正文的一部分；底部提示不在底部 | 用原 field/list 样式呈现 Profile；选中项摘要分组；动作区与键位固定在底部；共享说明降低为次信息 |
| Accounts | `Profile:`、完整 Codex home、`Login:`和多段长说明全部是白色普通文本 | 页面像命令输出，不像原来的设置界面；路径比登录状态更抢眼；没有明确账号空状态 | Profile/Login 做对齐字段；Saved logins 做分区；无账号时显示清楚空状态；完整路径与额外说明放 Details，关键作用范围仍在主页面 |
| Accounts 底部 | 六个按钮，下一行完整复述六个按钮，再一行移动说明，后两行还带 bullet | 三次解释相近操作；主动作和辅助动作权重不分 | 主动作随状态变化；无已存登录时 Add login 为主；保留必要次操作，长尾放 More；底部只有一行当前上下文键位 |
| 新建名称 vs Rename | 名称编辑的 Apply/Cancel 靠上；Rename 按钮贴底，提示却在按钮上面 | 同一类任务出现两套空间结构；切页时视线要重新找按钮；Rename 多出的 `│ > ... │` 像临时拼接 | 复用同一个字段编辑壳：标题、字段、简短解释，底部动作与键位；不要拼额外的文字边框 |
| 会话确认 vs Magpie 确认 | 前者主按钮/Details/Cancel 竖排靠上；后者 Cancel/Confirm 横排贴底 | 同是确认页却改变按钮位置、顺序、排法；大窗口中会话确认看起来像窄屏降级版 | 同一个确认壳；宽屏横排主动作、Details、Cancel，窄屏按实际宽度换行；保留按风险设置的默认焦点 |
| 新建表单 | 五行字段之后立即是 Create/Cancel 和键位；剩余空间全空 | 内容本身紧凑合理，但动作/提示与其他页面不在同一位置；长 Model 说明挤在单行值里 | 保留五行字段；操作固定；Model 值只显示选择结果，配置来源解释移到次说明/详情 |
| Settings | 三个字段每项后加两行空白；底部操作区后还有三行空白；编辑时按钮又跳回中部 | 间距取决于高度阈值而非内容关系；进入编辑时动作区大幅跳动 | 字段间最多一行；底部区按实际高度计算；查看/编辑/保存共用同一锚点，删除手写 `height-6` 留白补丁 |
| 目录选择 | 搜索、scope、键位、Use/Cancel、一排 Browse/Recursive/Known、一排 Retry/Preview，然后才是目录；路径重复 | 开始选文件夹前先看了八九行工具条；Use 和 Retry 等动作混在一起；列表成了附属物 | 顶部只留标题、搜索、范围；候选列表为主；选中路径/预览显示一次；Use/Cancel 留底部，其他操作按焦点在一行 hints 或 More 呈现 |
| Details 入口 | 有独立按钮、底部消息旁的按钮、新建页的 `!`、Settings 的 `i`；有的始终存在 | 同样的含义长出不同形态，还会和状态行混在一起 | 对象详情用同一普通次按钮；消息详情只在消息确实被截断时出现；快捷键与可见标签对应 |
| 标题 | `HARBOR` / `Harbor`、有/无锚点、子页突然换浅蓝粗体、`Review query-resume` 内部名 | 用户难判断现在是新页面、子任务还是报错 | 顶层统一品牌标题+导航；子任务用统一路径/标题，用户文案如 Resume conversation；emoji 位置固定，不随页面随机切换 |

具体源码：`app_profiles.go:57` 起使用 plain `p.line` 并在内容后直接追加动作；`app_accounts_ui.go:28` 起使用长文本流；`app_review_ui.go:101` 逐项调用 `p.button`，宽屏也强制竖排；`app_secondary_ui.go:79` 先 hints 再 buttons；`app_new_ui.go:78`、`:128` 直接随内容放动作；`app_settings.go:341` 每字段加两行、`:356` 手工填空；`app_directory.go:396` 起连续三排按钮。这些是不同摆放机制，复用颜色并没有统一布局。

## 统一后的摆放规则

1. **标题/导航固定顶部。** 顶层页面共享同一标题高度、导航样式与间距；子任务不重复整套顶层导航。导航窄屏先缩短文字，必要时显示当前项及可切换提示，避免五个标签挤成不可预测的两三行。原 emoji 保留；示意稿的文字标签只是布局简写。
2. **正文只放任务内容。** 普通字段采用同一 label/value 列；同一角色使用同一颜色。说明为灰色，分区为淡紫，状态用明确文字；不把注意事项、路径、当前状态全部渲染成一样的白色正文。
3. **状态、动作、键位有固定顺序。** 正文下方预留消息行；再一排动作；最后一行键位。无消息时空着，不用重复说明填满。所有页面最后一行确实是最后一行，不能再靠 padding 留出几行死区。
4. **主动作与上下文一致。** 只有一个青绿主按钮；当前没有可选账号时主操作是 Add login，而不是 Select saved login。危险操作保留明确动词和安全默认焦点，不仅靠颜色区别。宽度不足先折叠长尾动作，再堆叠必要按钮。
5. **键位栏不是第二套按钮区。** 显示当前焦点最需要的动作，不复述整页所有按钮；统一为 `Tab focus  Enter ...  Esc ...  ? help` 的键/说明层级。输入时改为编辑提示，实际不能滚动时不出现 `↑↓ scroll`。更多键位进 Help，不能为了压缩把真实能力变成隐藏操作。
6. **一类任务一个页面壳。** Profile 新建/重命名、会话新建名称/重命名共享编辑壳；Session/Magpie 确认共享确认壳；目录、客户端、实例、模型共用 picker 的搜索/列表/说明/操作结构。内容可以不同，按钮和提示不应随之换位置。

对 footer 的示意，宽度是**弹窗内部可用尺寸**，不是外层终端：

```text
100 columns                               60 columns
HARBOR / Accounts                         HARBOR / Accounts
Sessions Connections [Accounts] ...       Sessions ... [Accounts] ...

  Profile      Default                      Profile      Default
  Login        Not signed in                Login        Not signed in

Saved logins                              Saved logins
No saved logins in this Profile.           No saved logins in this Profile.
Add a login to sign in.                    Add a login to sign in.
...
[reserved status line]                    [reserved status line]
Add login  Profile  Details  Back          Add login  Profile  Details  Back
Tab focus  Enter action  ...  ? help       Tab focus  Enter action ... ? help
```

在 80×24 外层窗口中要按真实 Herdr popup 的更小空间重新分配；60 列 split 下保持单列，先隐藏预览与长说明，再减少次要操作。再小到无法同时显示一个可操作列表项与必要返回动作时，明确显示最小尺寸提示。不能继续靠截断整页保命。

## 可数的杂乱

- 当前实际边框深度为 Herdr popup + Harbor 搜索框两层；不是所有页面都需要再加一个框。正文不增加卡片或分区框。
- Accounts 在窄屏会将六个按钮堆成六行，再加两行说明，占至少八行。应把顶层动作控制在一至两行，键位一行；其余保留键盘可达的 More/Help。
- Sessions 80×24 的合成全屏布局，固定 chrome 已占 9/24 行；真实 popup 更窄时导航换行进一步挤压。优先减少三行搜索框、两行重复提示和空 attention 行，不减少会话身份信息。
- 目录路径在一个选中项场景显示两次，来源还串成 `form directory / current pane / launch...`。合并来源为次信息，完整路径只在选中摘要显示一次。
- Profile `Current:` 与行内 `selected` 都表示已应用 Profile；列表的 `›` 则表示当前考虑项。应改成作用明确的 Current 标签与行选中背景，不用三种词/标记混叫“选中”。
- `●` 在所有会话状态行重复，不应再追加额外状态图标；保留状态文字与语义色。选择箭头和选中背景保留，前者保证无颜色可识别。

## 推荐改动顺序与验证

第一批先统一 footer、编辑壳、确认壳，同时修复返回后的焦点；第二批将 Profiles/Accounts 接回字段/列表/分区组件，并把 Profile default 独立为 picker；第三批收敛目录和其他 picker 的工具区、空状态及提示。保留目前有效的配色和安全确认，不重写业务规则。

初次评审阶段只有视觉检查和布局设计；后续实现与验证见本文顶部。13 张当前页面图片用于观察，8 张布局示意用于明确方向；示意中的 `? help`、More、状态相关主按钮都需要后续真实实现和输入测试，不能当作已有功能。实现后重新运行隔离 Go 测试、真实 cnb/tmux/Herdr 点击与键位、实际 popup 尺寸截图；尤其检查 footer 几何与 mouse hit、焦点、长路径、NO_COLOR 和窗口缩放。
