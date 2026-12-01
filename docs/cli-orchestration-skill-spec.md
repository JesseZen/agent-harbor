# Agent Harbor CLI 排障、Codex 账号接口与多会话编排技能规格

状态：已完成实施，并通过 Sol 6.2 xhigh 规格审阅（10 项修订）与 Sol 6.2 high 实现审阅（7 项修复及回归验证） · 工作树 `.worktrees/cli-orchestration-skill`（分支 `feat/cli-orchestration-skill`，基线 `main` `83f3a32`）。

本规格基于日常 AGY 冲突排障与多会话 Codex 编排实战沉淀（10 项反馈）及设计对齐结论，定义 Agent Harbor CLI（`ah`）与内嵌 `agent-harbor` 技能（`bridge/skills/agent-harbor/`）的目标行为、接口契约、安全边界与验收标准。

---

## 1. 目标与范围边界

### 1.1 本期范围
1. **CLI 会话查询与排障体验**：
   - `ah sessions`：默认隐藏归档、过滤参数、精简摘要 JSON 与 `--full` 全量模式、过滤前移提速、文本输出跨客户端统一展示 `Pane` / `Conversation` / 冲突双 ID / `@role` / 配额耗尽提示。
   - `ah show`：默认结构化人类可读摘要、`--json` 完整输出、`--help`、单会话快速查询；`conversationEvidence` 新增 `conflict_at` 与 `conflicting_reference`（向后兼容旧 `observed_reference`）。
   - `ah reassociate` 与 `identity_warning`：修正过时提示文案；新增 `--keep-saved` / `--accept-observed` / `--reason` / `--yes` / `--json` / `--help`，保持首次遗留绑定兼容、复用 TUI 双候选校验、补齐实时目标观测与写锁防重入复核。
   - `ah stop-session`：修复单命令后台 Tab 结束时的毫秒级退窗竞态（在单个共享 250ms deadline 内仅轮询 `pane.get`，校验原 socket 与 `terminal_id`）。
2. **Codex 配额耗尽信号与账号切换 CLI**：
   - `codex_status`（及精简 `ah sessions --json` / `ah show`）暴露带新鲜度约束的 `quota_exhausted` 信号（区分官方/配额型与热切三方余额路由，避免误报；缺失/过期视作未知，保留可见屏横幅兜底）。
   - 新增 `ah accounts list` 与 `ah accounts switch`（仅限 Codex，复用 `ProfileCodexAccounts` 全部 Profile 锁、`CODEX_HOME` 校验、Native/joined-Magpie 全员 idle 门禁与在线 App Server 刷新）。
3. **`agent-harbor` 编排技能体系（两层结构，共 6 个内嵌文件）**：
   - 精炼主文件 `bridge/skills/agent-harbor/SKILL.md`（硬上限 `<= 100` 行）：修订强制路由规则、补充新 CLI 入口、置顶 5 条必看防踩坑红线（含叶子 worker 防嵌套单行模板）。
   - 新增 `bridge/skills/agent-harbor/references/orchestration-playbook.md`：收敛多会话拆分粒度、`@role` + git worktree 并行、`ah context --json` 控水位防 auto-compact、防嵌套模板、主编排交叉核验清单。
   - 同步更新 `references/herdr-panes-and-messaging.md`（超时/`blocked` 读 `visible`，仅在 `done`/`idle` 且可见屏出现滚屏横幅时发 `esc` 回底）与 `references/edit-resume-and-stop.md`（`ah show`、`ah reassociate` 边界、配额静默 `done` 识别、`ah accounts` 按窗格结果校验 `switched` 后才发 `Continue`、`ah edit --restart --model` 仅适用于既有 Magpie 会话及原生 `<5%` 横幅说明）。

### 1.2 明确不做（本期范围外）
- **职责不越界**：`ah` 保持“会话生命周期 + 状态信号”定位，不封装 `ah prompt` / `ah wait` / `ah read` 替代 `herdr agent ...`。
- **上游 Herdr 补丁**：Herdr 在 alt-screen 滚动采样后自动滚回底部作为上游跟进项单独跟踪，本期不改上游 Herdr 代码。
- **Codex 私有启动参数**：叶子防嵌套本期先走技能提示词模板，不新增侵入性的 Codex 私有 CLI 开关或修改 `~/.agents/skills` 宿主机目录。
- **非 Codex 账号 CLI 切换**：`ah accounts` 仅覆盖已有 Profile 隔离与 App Server 刷新机制的 Codex，不扩展到 AGY 共享 Keychain 或 Claude 交互式 `/login`。

---

## 2. CLI 接口与数据模型规格

### 2.1 `ah sessions`：过滤、精简 JSON、性能与文本展示

#### 命令签名
```text
ah sessions [flags]
  --json               输出 JSON 数组（默认精简摘要对象；配合 --full 输出完整 sessionView）
  --full               与 --json 合用，输出完整 sessionView 数组（兼容深度排障与历史快照读取）
  --all                包含已归档会话（archived: true）；默认隐藏已归档会话
  --running            仅返回运行中会话（含运行中的 External Herdr 会话）
  --health STATUS      按健康态过滤：ready | needs_review | not_checked（大小写不敏感，非法值报 usage 错误）
  --client KIND        按规范客户端类型过滤（如 codex、agy、claude、pi、opencode）
  --dir PATH           按工作目录过滤（绝对路径规范化 + EvalSymlinks 后精确匹配）
  --parent SESSION_ID  仅返回直接父会话为 SESSION_ID 的子会话（校验 validID）
  --limit N            最多返回前 N 条（N > 0；非正数报错）
  -h, --help           打印完整用法并返回退出码 0
```
- `--full` 在未传 `--json` 时返回明确参数错误（`--full requires --json`）。
- 未知 flag 或多余位置参数返回明确 usage 错误（非零退出码）。

