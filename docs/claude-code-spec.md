# Claude Code 接入规格（阶段 1–3）

状态：阶段 1–2 已完成独立审阅与验收，阶段 3（方案 A）已确认实施 · 基线同步 `main` (`bfe1328`) · 工作树 `.worktrees/claude-integration` (`feat/claude-integration`) · 本机客户端 `Claude Code 2.1.332`、随包 `Herdr 0.9.5`、`Magpie 0.1.4786-harbor-dev`。

本规格定义 Claude Code 接入三阶段（阶段 1：已有环境原生接入；阶段 2：独立 Claude Profile；阶段 3：经 Magpie 使用 API 上游）的用户流程、行为边界与验收条件；术语沿用 [glossary.md](glossary.md)。与 `main` (`bfe1328`) 合入时保持 `main` 的 Herdr-only 快速启动契约、`Extensions v2` 当前客户端边界、`ah edit` 统一入口及模块化 `bridge/skills/agent-harbor/` 目录结构。主工作区未提交改动与历史独立目录 `.worktrees/claude-code` 保持原样不触碰。

---

## 1. 用户流程（CLI 与 TUI）

### 1.1 工作区首次启动（含仅安装 Claude 环境）
- **本地启动（`ah`）**：前置检查识别 `Herdr 0.9.5` 及任一可用原生客户端（`Codex`、`Antigravity CLI` 或 `Claude Code`，复用 `CLI clients` 探测与自定义路径解析）。仅安装 Claude Code 的机器可直接进入工作区；全部客户端缺失时，引导页同时列出三者状态。
- **远端准备（`ah remote add` / `_remote-herdr`）**：复用同一就绪判据，失败提示不再只提 Codex；远端环境白名单继续保留 `CLAUDE_CONFIG_DIR`。

### 1.2 新建会话（TUI `New session` 与 CLI `ah new`）
- **TUI `New session`**：
  - 当工作区仅安装 Claude（或上次所选客户端为 `claude`）时，新建表单默认选中 `Claude Code` 及其现有环境 Profile。
  - `Client` 行步进器、`Choose client` 及双栏工作台客户端抽屉将已安装的 `Claude Code` 列入 `Supported`（阶段 1 显示 `Native only · <version>`）。
  - 选中 `Claude Code` 时：`Connection` 为只读 `Native · Claude settings & login`，`Model` 为只读 `Native Claude config`，不展示 Codex/AGY 专属控件；Claude 自己的 `Options` 可按会话设置推理强度与权限模式（见下文），底栏或摘要提示登录、模型与目录信任由 Claude 原生终端管理（共享现有配置目录时外部改动无法由 Harbor 拦截）。
- **CLI `ah new`**：
  - 支持 `ah new --dir <PATH> --client claude [--profile <ID>] [--name <NAME>] [--role <ROLE>] [--parent <ID> | --standalone] [--recovery-setup prepare|skip] [--pane ... --json]`。
  - 未传 `--profile` 时自动解析或初始化工作区的现有 Claude 环境绑定（不再误用当前选中的隔离 Codex Profile 导致 `ErrProfileUnsupported`）；阶段 1 传入 `--connection magpie` 或 Codex/AGY 专属参数仍明确拒绝。

### 1.3 准备或跳过 Herdr Hook
- 创建记录或打开终端前，Harbor 在会话绑定的 Claude 环境中检查 `herdr integration status`（`claude: current`）、`<CLAUDE_CONFIG_DIR>/settings.json` 中的 `SessionStart` hook 条目、`disableAllHooks` 设置及 `PATH` 上的 `python3`。
- **未就绪时**：
  - **TUI**：弹出 `Conversation recovery` 页（`y` `Prepare and create` / `s` `Skip and create` / `esc` `Cancel` / `?` `Help`），明确说明 `Prepare` 会更新该现有环境的 `<CLAUDE_CONFIG_DIR>/settings.json` 与 `hooks/herdr-agent-state.sh`（影响同目录的外部 Claude 运行）且需要 `python3`，工作目录信任由用户在 Claude 内亲自确认。`Cancel` 不改配置、不建记录、不开窗格并保留草稿。
  - **CLI**：`--recovery-setup prepare` 安装并复核 hook；`--recovery-setup skip` 标记 `recovery_setup_skipped: true` 直接启动且不推断对话 ID；非交互 `--pane --json` 未传该参数时返回明确错误提示选择 `prepare` 或 `skip`；交互终端未传时提示 `yes` / `skip` / 回车取消。
