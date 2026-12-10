# Agent Harbor Extensions 重构规格书（Skills · Hooks · MCP · Plugins · Rules/Agents）

- **状态**：经 `/grill-me` 全量决策对齐，待审阅确认后在独立 Git worktree 分阶段实施
- **基线版本**：`main`（`bfadc57` / `v0.1.0-dev.17`）
- **实测底层前提**：Codex CLI `0.172.0`、Antigravity CLI (`agy`) `1.5.17`、随包候选 Herdr `0.9.5`、随包候选 Magpie `0.1.4786-harbor-dev`
- **关联文档**：取代 [extensions-handoff.md](extensions-handoff.md) 中的占位过渡态与 [step2-session-assets-ui-spec.md](step2-session-assets-ui-spec.md) 的 Milestone B 扩展章节；术语遵循 [glossary.md](glossary.md)，隔离与交互遵循 [profile-contract.md](profile-contract.md) 及 [agents/tui.md](agents/tui.md)。

---

## 1. 核心设计决策总览（Single Source of Truth）

| 编号 | 决策主题 | 已敲定方案 |
|---|---|---|
| D1 | 顶层纳管分类 | 二级导航横条固定 5 栏：**`1 Skills` · `2 Hooks` · `3 MCP Servers` · `4 Plugins` · `5 Instructions & Agents`**。`5 Instructions & Agents` 提供浏览、创建和外部编辑。 |
| D2 | 客户端覆盖边界 | 本期支持 **`Shared (~/.agents)`**、**`Codex`（各隔离/既有 Profile）** 与 **`Antigravity (agy)`（共享环境）**，并支持叠加**项目目录**。**Claude Code 仅支持 Plugins 分栏**：绑定已注册 Claude Profile 的 user scope，不叠加项目，其余分栏没有 Claude 环境。 |
| D3 | 作用域与页面布局（方案 A） | 页面顶部放置紧凑「**环境切换（`Env`）+ 项目目录切换（`Project`）**」与「**二级五栏横条**（`Tab`/`Shift+Tab` 或数字 `1`–`5` 切换，保留顶栏 `←→/hl` 给主 Tab）」；下方采用 Harbor 标准**左列表 │ 右实时预览**双栏布局（`<90` 列窄屏自动收为单栏，按 `Enter` 看详情）。全局/Profile 与项目级配置均可读写，新增资产默认落全局，可选落当前项目。 |
| D4 | `1 Skills` 与内置技能拆分 | 目录搜索走 `skills.sh` JSON 接口；安装/更新/卸载**优先由纯 Go 直接拉取 Git/压缩包并安全落盘**（零 Node 强依赖，后台异步流式反馈，告别 `tea.ExecProcess` 闪退清屏；兼容已有 `skills` CLI）；支持单边全局目录（如仅在 `~/.gemini/config/skills`）一键软链共享至 `~/.agents/skills`。Harbor 内置 `agent-harbor` 技能拆分为**精简主 `SKILL.md` + `references/` 按需子文档**，并在主文件中立死「同客户端优先内置子代理、跨客户端或切异构路由/独立窗格才调 `ah new --pane`」的分流规则。 |
| D5 | `2 Hooks` 三层能力与 Herdr 分工 | 分为三组：① **Harbor & Herdr 系统桥接（置顶）**：检查并一键修复 Herdr 恢复身份 Hook、Harbor StatusLine 桥接，以及直接对接 **Herdr 原生 `[ui.toast]` 与 `[ui.sound]`** 通知配置（复用其焦点免打扰、`prefix+o` 跳转与 SSH 远端穿透）；② **客户端原生 `hooks.json`**：查看、脚本路径/权限检查、`Space` 开关、`t` 喂合成 JSON 试跑校验输出、内置模板与 `e` 调 `$EDITOR`；③ **Harbor 外层状态脚本钩子**：只负责 Herdr 原生未覆盖的「`Idle` / `Blocked` / `Exited` 自定义脚本 / Webhook 回调」，带焦点与耗时防打扰过滤。 |
| D6 | `3 MCP Servers` 管理深度 | 纯 Go 按各环境原配置文件读写（Codex `config.toml` `[mcp_servers.*]` 过滤内部 statusline 桩；AGY `mcp_config.json`），右栏对 `env` 明文值做脱敏展示并校验本地 `command` 可执行性；支持 `Space` 启停、`a` 添加、`x` 移除、`e` `$EDITOR`、**`t` 轻量 `initialize` + `tools/list` 握手探测**，以及 **`y` 显式单向复制到另一环境**（默认剥离内联密钥，绝不复制 OAuth 登录态）。 |
| D7 | `4 Plugins` 拆包与目录流 | 主列表仅展示当前环境**已装插件**，右栏解析清单透视列出包内包含的 `Skills / Hooks / MCP / Rules`；AGY 支持 `Space` 原生启停（`enable/disable`），Codex 走 `add/remove`；按 **`d` 进真实可安装目录**（兼容 Codex `0.172+` 字段与双形态 `source`，分离处理 stdout 与 stderr `401` 未登录提示，不造假预设市场），按 **`m` 管理 Git/本地市场源**，多 Codex Profile 支持 **`y` 声明式增量清单同步**。 |
| D8 | CLI 配套与实施编排 | CLI 保持 `ah skill` 兼容，新增 `ah skill sync` 与 `ah ext status/list --json` 供脚本及自动化验收调用。规格确认后在独立 Git worktree 按里程碑推进，利用子代理对无文件重叠的后端适配模块并行开发、UI 与核心锁逻辑串行集成。 |

---

## 2. 不可破坏的既有契约与红线