#### 过滤前移、健康态统一规则与性能边界
- `harborService.listFiltered(ctx, filter)` 执行顺序：
  1. 读取并按最近活跃时间（`LastActivityAt` 回退 `CreatedAt`）降序排列 `sessions.json` 中的全部记录。
  2. **先做单次 Herdr 实时快照归属匹配**：调用单次 `herdrAgentSnapshot(ctx)`，对照**全部非归档受管记录**完成 pane 归属匹配（避免过滤掉某条受管记录后，同一 pane 被误归类为 `external:...`），同时写入 `Running`、`Runtime`、`Status` 以及实时的 `conversationAssociationWarning`（若有则记入 `liveReason`）。
  3. **静态与运行态前过滤**：在调用 `deriveSession(s)` 与状态快照加载之前，先按 `!Archived`（除非 `--all`）、`--running`、`--client`、`--dir`、`--parent` 过滤受管与 External 条目。
  4. **按需派生与合并告警**：
     - 若未指定 `--health`：先按 `--limit` 截断候选集，再仅对命中的**非 External**条目调用 `deriveSession(s)` 与状态快照加载；
     - 若指定 `--health`：先对第 3 步命中的非 External 条目调用 `deriveSession(s)` 与状态快照加载，按统一健康态规则过滤后再应用 `--limit`。
     - **保留实时告警**：将 `deriveSession(s)` 结果合并回视图时，若步骤 2 的 `mergeHerdrAgents` 已经写入实时 `Reason`（如 `conversationAssociationWarning`），绝不覆写丢失；优先保留实时冲突告警或合并两者（若 `deriveSession` 无 Reason 则保留实时 Reason）。
- **CLI 统一健康态规则（消除 External 误标 `ready`）**：
  - 未执行派生检查的 External 行：`Health = "not_checked"`（除非带有告警 `Reason != ""`）；
  - 已完成 `deriveSession` 检查且 `Reason == ""` 的受管行：`Health = "ready"`；
  - 任何带有告警 `Reason != ""`（含派生错误或实时关联告警）的行：`Health = "needs_review"`。
  - 内部 `harborService.List()` 保持既有行为供现有 TUI/内部调用方使用；`ah sessions` 走过滤路径，`--health ready|needs_review|not_checked` 严格按上述统一值匹配。

#### `ah sessions --json` 精简摘要结构（默认）与有意破坏性变更说明
> **破坏性变更说明（经用户确认）**：`ah sessions --json` 默认从“含归档的完整 `sessionView` 数组”调整为“隐藏归档的精简 `sessionSummary` 数组”；旧全量兼容调用迁移至 `ah sessions --json --full --all`（完整迁移列表见 §4.2）。

每个精简元素为 `sessionSummary`：
```go
type sessionSummary struct {
    ID               string     `json:"id"`
    Name             string     `json:"name"`
    CLI              string     `json:"cli"`
    Mode             string     `json:"mode"`
    Profile          string     `json:"profile,omitempty"`
    ProfileID        string     `json:"profile_id,omitempty"`
    WorkingDirectory string     `json:"working_directory"`
    ParentID         string     `json:"parent_session_id,omitempty"`
    RootID           string     `json:"root_session_id,omitempty"`
    Role             string     `json:"role,omitempty"`
    Running          bool       `json:"running"`
    External         bool       `json:"external,omitempty"`
    Archived         bool       `json:"archived,omitempty"`
    Status           string     `json:"status"`
    AgentStatus      string     `json:"agent_status,omitempty"`
    Health           string     `json:"health"` // "ready" | "needs_review" | "not_checked"
    Reason           string     `json:"reason,omitempty"`
    DiscoveryWarning string     `json:"discovery_warning,omitempty"`
    HerdrPane        string     `json:"herdr_pane,omitempty"`
    HerdrTab         string     `json:"herdr_tab,omitempty"`
    ConversationID   string     `json:"conversation_id,omitempty"`
    ConflictingID    string     `json:"conflicting_id,omitempty"`
    Model            string     `json:"model,omitempty"`
    QuotaExhausted   bool       `json:"quota_exhausted,omitempty"`
    Rem5h            *float64   `json:"rem_5h,omitempty"`
    LastActivityAt   *time.Time `json:"last_activity_at,omitempty"`
}
```
- `ConversationID` 统一取 `sessionConversationID(s)`（覆盖 Codex、AGY、Claude 及中立客户端）。
- `ConflictingID` 仅在存在冲突证据时输出（通过统一辅助函数 `sessionConflictingReference(s)`）。
- `Model` 优先取当前生效模型（Codex：`CodexStatus.Model.ID` 回退 `MagpieModel`；AGY：`AGYOptions.Model`；Claude：`MagpieModel`）。
- 永不泄露 `stopped-previews` 内容、凭证或原始 token；无匹配结果时输出 `[]`（绝不输出 `null`）。

#### `ah sessions` 人类可读文本输出
每条记录包含：
- `Session`、`Name`（若带 `Role` 同时显示 `Role "@<role>"`；若带 `ParentID` 显示 `Parent "<id>"`）
- `Directory`、`CLI`、`Connection`、`Status`、`Profile`
- `Pane`（当前或最近记录的 `HerdrPane`，如 `wE:p2`）
- `Conversation`（非冲突时统一打印 `sessionConversationID(s)`）
- 冲突态时并列打印：
  - `Saved ID    <saved_id>`
  - `Conflict ID <conflict_id>`