- 已就绪的绑定环境后续新建不再重复询问。

### 1.4 运行、退出与重启后恢复
- 受管 Herdr 窗格启动官方交互式 `claude`（注入绑定的 `CLAUDE_CONFIG_DIR` 与 `AH_PROFILE_*`、`AGENT_HARBOR_SESSION_ID`、`AH_SESSION_RUN_TOKEN`）。Harbor 绝不自动代点目录信任、API Key 确认或登录弹窗。
- 用户在 Claude 终端内接受目录信任后，Herdr 随包 v11 `SessionStart` hook 上报主对话 UUID（忽略带 `agent_id` 的子代理），Harbor 记录 `herdr:claude` 引用并将 `recovery` 置为 `ready`。
- 会话正常退出或 `ah stop` 重启 Herdr 服务端后：
  - **TUI `Sessions`**：按 `Enter` 打开恢复确认页，展示绑定环境与配置目录、原项目目录、精确恢复命令 `claude --resume <UUID>` 及共享环境/登录/外部写入提示；确认后通过随包候选 `herdr agent resume-command` 在受管窗格恢复原对话。
  - **CLI**：`ah resume [--pane ... --yes --json] <SESSION_ID>` 执行同一套前置核查与 `claude --resume <UUID>` 启动（永不回退 `--continue`）。

---

## 2. 行为规则与边界

### 2.1 现有配置目录绑定、复核与 UI 隔离
1. **专属 `EnvironmentID`**：现有 Claude 环境使用独立的 `profileClientHome{ID, Client: "claude", Home: <canonical_config_dir>, HomeIdentity: <dir_identity>}`，不再借用 `Existing environment` 下的 `codex` `EnvironmentID`。支持通过默认初始化（`Claude environment`）或 `ah profiles existing --client claude --home <ABS_PATH> <NAME>` 显式登记指定现有配置目录。
2. **配置根解析**：以 Claude 实际规则解析规范路径——优先取绑定环境原始路径快照中的 `CLAUDE_CONFIG_DIR`，未设时取 `$HOME/.claude`；若 `claude auth status --json` 可用（短超时只读调用），交叉核对返回的 `configDirectory` 与解析路径一致。仅在首次初始化默认现有环境且目标目录尚不存在时校验父目录归属并创建 `0700` 目录；已登记环境在后续解析、启动与恢复中若缺失、变为符号链接或 inode 身份被替换，一律以 `ErrProfileHome` / `ErrProfileIdentity` 阻断，绝不静默重建。
3. **会话环境证据与进程归属**：会话持久化 `claude_environment`（配置根路径与 `ConfigIdentity`、原项目 `ProjectIdentity`、启动时客户端版本及非敏感认证/端点特征摘要，不锁定二进制 inode 以兼容 `claude update`）。`profileProcessMatches` 对 `claude` 会话同时核对 `AH_PROFILE_WORKSPACE`、`AH_PROFILE_ID`、`AH_PROFILE_ENVIRONMENT` 与进程实际 `CLAUDE_CONFIG_DIR`。
4. **跨 Tab 边界**：选中 Claude Profile 时，`Extensions` 与 `Accounts` 不把 Claude 绑定传给 Codex 专属接口；阶段 1 `Accounts` 的 Claude Code 分组说明登录在 Claude 原生终端内管理。

### 2.2 现有记录兼容与显式认领
1. **两类历史记录**：
   - 无 Profile 绑定的旧 Claude 记录（`profile == nil`）；
   - 借用了兼容 `Existing environment` 中非 `claude`（如 `codex`）`EnvironmentID` 的旧 Claude 记录。
2. **只读保留、启动前认领**：上述记录在 `Sessions`、`Details`、`ah sessions`、`ah show` 中保持完整只读展示，并提示需复核原 Claude 配置目录；直接启动或恢复时阻断。用户可在停机状态下通过 TUI `Profiles → b` 或 CLI `ah profiles review <SESSION_ID> <PROFILE_ID> --confirm`，核对记录保存的原环境路径快照与目标现有 Claude 配置根一致后显式认领为专属 Claude `EnvironmentID`，全过程不移动历史文件、不改变对话引用与连接意图。