1. **Profile 强隔离与跨进程锁（[profile-contract.md](profile-contract.md)）**：
   - 所有针对 Codex Profile 的检查走 `WithProfileClient(..., profileInspect, ...)`，所有配置写操作走 `WithProfileClient(..., profileConfig, ...)` 并在写入后对隔离 Profile 复跑 `validateProfilePolicy`。
   - 异步 UI 消息一律携带发起时的 `(generation, scope, category)`，丢弃过期或跨环境切换后的迟到结果（扩展版 `ValidateProfileResult`）。
   - 修改共享既有环境（`Existing environment` 或 `Antigravity` 全局配置）时，破坏性删除或覆盖前需明确披露影响范围。
2. **Herdr 配置升级识别不变量（`bridge/settings.go` & `bridge/popup_upgrade.go`）**：
   - 托管工作区的 `herdr/config/herdr.toml` 由 `configWithShortcuts(bin, preferences)` 确定性生成，且升级时经 `recognizedHerdrConfig` 逐字节比对校验。
   - **严禁在 `Extensions` 中绕过 `shortcutPreferences` 直接拼改 `herdr.toml`**。Herdr 原生 `[ui.toast]` 与 `[ui.sound]` 的配置项必须作为 `omitempty` 可选字段纳入 `shortcutPreferences`（`shortcuts.json`），复用 `checkHerdrConfig` → 备份日志 → 原子写入 → `reloadShortcuts`（`herdr server reload-config`）闭环，确保在线升级（`popup_upgrade.go`）100% 兼容识别。
3. **零凭据泄露与脱敏红线**：
   - MCP 配置右栏预览与 `ah ext list --json` 默认将 `env` 字典的值掩码为 `••••••`（仅展示键名）；日志、测试夹具与外层事件钩子载荷严禁包含 API Key、OAuth Token 或对话正文。
   - 跨 Profile / 跨客户端同步或复制插件与 MCP 时，只重放声明式来源与非敏感参数，严禁拷贝 `auth.json`、系统 Keychain、MCP OAuth 缓存或创建跨隔离根目录的软链。
4. **并行分支无冲突边界**：
   - Plugins 适配不修改 `onboarding.go` / `launch.go` 中的 Claude 分支；扩展服务接口按 `clientKind` 分发，未接入客户端返回清晰的 `unsupported` 能力描述。
5. **TUI 一致性契约（[agents/tui.md](agents/tui.md)）**：
   - 复用 `uiPage`、`groupBand`、搜索框、比例滚动条与最多两行底栏快捷键；顶栏左右键 `←→ / hl` 始终留给 5 个主 Tab 切换；通过外层 `160×45`、`100×30`、`80×24`、`60×24` 及 `NO_COLOR` / `AGENT_HARBOR_ASCII=1` 实机渲染校验。

---

## 3. 统一作用域模型与页面骨架

### 3.1 作用域定义（`bridge/extensions_model.go`）

```go
type extensionCategory string

const (
	extCatSkills  extensionCategory = "skills"
	extCatHooks   extensionCategory = "hooks"
	extCatMCP     extensionCategory = "mcp"
	extCatPlugins extensionCategory = "plugins"
	extCatRules   extensionCategory = "rules"
)

type extensionEnvKind string

const (
	extEnvShared extensionEnvKind = "shared" // ~/.agents 跨客户端共享池
	extEnvCodex  extensionEnvKind = "codex"  // 绑定具体 Codex Profile
	extEnvClaude extensionEnvKind = "claude" // 仅 4 Plugins，绑定具体 Claude Profile
	extEnvAGY    extensionEnvKind = "agy"    // 绑定共享 Antigravity 环境
)

type extensionScope struct {
	EnvKind    extensionEnvKind
	Binding    *profileBinding // EnvKind == codex / claude 或 agy 时非空
	ProjectDir string          // 空字符串表示「纯全局（Global only）」，非空表示叠加该仓库目录
}
```

**默认作用域初始化规则**：
1. 若从某个已匹配会话的 Herdr pane 打开弹窗：默认选中该会话对应的客户端环境（`Codex · <Profile>` 或 `Antigravity`），并将 `ProjectDir` 设为该会话的 `WorkingDirectory`。
2. 若无匹配会话：默认选中 `activeProfile` 对应的环境（此时若 `activeProfile` 是 `agy` 也直接正常进入 `Antigravity` 视图，**彻底移除旧版 `errExtensionsCodexOnly` 报错拦截**）；`ProjectDir` 取最近活跃会话目录或留空（纯全局）。
3. 按 `e` 切换 `Env`（`Shared` / 各 `Codex Profile` / `Antigravity`；在 Plugins 中也可选各 `Claude Profile`）；按 `w` 切换 `Project`（`当前项目目录` ↔ `None (Global only)` ↔ 选择其他项目目录，复用项目选择器）。

### 3.2 界面布局（方案 A）与导航键位

#### 宽屏布局（`width >= 90`，双栏 48% / 52%）

```text
 ⚓ Harbor
  🚢 Sessions  [🧩 Extensions]  🐦 Connections  👤 Accounts  ⚙ Settings
  Env: ‹ Codex · Default ›   Project: ‹ agent-harbor-workspace ›             (e env · w dir)
  [1 Skills 12]   2 Hooks 5   3 MCP Servers 3   4 Plugins 2   5 Instructions & Agents        (Tab / 1-5)
 ╭────────────────────────────────────────────────────────────────────────────────────────────╮
 │ ⌕ Filter installed skills…                                                                 │
 ╰────────────────────────────────────────────────────────────────────────────────────────────╯
  Built-in                                1  │ agent-harbor · ● Update available
 > agent-harbor                  Update ↑    │ Status     Installed (bundled update ready)
   Harbor CLI & cross-client orchestration   │ Location   ~/.agents/skills/agent-harbor
                                             │ Structure  SKILL.md + 4 references/*.md
  Installed Skills                       11  │ Visibility Codex (Enabled) · AGY (Visible)
   code-review                    AGY only   │
   Standards + spec parallel branch review   │ Launch and coordinate Agent Harbor (`ah`)
   tui-design                      Enabled   │ sessions across clients when cross-CLI or
   Terminal UI layout, keymaps & visual QA   │ isolated routing is needed…
   legacy-helper                  Disabled   │
   Project skill (.agents/skills)            │ Press u to sync bundled skill + references.

 ↵ Details  Space Toggle  d Discover  a Add  u Update  x Remove  e Env  w Dir  r Refresh
 ↑↓/jk select · Tab/1-5 category · ←→/hl tabs · / filter · ? help
```