- 若 `QuotaExhausted == true`：打印 `Quota      exhausted (5h/7d limit reached)`
- 保留 `Warning`、`Health`、`Reason` 以及 Magpie 的 `Instance`/`Address`/`Model`。

---

### 2.2 `ah show` 与冲突证据 schema（`conflict_at` / `conflicting_reference`）

#### 命令签名与有意破坏性变更说明
> **破坏性变更说明（经用户确认）**：`ah show SESSION_ID` 默认从单行压缩 JSON 调整为结构化人类可读摘要；需要完整 JSON 的脚本与测试迁移至 `ah show --json SESSION_ID`（完整迁移列表见 §4.2）。

```text
ah show [flags] SESSION_ID
  --json       输出完整 sessionView JSON（含 runtime、conversation、codex_status、agy_status、reassociations）
  -h, --help   打印用法并返回退出码 0
```
- 支持 flag 在 `SESSION_ID` 之前或之后传入（同时支持 `ah show --json <ID>` 与 `ah show <ID> --json`）。
- 校验 `SESSION_ID` 合法性（允许 `validID` 或 `external:...`）；未知 flag 或 `--help` 绝不误传入 `appService.Get("--help")`。
- **单会话快速查询**：`harborService.Get(id)`（非外部 ID 时）先直接从 `sessions.json` 读取目标单条记录，仅对该条执行 `deriveSession` + 状态快照加载，并用单次 `herdrAgentSnapshot` 匹配其自身 pane（External ID 时仍走单次快照匹配，不对历史停机会话跑 `deriveSession`）。

#### 默认可读摘要输出（无 `--json`）
分块清晰展示：
1. **Session**：`ID`、`Name`、`CLI`、`Connection`、`Profile`、`Directory`、`Status`、`Health`（含 `Reason`）、`Role` / `Parent` / `Root`、`Archived`、`Model`（及新鲜度有效时的 `QuotaExhausted` / `Rem5h`）。
2. **Runtime (Live)**：
   - `Pane`（实时 `Runtime.Pane` 或历史 `HerdrPane`）、`Presence`、`Activity`
   - `Live ID`：`Runtime.Reference.Value`（明确标注为当前实时窗格上报 ID）
3. **Conversation (Saved & Conflict)**：
   - `Saved ID`：`Conversation.Reference.Value`（回退 `CodexSessionID`），以及 `Saved At`（`Conversation.ObservedAt`）和 `Status` / `Provenance`
   - 冲突态时单独显著列出：
     - `Conflict ID`：`sessionConflictingReference(s)` 的 `Value`
     - `Conflict At`：`Conversation.ConflictAt`（若为旧记录无值则标注 `unknown (legacy record)`）
   - `Identity Warning`：`s.IdentityWarning`
4. **Action Hint**：
   - 运行中且存在冲突时提示：`Running: verify the active conversation in the pane first; stop the session before using Harbor TUI (Enter) or 'ah reassociate'.`
   - 已停止且存在冲突时提示：`Stopped with conflict: press Enter in Harbor Sessions to pick a target, or run 'ah reassociate --keep-saved|--accept-observed --reason "..." <SESSION_ID>'.`

#### `conversationEvidence` Schema 演进与向后兼容
在 `bridge/query_recovery.go` 的 `conversationEvidence` 结构体新增两个可选字段（`omitempty`，保持 `session.Version == 3` 兼容）：
```go
type conversationEvidence struct {
    PrimarySelection     *primarySelectionEvidence `json:"primary_selection,omitempty"`
    ObservedReference    *herdrIdentity            `json:"observed_reference,omitempty"`
    ConflictingReference *herdrIdentity            `json:"conflicting_reference,omitempty"`
    LiveReference        *herdrIdentity            `json:"live_reference,omitempty"`
    Reference            herdrIdentity             `json:"reference"`
    Provenance           string                    `json:"provenance"`
    ObservedAt           time.Time                 `json:"observed_at"`
    ConflictAt           *time.Time                `json:"conflict_at,omitempty"`
    Pane                 string                    `json:"pane"`
    SocketIdentity       string                    `json:"socket_identity"`
    RunToken             string                    `json:"run_token"`
    Status               string                    `json:"status"`
    History              []conversationTransition  `json:"history,omitempty"`
}
```
- **写入规则**（`bridge/identity_candidate.go`、`bridge/agy_identity.go`、`bridge/primary_selection.go`）：
  - 任何分支进入 `status == "conflict"` 时：
    - 写入 `s.Conversation.ConflictingReference = &copied`（冻结触发冲突的引用），并同步保留 `s.Conversation.ObservedReference = &copied` 以兼容旧版读取逻辑与既有测试；
    - 仅在首次进入冲突（`s.Conversation.ConflictAt == nil`）或冲突引用发生变化时将 `s.Conversation.ConflictAt = &now`，避免后续同冲突轮询覆盖首次冲突时间。
  - 冲突被解决（`reassociate` 接受、TUI 选定恢复目标或干净 `canFollow`）时，清空 `ConflictingReference` 与 `ConflictAt`。