### 2.3 恢复前核查
启动 `claude --resume <UUID>` 前必须全部通过：
1. 原运行已确认退出（或原窗格仅存已核验的空闲 shell），且目标 `<UUID>` 未被其他受管 Harbor 会话或观测窗格占用。
2. 绑定的 `<CLAUDE_CONFIG_DIR>` 与原 `WorkingDirectory` 规范路径及目录身份与记录一致。
3. `herdr integration status` 与 `<CLAUDE_CONFIG_DIR>/settings.json` 中的 Claude `SessionStart` hook 完好、`disableAllHooks` 未置真、`python3` 在 `PATH` 可用（异常时给出具体修复项并支持 `Recheck`）。
4. 绑定 `<CLAUDE_CONFIG_DIR>/projects/` 下存在对应的 `<UUID>.jsonl` 主对话记录，且文件首部元数据中的 `cwd`（若有）与会话原 `WorkingDirectory` 不冲突；缺失或归属冲突时保留原 `<UUID>` 并阻断自动恢复。
5. 若当前 Claude 版本支持 `claude agents --json`（在绑定配置根下短超时只读执行），检查是否存在同 `sessionId == <UUID>` 的活跃交互或后台进程（如 `claude -p`）；若命中则阻断恢复并指出冲突进程，避免附着或双写。
6. 恢复指纹（`recoveryConnectionFingerprint`）纳入绑定 Profile、`<CLAUDE_CONFIG_DIR>/settings.json`、`settings.local.json`、hook 脚本、项目链 `.claude/settings*.json` 及影响连接的环境变量名/摘要（仅算 SHA-256，绝不落盘或打印密钥明文）；确认页打开后若指纹变化，按 `errRecoveryStale` 要求重新复核确认。

### 2.4 对话身份状态机：恢复启动错 ID vs 已确认运行内 `/resume` 或 `/clear`
Herdr 的 Claude v11 hook 匹配 `SessionStart` 的 `startup|resume|clear|compact|fork` 并上报主对话 UUID。Harbor 按**本轮运行是否已确认基线对话**严格区分异常与主动切换：

| 场景 | 观测条件 | Harbor 行为 |
| --- | --- | --- |
| **新建会话首报** | `newConversation`，窗格初始无残留身份，收到合法 `herdr:claude` `UUID_1` | 记录 `Reference = UUID_1`，`Status = "observed"`，`Recovery = "ready"`，标记**本轮基线已确认** |
| **恢复启动确认原目标** | `resumeConversation`（原保存目标 `UUID_A`），本轮尚未确认基线，首次收到 `UUID_A` | 确认本次恢复已打开 `UUID_A`；置 `Status = "observed"`，`Recovery = "ready"`，标记**本轮基线已确认** |
| **恢复启动首次报错误 ID** | `resumeConversation`（原目标 `UUID_A`），**本轮尚未确认 `UUID_A`**，首次收到 `UUID_B != UUID_A` | **绝不跟随覆盖**；保留 `Reference = UUID_A`，写入 `ObservedReference = UUID_B`，置 `Status = "conflict"`、`Recovery = "needs_review"`；下次恢复弹出 `Originally saved (UUID_A)` 与 `Last reported (UUID_B)` 由用户二选一 |
| **恢复运行未收到任何上报** | `resumeConversation`（原目标 `UUID_A`），至退出仍未收到本轮 `SessionStart` 上报 | 保留 `Reference = UUID_A`，置 `Recovery = "needs_review"` 并记录未获本轮 Claude `SessionStart` 确认告警；下次恢复需用户显式复核 |
| **已确认运行内用户主动 `/resume` 或 `/clear`** | 同一已验证前台运行（同 `RunToken`、`HerdrPane`、`SocketIdentity`），**本轮基线已确认**，无未决冲突，收到新的合法 `UUID_C`，且无其他活跃 Harbor 会话占用 `UUID_C` | 更新当前恢复目标 `Reference = UUID_C`（`Status = "observed"`，`Recovery = "ready"`），在 `Conversation.History` 追加 `From -> To` 切换记录（`Details` 可见），保留会话原 Profile、项目目录与 Native 连接 |
| **运行中证据不足或冲突** | 窗格/socket 关联丢失、初始窗格有残留身份、新 `UUID_C` 正被另一活跃 Harbor 会话持有、或本轮已发生冲突 | **保留原保存目标不变**，置 `Status = "conflict"` 或 `"association_lost"`、`Recovery = "needs_review"`，要求用户显式复核 |