#### 窄屏保底布局（`60×24` / `< 90` 列）
- 作用域压成紧凑单行：`Env: Codex·Default · Dir: agent-harbor`（`60` 列自动截断目录基名）。
- 分类横条自适应紧凑标签：`[1 Skills] 2 Hooks 3 MCP 4 Plugins 5 Rules`。
- 主体收为单栏紧凑双行列表，隐藏右栏预览，按 `Enter` 打开完整 `Details` 子页，`Esc` 原位返回。

#### 统一交互与后台任务流
- **分类切换**：`Tab` / `Shift+Tab` 或数字键 `1`–`5`（搜索框聚焦输入时数字键作为普通字符输入，绝不误跳）。
- **按需懒加载**：打开 `Extensions` 仅加载当前激活分类的快照；切到另一分类时才首次触发该分类读取，结果按 `(scope, category)` 缓存 30 秒，`r` 强制重扫当前分类。
- **异步操作面板（替代 `tea.ExecProcess` 清屏交接）**：
  - 所有非交互式外部调用（纯 Go 拉取 Git Skill、`codex plugin add/remove`、`agy plugin install`、Hook 试跑 `t`、MCP 握手探测 `t`）均在 Harbor 内部异步执行，捕获 `stdout`、`stderr`、退出码与耗时；
  - 耗时安装操作在右栏/底部状态条流式展示阶段进度，列表光标、过滤词与搜索结果保持不动；失败时将脱敏后的真实报错保留在页面和 `Details` 中；
  - 仅在用户按 `e` 调用 `$EDITOR` 编辑原文件，或某个命令明确要求终端交互登录时才使用 `tea.ExecProcess` 并在返回后恢复鼠标模式与重扫快照。

---

## 4. 各分栏详细规格

### 4.1 `1 Skills`：纯 Go 资产管理、跨客户端联通与渐进式内置技能

#### 1. 扫描源、层级归属与跨客户端可见性
按选定 `Scope` 纯 Go 扫描以下目录（读取 `<dir>/<skill>/SKILL.md` 的 YAML frontmatter，限制单文件读取上限 64KB，按 `EvalSymlinks` 真实路径归一化去重）：
1. **Harbor 内置项（置顶 `Built-in` 组）**：二进制内嵌的 `agent-harbor` 技能包，计算内嵌目录树 SHA-256 与本机 `~/.agents/skills/agent-harbor/.harbor-skill.json`（或实际文件哈希）对比，状态显示 `Not installed` / `Update ↑` / `Up to date`。
2. **项目级（当 `ProjectDir != ""` 时）**：`<ProjectDir>/.agents/skills/*/SKILL.md`（Scope 标为 `project`）。
3. **全局共享池**：`~/.agents/skills/*/SKILL.md`（Codex 与 AGY 均原生识别，Scope 标为 `shared`）。
4. **客户端专属全局目录**：
   - Codex Profile：`$CODEX_HOME/skills/*/SKILL.md`（若软链指向 `~/.agents/skills` 则归并至 `shared`）；同时后台异步合并 `skills/list` RPC 补充项（RPC 失败不阻塞本地列表）。
   - Antigravity：`~/.gemini/config/skills/*/SKILL.md`。
   - **单边可见性提示與一键共享**：在 `Shared` 视图（或右栏 `Visibility` 字段）标明每个全局技能对 `Codex` 和 `AGY` 的可见状态。对于仅存在于 `~/.gemini/config/skills/<name>`（Codex 不可见）或仅存在于单个 `$CODEX_HOME/skills/<name>` 的技能，提供 `s`（`Share to ~/.agents/skills`）创建软链或迁入共享池，消除双端割裂。

#### 2. 启停开关（`Space`）
- **`Env == Codex · <Profile>`**：在 `WithProfileClient(..., profileConfig, ...)` 锁内，优先调用 App Server `skills/config/write` 写入当前 Profile `$CODEX_HOME/config.toml` 的 `[[skills.config]]`，失败走无损 TOML 回退写入（`writeCodexSkillConfigFallback`），绝不触碰 `~/.agents/skills` 源文件，不影响其他 Profile 或 AGY。
- **`Env == Antigravity`**：
  - 若技能来自 `~/.gemini/config/skills/<name>` 且为指向 `~/.agents/skills/<name>` 的软链，可切换移除/恢复该软链；
  - 若技能直接位于 `~/.agents/skills/`（AGY 自动全局发现且上游无单技能配置开关），UI 诚实显示 `Active (auto-discovered)` 并在右栏说明「AGY 自动加载 `~/.agents/skills` 下的技能；如需仅在部分环境停用，可按 `x` 移除或移出共享池」，不伪造无效开关。