- **统一读取辅助函数 `sessionConflictingReference(s session) *herdrIdentity`**：
  - 优先返回 `s.Conversation.ConflictingReference`；
  - 若为空且 `s.Conversation.ObservedReference != nil && !sameConversationTarget(s.Conversation.Reference, *s.Conversation.ObservedReference)`，兼容回退返回 `s.Conversation.ObservedReference`；
  - 若仍为空且为 Codex 遗留记录（`s.ReportedCodexID != "" && s.ReportedCodexID != s.CodexSessionID`），回退构造 `herdr:codex` 引用。
  - `recoveryConflict`、`recoveryCandidates`、`ah sessions`、`ah show`、`ah reassociate` 统一复用该辅助函数。

---

### 2.3 `identity_warning` 文案与 `ah reassociate`

#### `identity_warning` 文案修正
- `bridge/identity_candidate.go`（及 `bridge/agy_identity.go` 同类提示）：
  - 运行中冲突/未验证告警统一修正为：
    `Pane identity is initial/unverified or changed; inspect the active conversation in the pane (or 'ah show <ID>'), then stop the session to pick a target in Harbor Sessions (Enter) or run 'ah reassociate'.`
- `bridge/reassociation.go`：
  - 人工确认后的提示移除过时的 `Use resume --development-query`，修正为：
    `Manually reviewed compatibility reference; upstream identity remains unproven. Inspect 'ah show' and review conversation, login and connection before resuming.`

#### `ah reassociate` 命令契约
支持两种调用形式（新快捷模式 + 旧位置参数兼容模式）：
```text
# 快捷模式（推荐）：
ah reassociate (--keep-saved | --accept-observed) --reason "TEXT" [--yes] [--json] SESSION_ID

# 兼容旧模式（显式 REFERENCE_JSON，保留首次为无保存 ID 遗留记录建立引用的路径）：
ah reassociate SESSION_ID REFERENCE_JSON REVIEW_REASON

# 帮助：
ah reassociate -h | --help
```
- **参数规则**：
  - `--keep-saved` 与 `--accept-observed` 互斥，不可同时传入；与旧 3 位置参数模式互斥。
  - `--reason` 必填且不可为空白或含 `\r`/`\n`/`\x00`。
  - 未传 `--yes` 时保持交互式确认提示（打印目标会话名、选定模式与目标 Conversation ID，要求用户输入 `yes` 或 `reject`）；传 `--yes` 时直接提交 `Confirmed: true`。
  - `--json` 未传 `--yes` 时报错要求显式 `--yes`（与 `stop-session --json` 保持一致）。
- **服务层安全门禁（修复 P1 #1 与 P1 #2）**：
  1. **新鲜未过滤运行时观测**：CLI 执行 `reassociate` 前必须通过未过滤的 `appService.List()` 获取新鲜全量视图，传入目标的 `Observation: &view.Runtime`；若 `view.DiscoveryWarning != ""`（Herdr 发现不可用，目标在线状态未知）则直接拒绝，不盲目放行。
  2. **停机校验**：`processGroupActive(s.ProcessGroup)`、`sessionLaunchPending(s)` 及 `Observation.Presence == "observed"` 均拒绝。
  3. **候选解析与校验（对齐 TUI `recoveryCandidates` 并保留遗留兼容）**：
     - **旧 `REFERENCE_JSON` 显式模式**：完全保留原兼容能力——当记录尚无保存引用（`s.Conversation == nil && s.CodexSessionID == ""`）时允许建立首个引用；当已有保存引用时，仅允许与已保存引用一致（防止静默改绑）。
     - **`--keep-saved` 模式**：当存在冲突时通过 `recoveryCandidates(s)` 取索引 0（`Originally saved`）；非冲突态时取记录已有保存引用（`s.Conversation.Reference` 或遗留 `s.CodexSessionID`），且校验 `validClientReference(s.CLI, ref)`。
     - **`--accept-observed` 模式**：**强制复用 `recoveryCandidates(s)`**（与 TUI `Enter` 冲突二选一完全一致：识别不含 `Conversation.Status == "conflict"` 的 Codex 遗留冲突、拒绝相互矛盾的 Codex 证据、拒绝非冲突或仅单候选的记录），取索引 1（`Last reported`），并强制校验 `validClientReference(s.CLI, ref)`（对 Codex 要求合法 UUID 与规范 `source`/`kind`）后方允许写入 `ready`。
  4. **双重防重入检查（确认期 + 写锁边界）**：
     - 确认前对照新鲜未过滤的全量视图调用 `recoveryOccupied(candidateSession, allViews)`，以**选定的目标引用**校验无其他活跃或实时观测到的会话占用该对话；
     - 进入 `changeSessionRecord` 写锁事务内，除校验 `sameSession(s, a.Session)` 与 `processGroupActive(s.ProcessGroup)` 外，再次对照锁内最新全部记录调用 `activeDuplicateConversation(all, s, ref)`，堵住并发启动竞态。
  5. **审计留痕**：每次决策均先将完整原记录 `reviewBaseline(s)` 和 `Previous: s.Conversation` 写入 `s.Reassociations`，再更新 `s.Conversation`（`Provenance: "reviewed-compatibility"`, `Status: "reviewed"`, 清空 `ConflictingReference`/`ConflictAt`/`ReportedCodexID`/`CandidateIDs`/`Candidates`；若为 Codex 同步更新 `s.CodexSessionID = ref.Value`）、`s.Recovery = "ready"`。
- **JSON 输出**（传 `--json`）：
  ```json
  {
    "session_id": "...",
    "name": "...",
    "mode": "keep_saved|accept_observed|explicit",
    "conversation_id": "...",
    "recovery": "ready",
    "warning": "..."
  }
  ```

---

### 2.4 `codex_status` 配额耗尽信号与 `ah accounts` CLI