### 2.5 要求用户显式复核的情形汇总
1. 在共享现有环境中首次安装 Herdr Claude hook，或检测到 `disableAllHooks: true` / 缺少 `python3`；
2. 无绑定或借用兼容 `EnvironmentID` 的旧 Claude 会话认领原配置目录；
3. 会话结束但从未捕获到 UUID（`No ID`，停止自动恢复，仅允许用户核实后显式 `reassociate`）；
4. 恢复启动时首次上报了不同于原保存目标的 UUID（进入双候选冲突选择）；
5. 恢复运行结束时未收到本轮 `SessionStart` 同 ID 确认，或运行期窗格/socket 关联曾中断，或连接/认证特征摘要较上次运行发生变化；
6. 绑定的 `<CLAUDE_CONFIG_DIR>` 或项目目录被替换、`<UUID>.jsonl` 缺失或项目归属不一致、或同 `<UUID>` 仍在其他前台/后台 Claude 进程中运行。

---

## 3. 阶段 1 验收条件

1. **Go 单元与竞态测试**（隔离临时目录与干净环境，`GOWORK=off go vet ./...`、`go test -race`）：
   - 仅安装 Claude 时的本地 `Onboarding` 与远端初始化就绪判定；
   - 专属 Claude `EnvironmentID` 创建/解析、目录缺失或替换阻断、`CLAUDE_CONFIG_DIR` 进程归属核对；
   - 旧无绑定记录与借用 `codex` `EnvironmentID` 兼容记录的只读展示、启动阻断及 `ReviewSessionProfile` 显式认领；
   - Hook `Prepare / Skip / Cancel`、缺少 `python3`、`disableAllHooks: true` 与恢复指纹变更重检；
   - `herdr agent resume-command` 精确 `["claude", "--resume", "<UUID>"]` 校验、`<UUID>.jsonl` 缺失/跨项目阻断、`claude agents --json` 活跃进程冲突阻断；
   - 状态机专项：**恢复启动首报异 ID 进入 `conflict` 保留原 UUID** vs **本轮基线确认后 `/resume`、`/clear` 切换新 UUID 自动跟随并记录 `History`** vs **无上报保留原 UUID 置 `needs_review`**；
   - 选中 Claude Profile 时 `Accounts` / `Extensions` 不误调 Codex 接口，且既有 Codex / Antigravity 用例零回归。
2. **隔离 Herdr / tmux 四尺寸 TUI 验收**：
   - 在外层 `160×45`、`100×30`、`80×24`、`60×24` 下验证仅装 Claude 启动、`New session` 选 Claude、`Conversation recovery` 准备/跳过/取消、恢复确认页、冲突候选选择与 `Details`；
   - 保留脱敏 ANSI 捕获并通过 `bridge/tests/render_terminal.cjs`（Unicode 15，`--check-divider`）渲染核验，同步更新 `docs/ui-flow-audit.md` 与 `docs/ui-visual-review.md`。
3. **真实 Claude Code 端到端隔离验收**（基于并扩展 `bridge/tests/second_client_real.py`，使用真实 `claude` 二进制 + `Herdr 0.9.5` + 隔离临时目录 + 本地模拟 Anthropic Messages 服务 + 合成凭据）：
   - 仅安装 Claude（隔离 `PATH` 不含 `codex`、`agy`）完成工作区启动，分别覆盖 TUI `New session` 与 CLI `ah new --pane --client claude`；
   - 不预装 hook，验证首次 `Prepare`（及 `Skip` 无自动恢复、`Cancel` 不建会话）；
   - 不预写 `hasTrustDialogAccepted`，验证未授权前保持 `Pending ID`、完成目录信任后捕获官方 `herdr:claude` UUID；
   - 首轮发送标记消息后，分别验证**正常退出后恢复**与 **`ah stop` 重启工作区后恢复**同一 UUID，断言模拟 Messages 服务收到的第二轮请求包含首轮上下文；
   - 在已确认运行内执行真实 `/clear`（及同配置根 `/resume`）验证恢复目标更新与 `History` 记录；同时验证恢复启动报异 ID、目录替换、历史文件缺失及后台同 ID 活跃进程时的阻断与原目标保留。