#### 3. 纯 Go 搜索、安装、更新与卸载
- **目录搜索（`d` Discover）**：请求 `https://skills.sh/api/search?q=...&limit=50`（支持 `AGENT_HARBOR_SKILLS_API_URL` 覆盖供离线测试），页内列表展示名称、来源仓库、安装量与已装标记。
- **纯 Go 安装器（`a` Add / Discover 内 `a` Install）**：
  - 支持输入：`owner/repo`、完整 Git HTTPS/SSH URL、`owner/repo --skill <subname>`、或本地绝对/相对目录路径；
  - 新增时可选目标位置：**`Global (~/.agents/skills)`（默认）** 或 **`Current Project (<ProjectDir>/.agents/skills)`**；
  - 执行流程（纯 Go，零 Node 依赖）：
    1. 本地路径：校验包含合法 `SKILL.md` 后通过 `os.OpenRoot` 安全复制到目标目录；
    2. Git 源：在私有临时目录执行 `git clone --depth 1 -- <url>`（若环境无 `git` 且为 GitHub 源，回退下载 GitHub tarball 流式解压），定位根或指定 `<skill>` 子目录下的 `SKILL.md`；
    3. 严格通过 `os.OpenRoot` 校验无 `..` 路径穿越、无逃逸软链与设备文件后，原子替换到目标 `<skillsRoot>/<skillName>/`；
    4. 写入轻量来源元数据 `.harbor-skill.json`（记录 `source_url`、`subpath`、`commit_or_hash`、`installed_at`，模式 `0644`），供后续按 `u` 一键拉取远端最新提交更新；若本机装有 `skills` CLI，保留可选兼容但不强依赖。
- **卸载（`x` Remove）**：经统一确认页（明确显示将删除的实际路径及是否影响共享 `~/.agents/skills`）后移除对应目录，并清理当前 Profile 中残留的失效软链。

#### 4. 内置 `agent-harbor` 技能渐进式拆分设计（`bridge/skills/agent-harbor/`）
用 `//go:embed` 内嵌整个目录树，将原先 253 行 / 18KB 的单文件拆分为 **1 个精简主文件 + 4 个按需参考文件**：

```text
bridge/skills/agent-harbor/
├── SKILL.md                          # ≤ 80 行：角色边界、子代理分流铁律、快速发现命令、按需阅读索引
└── references/
    ├── codex-and-magpie.md           # Codex Native / Magpie 路由、Responses Lite 与全部 Codex 启动参数
    ├── antigravity-cli.md            # AGY Native-only 红线、模型后缀联动、recovery-setup 与启动参数
    ├── herdr-panes-and-messaging.md  # 分屏/后台 Tab 布局、agent prompt/read、send-keys 中断与多窗协同
    └── edit-resume-and-stop.md       # ah edit (--restart)、ah resume --pane、ah stop-session 与安全边界
```

**主 `SKILL.md` 顶部强制写入的子代理分流铁律**：
1. **同客户端常规委派优先内置子代理**：当需要在同一客户端、同一连接与权限配置下并行拆分子任务时（例如 AGY 调 AGY、Codex 调同配置 Codex），**必须优先使用当前客户端原生的内置子代理工具**（直接获取结构化返回，避免终端抓屏截断与多余进程开销），**不要**调用 `ah new --pane`，除非用户明确要求。
2. **仅在以下三类场景使用 `agent-harbor`（`ah new --pane`）**：
   - **跨客户端协作 / 交叉审阅**（如在 AGY 中拉起 Codex 审阅代码，或在 Codex 中拉起 AGY）；
   - **同客户端但需切换独立路由或隔离环境**（如从 Native Codex 拉起走特定 **Magpie 模型/路由组** 或 **另一隔离 Profile / 沙盒级别** 的 Codex 会话）；
   - **用户明确要求创建可见的独立 Herdr 分屏或后台长驻终端会话**以便人工观察、接管或保留独立恢复记录。

---

### 4.2 `2 Hooks`：系统桥接体检、原生 `hooks.json` 管测与外层脚本钩子

页面分为三个清晰的 `groupBand` 分区：

#### 分区 1：`Harbor & Herdr System Bridges`（置顶，状态一目了然 + 一键修复）
1. **`Herdr Identity Hook`（对话恢复身份钩子）**：
   - `Env == Codex`：实时检查绑定 Profile 下的 `herdr integration status`（`codex: current`）与 `$CODEX_HOME/config.toml` 的 `features.hooks`。显示 `Ready` / `Not installed` / `Disabled in config.toml`；按 `Enter` 或 `f`（Fix）在 Profile 锁内执行 `herdr integration install codex` 并开启 `features.hooks = true`（右栏如实说明首次打开 Codex 时仍由用户在 Codex 内确认信任）。
   - `Env == Antigravity`：实时检查 `~/.gemini/config/hooks.json` 的 `Herdr.PreInvocation` 条目、脚本文件完整性及 `PATH` 上的 `python3`。缺失或损坏时按 `f` 一键重装（缺 `python3` 时明确提示安装 Python 3）。
2. **`Harbor StatusLine Bridge`（状态栏遥测桥接）**：
   - `Env == Codex`：对选定 Profile 使用与会话启动相同的检查，报告 Codex `0.174.0+`、`tui_extensions_statusline` 和 Harbor 回调的具体失败原因。仅隔离 Profile 缺少 `agent_harbor_statusline` MCP transport 桩时可执行 `Repair`，写入默认禁用的桩。Existing Profile 由本次启动注入配置，`Inherit` 会话使用该 Profile 原有底栏配置。
   - `Env == Antigravity`：显示 `_agy-statusline` 桥接就绪态；若检测到用户 `settings.json` 配有自定义 `statusLine.command`，在右栏清晰列出链式透传目标命令及该脚本是否存在。