#### `codex_status` 的 `quota_exhausted` 判定（含新鲜度约束，修复 P1 #5）
在 `bridge/codex_statusline_snapshot.go` 为 `codexStatusSnapshot` 新增辅助方法 `QuotaExhaustedAt(now time.Time) bool`（及便捷方法 `QuotaExhausted() bool`），并在快照/视图导出可选字段 `QuotaExhausted bool`（`json:"quota_exhausted,omitempty"`）：
- **新鲜度与已知性边界**：
  - 定义新鲜度窗口 `codexQuotaFreshnessWindow = 10 * time.Minute`（因为本地快照只存 `UpdatedAt` 与百分比、未存重置时间戳，超过 10 分钟的旧快照可能已过 5h 重置窗口；且未启用 Harbor status line 的默认 `Inherit` 会话回退读取 rollout 文件时不含任何 `billing` 数据）。
  - 当 `snap == nil`、`snap.UpdatedAt.IsZero()`、`now.Sub(snap.UpdatedAt) > codexQuotaFreshnessWindow`、`billing.Kind` 不为 `"official"`/`"magpie_quota"`、或 `Rem5h == nil && Rem7d == nil` 时，均视为**未知（unknown）**，`QuotaExhausted` 保持 `false`（JSON 中 `omitempty` 省略），**绝不把过期或缺失数据误判为已耗尽**。
- **耗尽判定**：
  - 仅在快照新鲜且 `billing.Kind == "official" || billing.Kind == "magpie_quota"` 时，若 `(Rem5h != nil && *Rem5h <= 0) || (Rem7d != nil && *Rem7d <= 0)`，则 `QuotaExhausted = true`。
  - 当 `billing.Kind == "magpie_balance"` / `"magpie_unknown"` / `"waiting"` / `""` 时，**永不为 `true`**（因此 `ah edit --restart --model "aihub/..."` 热切三方 API 后，即便 Codex 原生界面残留旧 `<5%` 横幅，Harbor 信号也不会误报耗尽）。
- 同步在 `loadSessionCodexStatus` 读取后按当前时间刷新导出的 `QuotaExhausted` 布尔值，并在精简 `ah sessions --json`、`ah show` 与 `ah context --json` 中透出；同时在技能规范里明确保留**可见屏限流横幅检查**作为 `Inherit` 会话与过期快照的兜底。

#### 新增 `ah accounts` 子命令（仅限 Codex，修复 P1 #3 与 P1 #4）
挂入 `bridge/main.go` 顶层分派及 `help` / `usage()`。完全复用现有 `appService.ProfileCodexAccounts`（同一 Profile 写锁、`CODEX_HOME` 校验、Native 与 joined-Magpie 受管会话全员 idle 校验 `accountIdleSessions`、在线 App Server 刷新 `applyRunningCodexLogin`）。

> **上游工具边界说明（对齐 `codex-auth` v0.4.0 实测行为）**：Harbor 在 Profile 锁和隔离 `CODEX_HOME` 下委托 `codex-auth` 访问受控凭证——`codex-auth list --skip-api` 读取本地状态（且上游命令本身可能将 `auth.json` 同步进其本地注册表），`codex-auth list --api` 会使用该 Profile 内已保存的 access token 请求官方配额接口并在刷新失败时仍可能返回旧缓存行。Harbor 保证：(1) 绝不向 stdout/stderr/JSON 输出任何 token、`auth.json` 原始内容或凭证路径；(2) 仅在显式传 `--usage` 时触发 `--api` 联网刷新；(3) 严格按 `account_key` 将 `--usage` 结果合并回 `inspect` 名单，并仅将 `usage.current()`（`Source == "api" && Refresh.Status == "ok"`）标为实时可用配额（`usage_available: true`），刷新失败或缓存旧值明确标记 `usage_available: false` 与失败状态，不用于自动限流决策。

1. **`ah accounts list`（只读查询）**
   ```text
   ah accounts list [--profile PROFILE_ID | --session SESSION_ID] [--usage] [--json] [-h|--help]
   ```
   - `--profile` 与 `--session` 互斥。
   - 均未指定时的目标 Profile 解析顺序：
     1. 当前受管 Harbor 会话（`AGENT_HARBOR_SESSION_ID` / `AGENT_HARBOR_BRIDGE_SESSION`）绑定的 Codex Profile；
     2. 若当前不在 Codex 会话中，回退读取工作区当前选中/默认 Codex Profile（若无可用 Codex Profile 则返回明确错误并提示传 `--profile` 或 `--session`）。
   - 若指定 `--session <ID>`：反查该会话绑定的 Profile；非 Codex 或未绑定有效 Codex Profile 时返回明确错误。
   - `--usage`：先 `inspect` 获取名单，再调 `ProfileCodexAccounts(..., Action: "usage")` 并按 `account_key` 合并；逐条输出 `usage_available`（仅 `usage.current()` 为 `true`）、`rem_5h`、`rem_7d`、`resets_5h_at`、`resets_7d_at`、`quota_exhausted`（仅在 `usage_available == true` 时计算）、`refresh_status`。不传 `--usage` 时不发起外部配额网络请求。