4. **平台、远端与真实账号记录口径**：
   - 分别报告 macOS arm64、CNB Linux amd64、隔离 SSH 远端（断线重连 vs 服务端重启恢复）及真实账号实测覆盖情况；夹具无法替代的真实项目授权、官方登录或受控环境操作提前向用户说明，由用户亲自完成。

---

## 4. 阶段 2：独立 Claude Profile 与官方登录（增量规格）

状态：已确认，阶段 2 实施中。

### 4.1 用户流程（CLI 与 TUI）
- **创建与选择独立 Profile**：
  - **CLI**：`ah profiles new <NAME>` 创建隔离 Profile 时，同时初始化空的 Codex 与 Claude 专属目录（`<bridgeHome>/profiles/<id>/claude` 与 `claude-runtime`，权限 `0700`，不导入任何宿主凭据、API Key、配置或历史）；`ah profiles select <ID>` 支持选择任意含 Codex、Claude 或 AGY 的 Profile；`ah new --client claude --profile <ID> ...` 直接绑定目标隔离或现有 Claude Profile。
  - **历史隔离 Profile 兼容补建**：阶段 2 前已创建的隔离 Profile（`profiles.json` 中仅含 `codex` 客户端条目），仅在用户显式指定该 Profile 新建 Claude 会话或显式选择 Claude 绑定时初始化空的 `claude` / `claude-runtime` 目录并追加专属 `EnvironmentID`；只读查询与恢复路径绝不隐式创建目录。
  - **全新安装默认环境**：当宿主既无既有 `~/.codex` 数据也无 `~/.claude` 数据及旧会话记录时，`EnsureProfiles` 创建的隔离 `Default` 同时具备 `codex` 与 `claude` 隔离根；若 `~/.claude` 已有用户数据，继续保留显式的 `Claude environment`（`existing-environment`）不覆盖用户原环境。
- **新建会话选 Profile（TUI `New session`）**：
  - 选中 `Claude Code` 且存在多个可用 Claude Profile（如 `Claude environment`、`Profile A`、`Profile B`）时，主表单展示 `Profile` 行并支持 `←/→` 步进切换与右栏抽屉选择（与多 Codex Profile 交互一致）。
  - 选中隔离 Profile 时，底栏说明切换为 `Isolated Claude Profile: config, history, and login belong to this Profile.`；选中现有环境时保持共享目录提示。
- **隔离 Profile 的 Herdr Hook 自动准备**：
  - 与隔离 Codex Profile 规则一致：隔离 Claude Profile 在首次启动时若 `disableAllHooks` 未置真且 `PATH` 有 `python3`，自动在 `<Profile>/claude` 下执行 `herdr integration install claude` 并校验 `SessionStart` hook，不再重复弹出共享环境确认页；显式传入 `--recovery-setup skip`、`disableAllHooks: true` 或缺少 `python3` 时仍按原规则处理。
- **官方登录与 `Accounts` 状态展示**：
  - 登录与登出完全走 Claude Code 官方交互流程（在绑定到该 Profile 的受管窗格内运行 `claude` → `/login` 或 `claude auth login` / `claude auth logout`）。Harbor 绝不读取、复制、改写或代存 `.credentials.json` 或系统 Keychain 凭据。
  - **TUI `Accounts` 页**：`Claude Code` 分组对当前选中（或活动）的 Claude Profile 以只读短超时调用 `claude auth status --json`，核对返回的 `configDirectory` 与绑定目录一致后，展示脱敏状态（如 `Signed in · claude.ai`、`Signed in · api_key` 或 `Not signed in` 及所属 Profile 名），并说明在该 Profile 的 Claude 终端内执行官方登录/切换。