3. **`Herdr Workspace Notifications`（对接 Herdr 原生通知配置）**：
   - 直接读取并展示当前托管工作区 `shortcuts.json` / `herdr.toml` 中的原生通知状态：
     - `Toast delivery`：`off`（默认） / `herdr`（工作区内弹窗，支持 `prefix+o` 跳回目标窗格） / `terminal` / `system`（系统级通知，支持 SSH 远端穿透回本地客户端，且自带活跃 Tab 聚焦免打扰）；
     - `Toast delay`：`0s / 3s / 5s / 10s`；
     - `Notification sound`：`off / on`（对应 `[ui.sound] enabled`）。
   - 按 `Space` 或 `Enter` 切换选项，底层统一走 `shortcutPreferences` 扩展字段 → `checkHerdrConfig` 校验 → 原子落盘 → `herdr --session agent-harbor server reload-config` 即时热生效。

#### 分区 2：`Client Lifecycle Hooks`（客户端原生 `hooks.json` 管理与试跑）
1. **解析范围（纯 Go）**：
   - **Antigravity**：全局 `~/.gemini/config/hooks.json`、项目 `<ProjectDir>/.agents/hooks.json` 与 `<ProjectDir>/.gemini/hooks.json`（自动隐藏已归入分区 1 的 `Herdr` 系统条目，避免重复误删），外加已启用插件目录下的 `<plugin>/hooks.json`（标为 `Plugin:<name>` 只读）。
   - **Codex**：`$CODEX_HOME/hooks.json` 与 `<ProjectDir>/.codex/hooks.json`（同样识别并保护 Herdr 官方恢复条目）。
2. **静态健康检查**：对每条 `type: "command"` 钩子解析其可执行脚本路径（相对于 `hooks.json` 所在目录或 `~` / `PATH`），若文件不存在或无执行权限，直接在列表挂紧凑 `Warn` 徽章并在右栏指出具体缺失路径。
3. **操作能力**：
   - **`Space` 启停开关**：AGY 直接切换命名钩子对象的 `"enabled": true/false` 并无损保留其余 JSON 字段；插件自带钩子提示去 `4 Plugins` 切换所属插件。
   - **`t` 一键试跑校验（Dry-Run）**：按钩子声明的事件类型（`PreToolUse` / `PostToolUse` / `SessionStart` / `PreInvocation` / `Stop` 等），在目标客户端绑定环境下以 **5 秒超时**向命令 `stdin` 喂入符合该客户端规范的合成测试载荷（如 AGY protojson `camelCase` 样例），捕获退出码、耗时、`stdout` 与 `stderr`，并在右栏验证 `stdout` 是否为合法 JSON 及返回字段（如 `decision`、`injectSteps`、`terminationBehavior`）是否符合契约。
   - **`a` 从模板添加 / `e` 调 `$EDITOR` / `x` 删除**：提供 3 个精简审计过的本地模板（① `PreToolUse` 危险删除/强推命令二次确认拦截；② `PostToolUse` 代码修改后自动格式化/静态检查提示；③ `SessionStart` 注入自定义团队上下文提示），可选写入全局或当前项目 `hooks.json`；按 `e` 直接用 `$EDITOR` 打开对应 `hooks.json`，退出后自动校验 JSON 语法并在出错时提示修复。

#### 分区 3：`Harbor Workspace Event Hooks`（跨客户端外层自定义脚本 / Webhook）
专为补齐 Herdr 原生通知不含自定义脚本的空白而设，**完全独立于客户端内部 `hooks.json`，对 Codex、AGY 及所有受管客户端统一生效**：
1. **存储格式**：`<bridgeHome>/workspace-hooks.json`（权限 `0600`，原子写入）：
   ```json
   {
     "version": 1,
     "hooks": [
       {
         "id": "notify-webhook",
         "name": "Webhook on long task finish",
         "enabled": true,
         "events": ["idle", "blocked", "exited"],
         "min_duration_seconds": 15,
         "only_unfocused": true,
         "clients": [],
         "command": "~/.config/harbor/notify.sh",
         "timeout_seconds": 10
       }
     ]
   }
   ```
2. **触发时机与防打扰语义**（在 `launch.go` / `identity_candidate.go` 的受管会话包装进程内执行；文件不存在或无启用项时零额外开销）：
   - `idle`：会话从已确认的 `working` 转为 `idle` / `done`，且满足 `only_unfocused`（当前窗格非焦点）**或** 本轮工作时长 `>= min_duration_seconds`（默认 15s；设为 `0` 且 `only_unfocused=false` 则每次触发）；
   - `blocked`：会话进入 `blocked`（等待人工审批权限/输入），**不受耗时限制立即触发**（同一阻塞周期去重只触发一次）；
   - `exited`：受管客户端进程结束退出（附带 `exit_code`）。
3. **执行隔离与安全载荷**：
   - 异步独立子进程执行（受 `timeout_seconds` 限制，默认 10s，上限 30s），**绝不阻塞模型回合、身份捕获或会话退出清理**；
   - 传入干净的用户基础环境（剥离任何 `AGENT_HARBOR_MAGPIE_KEY` 等内部敏感变量）及标准变量 `AH_EVENT`、`AH_SESSION_ID`、`AH_SESSION_NAME`、`AH_CLIENT`、`AH_PROJECT`、`AH_PANE_ID`、`AH_TAB_ID`、`AH_DURATION_MS`、`AH_EXIT_CODE`，同时在 `stdin` 传入同等脱敏 JSON（**严禁包含对话消息正文或账号凭据**）；
   - 在 UI 内同样支持 `Space` 开关、`a` 新增、`x` 删除、`e` 编辑及 **`t` 发送模拟测试事件**直看返回结果。

---

### 4.3 `3 MCP`：原文件无损读写、敏感值脱敏、握手探测与显式复制