2. **`ah accounts switch`（写操作，防呆强约束）**
   ```text
   ah accounts switch (--profile PROFILE_ID | --session SESSION_ID) ACCOUNT_KEY --yes [--json] [-h|--help]
   ```
   - **强制显式目标**：必须传 `--profile <ID>` 或 `--session <ID>`（二者互斥），禁止隐式推导目标 Profile。
   - **强制显式确认**：必须传 `--yes`。
   - **Idle 门禁范围**：沿用 `checkManagedSessionsIdle`，覆盖该 Profile 下全部运行中的 **Native Codex 与 joined-Magpie Codex** 受管会话（不阻断未加入 ChatGPT 登录态的纯三方 API 会话）。扩展 `accountTurnPending` 收集**全部**处于 `working`/`blocked`/`starting` 的忙碌会话列表（而不止第一个），若存在忙碌会话则拒绝切号并明确列出所有忙碌会话；传 `--json` 时同样输出结构化阻断 JSON（`switched: false`, `blocked_reason`, `busy_sessions`）并以非零码退出。
   - **每窗格刷新结果**：切号先保存 Profile 登录态，再逐个刷新在线 Codex 窗格；即使命令返回退出码 0，单个窗格的 `state` 仍可能是 `"switched"`、`"closed"` 或 `"not confirmed"`。CLI 原样输出 `sessions` 数组（`id`、`name`、`state`、`detail`），供编排器按目标窗格逐一核验。

---

### 2.5 `ah stop-session` 单命令 Tab 退窗竞态修复（修复 P1 #6）

- 位置：`bridge/previous_pane.go` 的 `closeStoppedPane`。
- 根因：对 `--placement tab` 创建的受管会话停止客户端后，`_run` 退出瞬间 Herdr 自动回收单命令 Tab，与 `closeStoppedPane` 的前台进程检查撞上毫秒级窗口，误报 `pane has other foreground work`。
- **严格有界与终端绑定的修复策略**：
  - 在 `closeStoppedPane` 首次关闭前记录已验证的原终端标识 `expectedTerminal`（优先 `observation.Terminal`，若 `keepRecord` 且 `observation == nil` 则来自首次 `inspect()` 返回的非空 `terminal_id`）。
  - 当首次 `PreviousPane` / `closeFinishedRunner` / `ClosePreviousPane` / `pane close` 返回错误且尚未确认 `errPaneNotFound` 时（且错误不是“workspace changed”类所有权错误）：
    - **仅做纯只读 `pane.get` 轮询**，所有轮询共享**单个 `context.WithTimeout(context.Background(), 250*time.Millisecond)`** 截止时间（步长 50ms，绝不再循环重跑 2 秒超时的 `PreviousPane` 或会写盘的 `ClosePreviousPane`）。
    - 在共享 250ms deadline 内调用 `agentRPCContext(ctx, s.HerdrSocket, "pane.get", ...)`:
      - 若返回 `errPaneNotFound` 且 `socketIdentity(s.HerdrSocket) == s.HerdrSocketIdentity`：确认原单命令窗格已由 Herdr 正常自动关闭，返回 `nil`（退出码 `0`）；
      - 若返回有效 `terminal_id` 且 `expectedTerminal != "" && terminal != expectedTerminal`：说明原 pane ID 已被复用到新终端，**立即停止轮询并返回原错误**（严禁误判或关闭新终端）；
      - 若 `socketIdentity(s.HerdrSocket) != s.HerdrSocketIdentity`：立即返回 workspace changed 错误。
  - 若 250ms 截止时间耗尽后原终端仍在运行且仍有前台工作，保持原有安全失败行为并返回原错误。

---

## 3. `agent-harbor` 编排技能规格

所有文件位于 `bridge/skills/agent-harbor/`（由 `bridge/skill.go` 的 `//go:embed all:skills/agent-harbor` 自动打包进二进制并由 `ah skill sync` 分发；打包总文件数从 **5 个更新为 6 个**）。

### 3.1 `bridge/skills/agent-harbor/SKILL.md`（精炼主文件，硬上限 `<= 100` 行）
1. **修订“Mandatory subagent routing rule”**：
   - 保留第 1 条底线：同客户端常规/轻量小任务优先使用客户端内置 subagent。
   - 在第 2 条合法使用 `ah new --pane` 的场景中，明确补充：
     - **多阶段大体量任务编排与 Context Hygiene**：需要按干净 commit 拆分短生命周期受管会话（配合 `ah context --json` 控水位防 auto-compact）、并行写文件配独立 `git worktree`，或需要独立可观测/可接管恢复历史的长程编排。
2. **Quick-start 命令更新**：
   - 推荐过滤用法：`ah sessions --running --json`、`ah sessions --health needs_review --json`、`ah show <SESSION_ID>`、`ah accounts list --usage --json`、`ah context --json <SESSION_ID>`。
3. **新增“Mandatory orchestration guardrails（5 条必看防踩坑红线）”小节**（置顶在 Reference 列表前）：
   1. **叶子会话防嵌套模板（#5）**：外层 Harbor 编排派发**叶子 worker** 时，首条 prompt 默认以如下通用约束开头（不硬编码个人技能名；若用户明确想让该窗格运行特定工作流技能或自行调度子代理，则省略或按需放开）：
      `Work directly in this main session: do NOT invoke nested orchestration or workflow skills and do NOT spawn internal subagents.`
   2. **超时、`blocked` 与 alt-screen 红线（#7，修复 P2 #9）**：`agent prompt --wait` 超时或返回 `blocked` 时，**先用 `--source visible` 读屏**，严禁对 `working` 窗格调 `recent-unwrapped`、重发 prompt 或发 `esc`（会中断回合）。只有确认 `agent_status` 为 `idle`/`done` **且**可见屏出现滚屏横幅（`New activity · ↓ Back to bottom · esc`）时，才先发 `agent send-keys <pane> esc` 贴底再读屏。
   3. **`done` 不等于任务成功（#8）**：Codex 5h 限流时 `herdr agent wait` 会静默返回 `done`。每次完成后先读可见屏核对是否出现限流横幅（兼容 `Inherit` 会话），并核对 `ah sessions --running --json` 的 `quota_exhausted` 与真实磁盘产出（`git status` / `git diff`）。
   4. **配额耗尽默认询问，授权才切（#8）**：发现限流时先只读查 `ah accounts list --session <ID> --usage --json`（只采信 `usage_available: true`）并向用户汇报选项；**未经明确授权禁止自动执行 `ah accounts switch --yes` 或 `ah edit --restart --yes --model ...`**；切号后仅对结果 `state == "switched"` 的目标窗格发 `Continue`，未确认或已关闭窗格需重开同一会话核对登录态。
   5. **身份冲突与交付验收红线（#4、#10）**：**未经用户明确确认禁止执行 `ah reassociate --yes`**；**绝不盲信下游 `PASS` 自报**，必须核查测试脚本环境假设与真实 `git diff`。