### 4.2 隔离边界与恢复规则
1. **环境变量净化与注入**：解析 `profileIsolated` 的 Claude 绑定时，校验 `<Profile>/claude` 与 `<Profile>/claude-runtime` 为当前用户私有 `0700` 规范目录且 `HomeIdentity` / `RuntimeIdentity` 未变、与任何其他 Profile 目录无重叠；从继承环境中剥离宿主 `CLAUDE_CONFIG_DIR`、`ANTHROPIC_*`、`CLAUDE_CODE_OAUTH_TOKEN`、`CLAUDE_CODE_USE_BEDROCK`、`CLAUDE_CODE_USE_VERTEX`、`CLAUDE_CODE_USE_FOUNDRY`、`CLAUDE_CODE_USE_ANTHROPIC_AWS`、`CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD`、`CLAUDE_CODE_USE_MANTLE` 及 `AGENT_HARBOR_MAGPIE_KEY`，注入绑定的 `CLAUDE_CONFIG_DIR`、`TMPDIR` 与 `XDG_RUNTIME_DIR`，保留 `HOME`、`PATH`、Git/SSH 与普通开发工具。
2. **跨 Profile 并发与恢复归属**：同一项目目录下可同时运行或分别停止 `Profile A` 与 `Profile B` 的 Claude 会话。当全局当前选中为 `Profile B` 时恢复 `Profile A` 的已停止会话，Harbor 严格按会话记录的 `Profile A` `EnvironmentID` 解析配置根、核查 `Profile A` 下的 `<UUID_A>.jsonl`、hook、`SettingsDigest` 与活跃写进程，启动 `claude --resume <UUID_A>` 回到 `Profile A` 的登录与历史，绝不串入 `Profile B`。

### 4.3 阶段 2 验收条件
1. **Go 单元与竞态测试**：覆盖新隔离 Profile 双客户端目录创建、旧隔离 Profile 显式补建 `claude` 根、宿主 `ANTHROPIC_*` / `CLAUDE_*` 环境变量剥离、隔离 Profile 自动安装 hook、多 Claude Profile 下 `New session` 切换与 `Accounts` 只读 `auth status` 展示、当选中 B 时精确恢复 A、以及目录缺失/替换/越权权限（非 `0700`）阻断。
2. **双 Profile 隔离真机客户端验收（macOS arm64 + CNB Linux amd64 + 跨机 SSH 远端）**：
   - 在同一项目下创建两个隔离 Claude Profile（`Profile A`、`Profile B`），验证两者各自的 `CLAUDE_CONFIG_DIR`（`claude auth status --json` 的 `configDirectory`）、认证来源、Herdr hook、对话历史（`<Profile>/claude/projects/.../<UUID>.jsonl`）完全独立；
   - 验证选中 `Profile B` 时恢复 `Profile A` 会话仍携带 `Profile A` 的第一轮上下文并命中 `Profile A` 各自配置的上游/凭据，且 `Profile B` 配置与历史零改动；
   - **平台凭据存储实证分别记录**：
     - **macOS Keychain**：核验两个 `CLAUDE_CONFIG_DIR` 对应的 Keychain service 命名空间（`Claude Code-credentials-<sha256_8>`）区分行为与真实官方登录证据（涉及真实账号登录时由用户在受管终端亲自完成）；
     - **Linux 凭据文件**：在 CNB Linux amd64 上核验两个隔离配置根各自的凭据文件（`<CLAUDE_CONFIG_DIR>/.credentials.json`）与 `claude auth status --json` 隔离；
     - **跨机 SSH 远端**：核验远端服务端两个隔离 Profile 的配置根、登录状态、断线重连及重启后按原 Profile 恢复。


---

## 5. 阶段 3：Claude 经 Magpie 使用 API 上游（增量规格 · 已确认方案 A）

状态：已确认方案 A，实施中。

### 5.1 前置隔离实验结论与架构选型（方案 A）
1. **不调用共享 `magpie claude` / `magpie claude run`**：
   - 实测确认 `magpie claude <model>` 会改写共享 `<CLAUDE_CONFIG_DIR>/settings.json` 劫持同 Profile 并发 Native 会话，`magpie claude run` 共用单份 `<MagpieConfigDir>/claude-launch/settings.json` 且退出时 `ClaudeLaunchAfter` 回写用户 `settings.json`，无法满足同网关多模型并发与外部网关接入。