#### 1. 配置发现与解析（纯 Go）
- **Codex（按选定 Profile）**：解析 `$CODEX_HOME/config.toml`（及叠加 `<ProjectDir>/.codex/config.toml`）中的 `[mcp_servers.<name>]`（支持 `command`、`args`、`env`、`env_vars`、`url`、`enabled` 等标准字段）。**自动过滤 Harbor 内部管理的 `agent_harbor_statusline` 桩**（该项已在 `2 Hooks` 系统桥接区展示，不在用户 MCP 列表中造成干扰或误删）。
- **Antigravity**：解析全局 `~/.gemini/config/mcp_config.json` 的 `mcpServers`（Stdio `command/args/env` 与 Streamable HTTP `url`），以及已启用插件内的 `<plugin>/mcp_config.json`（标为 `Plugin:<name>` 只读）。
- **右栏脱敏与静态体检**：
  - 展示传输类型（`Stdio` / `Streamable HTTP`）、启动命令与参数或 URL、来源文件；
  - 对内联 `env` 字典仅显示键名与掩码（如 `GITHUB_PERSONAL_ACCESS_TOKEN = •••••• (set)`），Codex 的 `env_vars` 透传列表显示变量名及当前环境是否已设置（`set` / `unset`），绝不在屏幕或日志打印明文密钥；
  - 对本地 Stdio 的 `command` 检查可执行路径（缺失时标 `Command not found`）。

#### 2. 操作能力
- **`Space` 启停开关**：
  - Codex：在 Profile 配置锁内无损更新 `$CODEX_HOME/config.toml` 对应 `[mcp_servers.<name>]` 的 `enabled = true/false`，保留块内全部原有字段与文件其余配置。
  - Antigravity：优先调用官方 `agy mcp enable <name>` / `agy mcp disable <name>`（或按上游一致结构更新配置），成功后回读确认。
- **`t` 握手与工具探测（Live Probe）**：
  - 在目标客户端绑定环境下以 **6 秒硬超时**发起一次无副作用的只读 MCP 握手：
    - Stdio：以独立进程组拉起 `command args...`，通过 `stdin/stdout` 发送标准 JSON-RPC 2.0 `initialize` 请求 → `notifications/initialized` → `tools/list`，拿到响应或超时后立即终止整个子进程组（`SIGTERM` → `SIGKILL`）；
    - Streamable HTTP：向目标 `url` 发送等效 `initialize` / `tools/list` 请求；
  - 右栏实时展示探测结果：`● Connected (142ms) · 8 tools: read_query, list_tables, …` 或具体握手错误（如命令缺失、401 需 `codex mcp login`、非标准 SSE 旧端点提示）。
- **`a` 添加 / `x` 移除 / `e` 调 `$EDITOR`**：支持轻量添加常见 Stdio 命令或 HTTP URL MCP，复杂配置按 `e` 用 `$EDITOR` 打开原配置文件并在退出后重验 TOML/JSON 语法。
- **`y` 跨环境显式单向复制（Copy to another Env…）**：
  - 选择目标环境（如从 `Antigravity` 复制到 `Codex · Default`，或从 `Codex · Default` 复制到 `Codex · Work`）；
  - 预览转换后的配置块；**若原配置含有内联 `env` 值，默认将目标值置空或转为 `env_vars` 环境变量引用并醒目提示用户自行配置密钥**，绝不复制 Codex MCP OAuth 凭据文件。

---

### 4.4 `4 Plugins`：拆包透视、真实目录按需浏览与声明式同步

#### Claude Code：Profile 级原生插件

从 `Extensions → 4 Plugins` 选择 Claude Profile。`e` 可换 Profile；此时没有项目叠加。读写前锁住并校验注册目录，使用空工作目录及 `--setting-sources user`，不直接编辑 Claude 配置。已安装列表显示原生开关、版本、来源、ID 与作用域。按 `d` 浏览已注册市场，`m` 查看市场或添加**可信本地绝对路径**。按 `a` 明确确认要安装的 `name@marketplace`，`Space` 启停，`x` 确认卸载并保留插件数据。内置、非 user、同步来源和 skills-dir 条目只读；不提供 Claude 项目级配置、跨 Profile 同步、市场升级/删除或代确认原生命令。外部插件缓存、种子目录或重定向的注册状态不冒充 Profile 私有空间，转交原生 CLI。旧 CLI 不支持所需 JSON 格式时显示错误，而不是空列表。安装插件可能在后续 Claude 会话执行其代码，必须信任来源。