4. **Reference 索引**：新增指向 `references/orchestration-playbook.md` 的条目。

### 3.2 新增 `bridge/skills/agent-harbor/references/orchestration-playbook.md`
系统沉淀多会话实战方法论（对应 #5、#6、#10）：
- **会话拆分原则**：紧耦合（同改共享结构体/接口）放同一会话防接口漂移；解耦阶段（`@sync`、`@core`、`@tui`、`@e2e`、`@review`）拆独立短生命周期会话，使用 `--role` 挂载调用树；并行修改代码时必须配独立 `git worktree`。
- **Context Hygiene 与防 auto-compact 规程**：
  - 在每个提交节点执行 `ah context --json <SESSION_ID>` 检查 `used_of_limit_percentage`。
  - 软阈值 ~60%（完成当前干净提交后主动 `ah stop-session --yes` 回收），硬阈值 ~75–80%（立即收尾提交，避免拖入中途自动压缩）。
  - 下一阶段基于最新 commit SHA + 规格文档起全新干净会话。
- **叶子 worker 防嵌套提示词完整模板**：涵盖实现 worker、只读审阅 reviewer、独立 e2e verifier 的标准开头约束及边界。
- **主编排独立核验清单**：核对 commit SHA、`git diff --stat`、未提交残留、测试脚本是否注入了非真实终端环境变量（如 `HERDR_BIN_PATH`）掩盖外部终端回归。

### 3.3 更新 `bridge/skills/agent-harbor/references/herdr-panes-and-messaging.md`
- 统一更新现有示例与超时/`blocked` 处理规程（修复 P2 #9）：
  1. `agent prompt --wait` 超时（退出码 1）或返回 `blocked` 时，先用 `herdr agent read "$pane_id" --source visible --lines 45` 检查实时可见屏；`working` 态切勿调 `recent-unwrapped`、切勿重发 prompt、切勿发 `esc`，改用 `herdr agent wait "$pane_id" --timeout 600000` 续等；`blocked` 态按安全边界向用户汇报审批弹窗。
  2. 确认 `agent_status` 为 `done`/`idle` 后，先看可见屏：若顶部/底部出现 `New activity · ↓ Back to bottom · esc` 滚屏提示，再发 `herdr agent send-keys "$pane_id" esc` 贴回底部，随后读 `visible` 或 `recent-unwrapped`。
- 同步更新发现运行会话的示例为 `ah sessions --running --json`。

### 3.4 更新 `bridge/skills/agent-harbor/references/edit-resume-and-stop.md`
- 补全 `ah show <SESSION_ID>` / `ah show --json <SESSION_ID>` 排障用法。
- 补充 `ah reassociate` 快捷模式说明与严格边界（仅用户明确确认后使用）。
- 新增 **Quota exhaustion, account switching (`ah accounts`) & model hot-swap** 小节（#8，修复 P1 #3）：
  - 识别静默 `done` 限流（可见屏限流横幅 + `quota_exhausted`）；
  - 只读查余量：`ah accounts list --session <ID> --usage --json`（确认 `usage_available: true`）；
  - 获授权后在线切号续跑：`ah accounts switch --session <ID> <ACCOUNT_KEY> --yes --json`（同 Profile 所有 Native 与 joined-Magpie Codex 会话必须 idle）→ 检查返回的 `sessions` 数组，**仅当目标 worker 的 `state == "switched"` 时**才在原窗格发 `Continue` 续跑；若为 `"not confirmed"` 或 `"closed"`，需通过 `ah resume --pane` 重开同一对话并核验登录态；
  - 获授权后原地热切三方模型：**仅适用于既有 Magpie 连接会话**（不能把 Native 会话直接切换为 Magpie），执行 `ah edit --restart --yes --model "<PROVIDER/MODEL>" <SESSION_ID>`（保留精确 UUID；提示 Codex TUI 仍可能显示原原生账号 `<5%` 横幅，实际流量已走三方路由，以 `ah show` / `codex_status.billing.kind` 为准）。

---

## 4. 验收标准与测试矩阵

### 4.1 单元测试与 CLI 集成测试（`go test ./...` 隔离环境全绿）
1. **`ah sessions` 测试**：
   - 默认隐藏 `archived: true`，`--all` 包含；
   - `--running`、`--health ready|needs_review|not_checked`、`--client`、`--dir`、`--parent`、`--limit` 单条件及组合条件正确过滤；
   - `--json` 返回精简 `sessionSummary`（空集返回 `[]`），`--full` 返回完整 `sessionView`，`--full` 不带 `--json` 报错；
   - 过滤掉受管运行会话时，同一 pane 不会被误报为 `external:...`；
   - External 行 `health == "not_checked"`（不被 `--health ready` 误匹配）；`mergeHerdrAgents` 产生的实时 `conversationAssociationWarning` 不被 `deriveSession` 覆盖；
   - 文本输出在 Codex / AGY / Claude 下均显示 `Pane`、通用 `Conversation`，冲突态并列显示 `Saved ID` 与 `Conflict ID`。