2. **确认采用方案 A（Harbor 会话级私有 `--settings` + Magpie 1 行咽喉点隔离声明）**：
   - Harbor 在私有运行时目录（`0700`）为每次 Claude Magpie 启动/恢复生成 `0600` 会话专属临时 `settings.json`（进程退出即清理）。用 `model`、`env.ANTHROPIC_MODEL`、`env.ANTHROPIC_DEFAULT_OPUS_MODEL`、`env.ANTHROPIC_DEFAULT_SONNET_MODEL`、`env.ANTHROPIC_DEFAULT_HAIKU_MODEL`、`env.ANTHROPIC_SMALL_FAST_MODEL` 和 `env.CLAUDE_CODE_SUBAGENT_MODEL` 固定所选模型。设置已核验的 `env.ANTHROPIC_BASE_URL` 和 `env.ANTHROPIC_AUTH_TOKEN`（网关访问凭据或无鉴权本地占位 token），显式置空 `env.ANTHROPIC_API_KEY`、`env.ANTHROPIC_CUSTOM_HEADERS`、`env.CLAUDE_CODE_OAUTH_TOKEN` 和各 `env.CLAUDE_CODE_USE_*` 路由开关。运行 `claude --settings <per_session.json> --model <PROVIDER/MODEL> [--resume <UUID>]`。
   - `<CLAUDE_CONFIG_DIR>/settings.json` 保持字节级零改写，其中的 Herdr `SessionStart` hook 与 `--settings <per_session.json>` 正常合并生效。
   - 外部 shell 通过 `AGENT_HARBOR_MAGPIE_KEY` 提供网关密钥时，Harbor 使用会话私有运行时目录下的 `0600` 一次性文件交接。启动失败或窗格读取后删除该文件。Herdr 窗格参数只携带文件标识。
   - **Magpie 侧最小咽喉点**：caller-only 托管 Magpie 同时注入 `MAGPIE_CODEX_CALLER_ONLY=1` 和 `MAGPIE_NO_ACCOUNTS=1`，旧托管实例重启时保留账号池模式。`docs/magpie-profile-isolation.patch` 在 `GET /api/hello` 声明 `"no_account_discovery": settings.AccountDiscoveryOff()`。展示、新建、编辑与恢复 Claude Magpie 会话均要求托管或外部网关同时声明 `antigravity_isolation: true` 与 `no_account_discovery: true`。旧账号池用户可为 Claude 选择独立隔离网关，caller-only 托管网关缺少隔离声明时可升级并通过 `ah magpie stop && ah magpie start` 重启。

### 5.2 用户流程与行为规则（CLI 与 TUI）
1. **新建与模型目录（TUI `New session` 与 CLI `ah new` / `ah models`）**：
   - **模型目录过滤**：`ah models --client claude [--instance <ID>] --json` 与 TUI 模型选择器复用已验证 Magpie 实例的 `/v1/models` 目录，仅保留明确的 `<provider>/<model>` API 提供商模型：排除无 `<provider>/` 前缀的缓存官方 Codex 模型、排除被禁的 Antigravity 路由（`antigravity`、`agy-cli`、`antigravity-plugin`）、阶段 3 首版排除跨提供商路由组（`owned_by == "group"` 或 `magpie_label` 含 `routing group` / `auto/*` 等动态组），确保客户端请求固定发送到所选 `<provider>/<model>` 目录项（网关内部的辅助请求或用户在 Magpie 内自行配置的提供商回退属网关自身配置范畴，由辅助路由披露与网关隔离声明治理，不在 Magpie 内部重写请求候选规划器）。
   - **TUI `New session`**：选中 `Claude Code` 时，客户端标签更新为支持 Native 与 Magpie，`Connection` 行支持 `◀ [Native] · Magpie ▶` 切换；选 `Magpie` 时展示已验证网关实例与过滤后的 Claude API 模型选择器，以及 Magpie 辅助请求披露确认。
   - **CLI `ah new`**：支持 `ah new --dir <PATH> --client claude [--profile <ID>] --connection magpie [--instance <ID>] --model <PROVIDER/MODEL> --yes [--recovery-setup prepare|skip] [--pane ... --json]`；`--connection local` 传 `--model` 仍明确拒绝。
2. **会话模型编辑与在线重配（`ah edit` 与 TUI 会话重配）**：
   - 对接 `main` (`bfe1328`) 新增的 `session_edit` 体系：Claude Magpie 会话（`CLI == "claude" && Mode == "magpie"`）支持 `ah edit --model <PROVIDER/MODEL> [--restart --yes ...] <SESSION_ID>` 及 TUI 同网关模型重配，在**同一已验证 Magpie 实例内**切换可用 API 模型并保留原对话 UUID 与绑定 Profile；不改变 Profile、连接模式（`local` vs `magpie`）或网关实例，且对 Native Claude 会话保持拒绝 `--model`。