已验原生契约：[Claude Code 插件管理](https://code.claude.com/docs/en/plugins/install)；2.1.337。只读 CLI：`ah ext list plugins --env 'claude:<Profile ID 或唯一名称>' [--json]`；可用 `ah ext status --env 'claude:<Profile>'` 查询此作用域的数量。

#### 1. 已装插件主列表与右栏「拆包透视」
- 仅在切入 `4 Plugins` 时按当前 `Env` 懒加载（`Shared` 视图下若当前项目含 `.agents/plugins/` 则展示项目内本地插件包，否则引导选择 `Codex` 或 `Antigravity` 环境）：
  - **Antigravity**：结合 `agy plugin list --json` 与本地扫描 `~/.gemini/config/plugins/*`、`<ProjectDir>/.agents/plugins/*` 及 `~/.gemini/config/config.json` 中的 `plugins.<name>.enabled` 状态。
  - **Codex**：在 Profile 锁内调用 `codex plugin list --json`，兼容解析 `0.172.0+` 实测结构（`pluginId`、`marketplaceName`、字符串或嵌套对象 `{"sourceType": "git"|"local"|"bundled", "source": "..."}`）。
- **右栏拆包透视（Bundle Breakdown）**：
  - 选中任意本地路径可达的已装插件时，纯 Go 扫描该插件根目录下的清单（`plugin.json` / `.codex-plugin/plugin.json`）及子目录，直接在右栏列出该插件实际贡献的内容清单：
    - `Skills`: 列出 `skills/*/SKILL.md` 名称
    - `Hooks`: 列出 `hooks.json` 中注册的事件名
    - `MCP Servers`: 列出 `mcp_config.json` 中的服务名
    - `Rules`: 列出 `rules/` 下的规则文件
  - 让用户一眼看懂装这个插件到底往会话里注入了什么。
- **主列表操作**：
  - AGY 支持 `Space` 原地启停（调用 `agy plugin enable/disable <name>` 并回读）、`a` 按目标名/路径/URL 安装、`x` 确认后卸载（`agy plugin uninstall`）。
  - Codex 诚实展示 `Installed`（不提供假启停开关），支持 `a` 安装、`x` 确认后卸载（`codex plugin remove <pluginId>`）。

#### 2. `d` 可安装目录（Discover）与 `m` 市场源管理（彻底修复旧版顽疾）
- **分离收集 `stdout`、`stderr` 与退出码，严格区分 4 种状态**：
  1. `Loaded`：正常返回可安装列表；
  2. `Partial`：例如 Codex 未登录官方账号导致远程目录在 `stderr` 报 `401`，但 `stdout` 仍返回了本地/Git 市场的可用插件——**照常渲染 `stdout` 中的可用插件**，同时在提示栏温和说明 `"Official remote catalog requires Codex sign-in; showing local/Git marketplaces"`；
  3. `Empty`：调用成功且确无可用项，显示明确空态；
  4. `Error`：JSON 解析失败或命令异常崩溃，保留上一份有效缓存（若有）并显示脱敏错误摘要与 `r` 重试，**绝不再把报错渲染成 `0` 条空列表**。
- **不硬编码假市场预设**：完全以当前客户端实际返回的 `marketplaces` 和 `available` 为准；在 `Discover` 页支持 `/` 搜索和按市场名过滤，按 `a` 异步安装完整的 `pluginId`（如 `reviewer@team`，正确处理不同市场同名插件），安装完成后留在当前上下文并刷新已装标记。
- **`m` 管理市场源（Marketplaces 子页）**：对 Codex 提供 `codex plugin marketplace list / add / upgrade / remove` 的清晰页内操作（内置市场标只读，自定义 Git/local 市场支持升级与确认移除）；对 AGY 支持 `agy plugin link` / `validate`。

#### 3. `y` 跨 Codex Profile 声明式同步（仅 `len(codexProfiles) > 1` 时显示）
- 读取源 Profile 与当前目标 Profile 的自定义 Git/local 市场源及已装 `pluginId` 列表，计算增量差集；
- 确认页清晰展示 `源 Profile → 目标 Profile`、待新增市场源与待安装插件，并声明「仅重放插件来源定义，不复制账号登录态、历史或 OAuth 授权」；
- 确认后在目标 Profile 配置锁内按「先添加缺失自定义市场 → 再逐个安装缺失插件」顺序异步执行，逐项汇总成功/跳过/失败结果。

---

### 4.5 `5 Instructions & Agents`

- **Shared** 只列项目共用的 `AGENTS.md`。未选项目时，提示用 `w` 选项目，或用 `e` 切到客户端环境管理个人规则和自定义 agents。
- **Codex** 列所选 Profile 的 `$CODEX_HOME/AGENTS.md` 与项目各级 `AGENTS.md`。每层已有的 `AGENTS.override.md` 单独列出，并标明其对同目录基础规则的优先级。自定义 agents 来自 `$CODEX_HOME/agents/*.toml` 与项目原生 `.codex/agents/*.toml`。
- **Antigravity** 列已有的 `~/.gemini/AGENTS.md`、`<agyConfigDir>/AGENTS.md` 和项目规则。个人规则默认在现有 AGY 配置目录中创建，通常为 `~/.gemini/config/`。个人 `<agyConfigDir>/agents/` 和项目 `.agents/agents/` 均识别 `<name>.md` 与 `<name>/agent.md`。
- 项目发现只沿所选目录到最近 Git 根的祖先链。Git worktree 使用自身的 Git 根，非 Git 项目只查所选目录。同名 agents 按完整路径保留并显示来源。
- 宽屏看右侧预览，窄屏按 `Enter` 看详情。可便捷创建的缺失规则显示为 `Missing`。`a` 打开创建表单，提交前显示完整目标路径，按 `Tab` 切换可用目标。Codex agents 使用 TOML 模板，AGY agents 使用带 YAML frontmatter 的 `<name>/agent.md` 模板。`E` 使用 `$VISUAL` 或 `$EDITOR`，缺失规则先创建父目录，退出后刷新。
- 插件附带的 agents 归入 `4 Plugins`。本版动作限于查看、创建与编辑独立文件。

---

## 5. CLI 命令规格

保持现有无参 `ah skill` 100% 向后兼容，新增面向自动化脚本、SSH 远端核验与内置技能升级的精简命令：

```text
# 兼容保留：向 stdout 打印精简后的内置主 SKILL.md
ah skill

# 新增：将内置 agent-harbor 技能目录树（SKILL.md + references/*.md）原子同步落盘
ah skill sync [--dir /abs/skills/root] [--project /abs/repo] [--json]

# 新增：查看指定作用域下 Extensions 系统桥接健康度与各栏计数摘要
ah ext status [--env shared|codex:<profile>|claude:<profile>|agy] [--project /abs/repo] [--json]

# 新增：列出指定分栏的脱敏结构化条目
ah ext list <skills|hooks|mcp|plugins|rules> [--env shared|codex:<profile>|claude:<profile>|agy] [--project /abs/repo] [--json]
```

**输出安全契约**：`ah ext list mcp --json` 等所有 CLI 输出统一经过脱敏层，`env` 仅输出键名列表与已配置布尔状态，绝不输出明文密钥值。`ah ext list rules` 输出路径、来源、存在状态和优先级，`ah ext status` 计入已存在的规则与 agents。

---

## 6. 分阶段里程碑与独立 Worktree 子代理实施计划

规格确认后，从 `main` 新建独立 Git worktree（如 `feat/extensions-v2`），分 4 个可独立验收的里程碑推进。按文件边界切分无冲突任务包，由主代理统筹核心契约与串行集成，并发调用内置子代理推进正交模块：

### Milestone 1：多环境页面骨架、内置 `agent-harbor` 技能拆分与 `1 Skills` 纯 Go 升级
- **串行打底（主代理 / 架构底座）**：
  - `bridge/extensions_model.go`：定义统一的 `extensionScope`、`extensionCategory`、异步任务状态及通用服务接口，彻底移除 `errExtensionsCodexOnly`。
  - `bridge/skills/agent-harbor/`：编写拆分后的精简主 `SKILL.md`（含原生子代理优先分流铁律）+ 4 份 `references/*.md`，更新 `bridge/skill.go` 实现 `//go:embed` 目录树哈希比对、`ah skill` 与 `ah skill sync`。
- **并行子代理包**：
  - **子代理 A（Skills 纯 Go 引擎，`bridge/extensions_skills.go`）**：多源扫描（`~/.agents/skills`、`$CODEX_HOME/skills`、`~/.gemini/config/skills`、项目 `.agents/skills`）、单边技能软链共享、纯 Go `git clone` / tarball 安全落盘（`os.OpenRoot`）与 `.harbor-skill.json` 更新机制。
  - **子代理 B（方案 A 统一 UI 骨架，`bridge/app_extensions_ui.go`）**：顶部 `Env + Project` 切换器、二级五栏横条、左右双栏实时预览、流式进度反馈及四尺寸自适应。
- **M1 门禁**：`go vet`、`GOWORK=off go test -race ./...` 通过；隔离环境验证 Codex 与 AGY 切换、内置技能拆分同步、纯 Go 本地 Git 仓库安装/更新/卸载及四尺寸 ANSI 渲染复核。

### Milestone 2：`2 Hooks` 全栈（系统桥接一键修复 + Herdr 原生通知对接 + `hooks.json` 试跑 + 外层脚本钩子）
- **并行子代理包（文件严格正交）**：
  - **子代理 A（Herdr 原生通知配置扩展，`bridge/settings.go` + `bridge/popup_upgrade_test.go`）**：在 `shortcutPreferences` 中新增 `ToastDelivery`、`ToastDelaySeconds`、`SoundEnabled` 可选字段，接入 `applyShortcutOverrides`、`checkHerdrConfig` 与 `reloadShortcuts`，确保 `recognizedHerdrConfig` 向后兼容全部旧模板。
  - **子代理 B（客户端 `hooks.json` 解析与 Dry-Run 器，`bridge/extensions_hooks_client.go`）**：AGY / Codex 系统桥接状态聚合与一键修复、用户/项目/插件 `hooks.json` 解析、脚本可执行性体检、AGY `enabled` 开关、5s 超时合成 JSON `stdin` 试跑与 `stdout` 契约校验、内置模板落盘。
  - **子代理 C（Harbor 外层状态脚本钩子，`bridge/workspace_hooks.go` + 最小接入 `bridge/identity_candidate.go` / `bridge/launch.go`）**：`<bridgeHome>/workspace-hooks.json` 读写、`idle / blocked / exited` 跃迁检测与焦点/耗时防打扰过滤、无凭据异步子进程派发与测试触发器。
- **串行集成**：接入 `2 Hooks` UI 视图与快捷键，完成竞态测试与隔离 Herdr 真机热加载验收。

### Milestone 3：`3 MCP Servers` 管理与轻量握手探测
- **子代理 A（MCP 解析与安全读写，`bridge/extensions_mcp.go`）**：Codex `config.toml`（过滤 `agent_harbor_statusline`）与 AGY `mcp_config.json` / 插件只读配置解析、`env` 脱敏、可执行命令检查、Codex/AGY 启停开关与无密钥跨环境单向复制。
- **子代理 B（MCP 轻量握手探测器，`bridge/extensions_mcp_probe.go`）**：6s 硬超时 Stdio（进程组生命周期受控）与 Streamable HTTP 的 JSON-RPC `initialize` + `tools/list` 探测器。
- **串行集成**：接入 `3 MCP` UI 视图与 `ah ext` CLI 输出，验证本地 mock MCP stdio/HTTP 服务探测与进程零残留。

### Milestone 4：`4 Plugins` 拆包透视、真实目录闭环与全量收官验收
- **子代理 A（AGY 插件适配与通用拆包器，`bridge/extensions_plugins_agy.go`）**：AGY `plugin list/enable/disable/install/uninstall` 封装 + 通用插件目录 `Skills/Hooks/MCP/Rules` 拆包扫描器。
- **子代理 B（Codex `0.172+` 插件与市场适配，`bridge/extensions_plugins_codex.go`）**：双形态 `source` 解析、`stdout/stderr` 分离与 401 部分可用态、`Discover` 目录与自定义市场源管理、跨 Profile 声明式增量同步。
- **全量收官验收**：
  - 补齐 `ah ext status/list --json` CLI 子命令与端到端测试；
  - 在隔离环境使用真实 Herdr `0.9.5` + Codex `0.172.0` + `agy 1.5.17` 跑通外层 `160×45`、`100×30`、`80×24`、`60×24`（含 `NO_COLOR`）全分栏流程；
  - 同步更新 [spec.md](spec.md)、[ui-flow-audit.md](ui-flow-audit.md) 与 [ui-visual-review.md](ui-visual-review.md)。