2. **`ah show` 与冲突 schema 测试**：
   - `ah show --help` 返回退出码 0 且打印用法（不再报 `session no longer available`）；
   - `ah show <ID>` 输出人类可读摘要（清晰区分 `Live ID` / `Saved ID` / `Conflict ID` 与 `Conflict At`）；`ah show --json <ID>` 与 `ah show <ID> --json` 输出完整 `sessionView`；
   - 冲突写入设置 `conflicting_reference` 与 `conflict_at`（重复同冲突轮询不覆写 `conflict_at`），且旧记录仅含 `observed_reference` 时向后兼容可读。
3. **`ah reassociate` 与 `identity_warning` 测试**：
   - `identity_warning` 文案不含过时 `--development-query`，提示先核对运行窗格、停机后用 TUI `Enter` 或 `ah reassociate`；
   - `--keep-saved` 与 `--accept-observed` 在冲突态（含 Codex 遗留冲突）下均复用 `recoveryCandidates` 与 `validClientReference` 校验、写入 `Reassociations` 审计历史、清空冲突字段；
   - 无冲突或证据矛盾时 `--accept-observed` 拒绝；目标会话活跃、Herdr 发现失败（`DiscoveryWarning != ""`）或目标对话被其他活跃/实时会话占用（`recoveryOccupied` 与写锁内 `activeDuplicateConversation`）时均拒绝；
   - 旧位置参数模式 `SESSION_ID REFERENCE_JSON REVIEW_REASON`（含首次为无保存 ID 遗留记录建立引用）保持完整向后兼容。
4. **`codex_status.quota_exhausted` 与 `ah accounts` 测试**：
   - 新鲜快照（`<= 10m`）且 `official`/`magpie_quota` 且 `rem_5h <= 0` 或 `rem_7d <= 0` 时 `quota_exhausted == true`；
   - 过期快照（`> 10m`）、空快照或 `magpie_balance` 路由下 `quota_exhausted == false`；
   - `ah accounts list` 默认/显式 `--profile`/`--session` 与 `--usage`/`--json` 输出不含 token/凭证，按 `account_key` 合并 `--usage` 并将 `Refresh.Status != "ok"` 标为 `usage_available: false`；
   - `ah accounts switch` 缺少 `--profile`/`--session` 或缺少 `--yes` 直接拒绝；同 Profile 存在多个 `working` 会话时返回明确阻断错误与完整忙碌会话列表；全员 idle 时切换成功并返回每窗格 `state`/`detail`。
5. **`ah stop-session` 竞态测试**：
   - 模拟 `closeStoppedPane` 首次遇到 `pane has other foreground work`、随后在共享 250ms deadline 内 `pane.get` 返回 `errPaneNotFound`（同 socket）：验证返回 `nil`（退出码 `0`）；
   - 模拟 `pane.get` 返回不同的 `terminal_id`（pane 被复用）或 250ms 后原终端仍在运行：验证立即/超时安全拒绝，不误关 pane，且总耗时严格受 250ms 边界控制。
6. **技能内嵌与同步测试（`bridge/skill_test.go`）**：
   - 更新预期打包文件数为 **6 个**（新增 `references/orchestration-playbook.md`），更新 `SKILL.md` 行数上限断言为 `<= 100` 行；
   - 校验 `ah skill` 打印新版 `SKILL.md`、`ah skill sync` 同步全部 6 个文件并验证关键红线、防嵌套模板、`ah show`、`ah accounts` 与 `orchestration-playbook.md` 内容存在。

### 4.2 既有测试与脚本迁移清单
由于 `ah show` 默认改为可读摘要且 `ah sessions --json` 默认改为隐藏归档的精简摘要，需同步迁移仓库内依赖旧默认输出的测试：
- `ah show <ID>` → `ah show --json <ID>`（需解析 JSON 字段的测试）：`bridge/service_test.go`、`bridge/sessions_v2_test.go`、`bridge/reassociation_test.go`、`bridge/replacement_acceptance_test.go`（`bridge/claude_stage1_test.go` 可检查可读摘要或 `--json`）。
- `ah sessions --json` → `ah sessions --json --full --all`（需读取 `recovery`/`codex_session_id`/`process_group`/`archived` 等完整 `sessionView` 字段的测试）：`bridge/main_test.go`、`bridge/sessions_v2_test.go`、`bridge/tests/e2e_local.py`、`bridge/tests/e2e_package.py`、`bridge/tests/app_acceptance.py`、`bridge/tests/query_recovery_real.py`、`bridge/tests/sessions_organize_popup.py`、`bridge/tests/sessions_stopped_preview.py`、`bridge/tests/sessions_live_preview.py`、`bridge/tests/sessions_real.py`、`bridge/tests/stop_remove_clients.py`、`bridge/tests/accounts_popup.py`、`bridge/tests/fixture_negative_ui.py`、`bridge/tests/replacement_negative_ui.py`、`bridge/tests/settings_popup.py`。
- 使用独立临时目录编译出的 `ah` 二进制，在隔离测试环境中实跑 `ah sessions` / `ah show` / `ah reassociate` / `ah accounts` / `ah skill sync` 验证真实退出码与输出格式。