3. **订阅与 API 凭据边界**：
   - Claude 官方订阅（`claude.ai` OAuth）仅走 `--connection local` 原生客户端；Magpie 会话只走网关配置的 API 型上游，宿主或同 Profile 原生凭据不会随请求发往网关，网关侧亦通过 `no_account_discovery: true` 禁止枚举或改写本机 Keychain / `.credentials.json`。
4. **精确恢复与侧边栏状态**：
   - 会话持久化 `Mode: "magpie"`、`InstanceID`、`InstanceSnapshot`、`MagpieURL`、`MagpieModel`（及 `MagpieModelOverride`）与绑定 Claude Profile。
   - 恢复前除执行阶段 1/2 的 Profile 配置根、项目目录、`<UUID>.jsonl`、hook 与活跃写进程核查外，还强制复核原 Magpie 实例身份、在线状态、`antigravity_isolation: true`、`no_account_discovery: true` 和所选模型。验证 Herdr 返回的 `claude --resume <UUID>` 后，添加新生成的 `0600` 会话级 `--settings` 与 `--model <PROVIDER/MODEL>`。任何检查失败均阻断恢复并保留原记录，支持同页修复后重试。
   - 同步更新 `bridge/skills/agent-harbor/`（`SKILL.md` 与 `references/`）中关于 Claude Native、独立 Profile、Magpie 连接及 `ah edit` 的说明。

### 5.3 阶段 3 验收条件
1. **Go 与 Magpie 单元/竞态测试**：覆盖 `/api/hello` `no_account_discovery` 探针与旧网关阻断提示、托管 Magpie 注入 `MAGPIE_NO_ACCOUNTS=1`、Claude Magpie 模型过滤、会话级 `0600` `--settings` 生成/注入/退出清理、`ah new` / `ah models --client claude` / `ah edit [--restart]`、TUI 四尺寸新建/模型选择/恢复确认渲染，以及恢复时网关离线/实例替换/隔离缺失/模型下架的阻断与重试。
2. **同 Claude Profile 多路并发真机端到端验收（macOS arm64 + CNB Linux amd64）**：
   - 使用真实 `Claude Code 2.1.332`、`Herdr 0.9.5`、含 `no_account_discovery` 补丁构建的 `Magpie 0.1.4786-harbor-dev` 及三个独立本地模拟 Anthropic Messages 上游（`Upstream Native`、`Upstream A`、`Upstream B`），在**同一个 Claude Profile** 下并发运行 **Native**、**Magpie A（模型 1 与同网关模型 2）**、**Magpie B（模型 3）**：
     - 断言各会话首轮流式请求、工具调用回合（`tool_use` -> `tool_result`）均准确命中各自固定网关、模型与上游 API Key，订阅凭据零读取零泄漏，`<CLAUDE_CONFIG_DIR>/settings.json` 在并发运行与退出后字节级零改动；
     - 停止会话并重启工作区/网关后分别恢复，断言各自回到原连接与原模型且第二轮请求携带首轮上下文；验证 `ah edit --model` 同网关切模型及网关停机阻断后重启重试恢复成功。

### Claude 会话启动选项（Native 和 Magpie）

- 在新建表单进入 **Options**。左右键切换值，上下键切换字段，Ctrl+S 应用到草稿，Esc 放弃本次修改；进入 Options 并不会启动客户端。
- **Effort**：Inherited、low、medium、high、xhigh、max；模型能否接受某档由该模型决定。**Permission mode**：Inherited、manual（保留权限确认）、plan（规划模式）。不提供跳过权限/自动批准开关。
- 来源是会话记录，不写 Claude 的个人或项目设置。Inherited 不加相应参数，两项都 Inherited 时也不额外探测帮助。显式值先核对所选二进制自己的 `--help`；若未声明该值，给出报错，不降级、不假装已应用。每次启动/恢复会重新检查。
- 已确认停止、绑定 Profile 的 Claude 会话可编辑：Native 从会话列表 More → Options（O），Magpie 从 More → Launch options（L）。Magpie 原有 O 仍是改模型，不更改该路由的审核或回退规则。正在运行时不热改这两个选项，也不为此自动重启会话。
- CLI 示例：`ah new --dir /tmp/project --client claude --effort high --permission-mode plan`；停止后用 `ah edit --effort low --permission-mode inherit SESSION_ID`；`ah edit --reset SESSION_ID` 仅清除这两个启动覆盖值。改 Magpie 模型与改启动选项分两次，不会重写已保存的模型、会话 ID、Profile 或其他窗口。
