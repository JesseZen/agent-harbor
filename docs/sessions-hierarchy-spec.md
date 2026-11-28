# Sessions 父子调用树与折叠冒泡设计规格

状态：已通过 Sol 6.2 High 设计审阅并修订，实施中（分支 `feat/sessions-hierarchy`）。

## 1. 目标与范围

让 Agent Harbor 的 Sessions 列表能清晰呈现多 Agent 之间的**主从调用层级**（Agent A 调起 Agent B，以及 B 调起 C），替代当前的纯平铺排列，同时保持 Harbor 既有双栏预览、窄屏回退、状态语义和键盘习惯不退化。

本期范围：
- 自动记录父子会话关系（`parent_session_id` / `root_session_id`）及可选短角色名（`role`）。
- Sessions 列表默认按**任务簇树（Tree）**展示，支持一键切回平铺（`Flat`）。
- 跨生命周期归组（父活子停不拆散）、折叠状态冒泡（`◆1 +4` / `⚠1 +4` / `◐2 +3` / `+3`）、2 层视觉深度上限与严格状态列对齐。
- `ah new` 增加可选 `--role` / `--standalone` / `--parent`，`ah sessions --json` / `ah show` / `i Details` 透出关系字段；同步补充 `bridge/agent_harbor_skill.md`。

明确不做（本期范围外）：
- 平级 Team/Swarm 粗轨模式与双向互聊箭头 `↔`（底层 Herdr 目前为一主一从同步调用，待未来引入异步收件箱后再扩展）。
- 右栏重复展示 `↑` / `↓` 父子箭头行（左栏树已直观呈现，避免挤占终端预览空间）。
- 基于血缘的 `stop-session` 权限拦截（沿用现有停止与移除逻辑）。

---

## 2. 数据模型与持久化

### 2.1 会话字段与权威存储

`sessions.json` 为唯一持久化权威（已有 `marshalSessionsPreservingUnknown` 保护未知字段，不改动 `session_organization.json`，避免取消 Pin/Archive 时清除组织条目导致关系丢失）。

在 `bridge/store.go` 的 `session` 结构体新增 3 个可选字段（均带 `omitempty`，兼容既有 v2/v3 状态文件，不提高 `Version`）：

```go
ParentID string `json:"parent_session_id,omitempty"`
RootID   string `json:"root_session_id,omitempty"`
Role     string `json:"role,omitempty"`
```

- `ParentID`：直接创建该会话的父会话 ID（32 位小写十六进制）。
- `RootID`：**创建时的历史根会话 ID**。若父会话本身无 `RootID`，则 `RootID = ParentID`；否则继承父会话的 `RootID`。当历史祖先被归档或删除时，`RootID` 保持历史记录不变，列表当前展示树根由当前可见父链动态计算。
- `Role`：可选短角色词（例如 `api`、`audit`、`review`、`research`）。写入前规范化：去除首尾空白及单个前导 `@`，要求 1–16 个可见字符、不含空白与控制字符。

### 2.2 事务一致性与 JSON 输出

- 父记录的存在性、未归档状态校验以及 `RootID` 推导，全部在 `createSessionIntent` 的**同一次 `withSessions` 写锁事务**内完成。
- `ah sessions --json`、`ah show <ID>` 通过内嵌 `session` 自动输出 `parent_session_id`、`root_session_id`、`role`（无值时省略）。
- `ah new --pane --json` 的 `newSessionOutput` 同步增加 `parent_session_id`、`root_session_id`、`role`（`omitempty`）。

---

## 3. 自动父会话识别与 CLI 标志

### 3.1 启动环境注入

在 `bridge/launch.go` 启动任何受管客户端进程（Codex / AGY / 其他 neutral native CLI）时，向 `cmd.Env` 注入：

```text
AGENT_HARBOR_SESSION_ID=<s.ID>
```

并将其加入 `keptProcessVariables`（`bridge/process_facts.go`），确保受管终端内运行的任意 CLI 子进程执行 `ah new` 时都能稳定识别自身所属会话，不依赖上游 Herdr 改动。

### 3.2 `ah new` 参数与自动归属

在 `bridge/session_commands.go` 的 `newSessionCommand` 增加三个可选参数：
- `--role ROLE`：为子会话设置短角色标签（如 `--role audit`）。
- `--standalone`：显式创建独立顶层会话，跳过自动父会话继承。
- `--parent SESSION_ID`：显式指定父会话 ID（与 `--standalone` 互斥；需为合法且存在、未归档的会话 ID）。

当既未传 `--standalone` 也未传 `--parent` 时，`ah new` 按以下顺序自动识别父会话：
1. 读取环境变量 `AGENT_HARBOR_SESSION_ID`（优先）或 `AGENT_HARBOR_BRIDGE_SESSION`；若为合法 ID 且在 `withSessions` 事务内存在未归档记录，则作为父会话。
2. 兜底兼容升级前已在运行的旧 pane：仅当存在 `HERDR_PANE_ID` 且 `HERDR_SOCKET_PATH` 匹配当前 managed socket 时，核验当前 socket 身份（`HerdrSocket` + `HerdrSocketIdentity`）与进程仍在运行（`processGroupActive(s.ProcessGroup)` 或受管运行中），查找唯一匹配的未归档活动会话作为父会话；**绝不**将旧 pane 中已停止会话误判为父会话。匹配不唯一时不猜测，按独立会话创建。

**弹窗边界**：用户在 TUI 弹窗中按 `n` 打开 `New session` 手动创建会话时，默认创建独立顶层会话，**不**自动继承呼出弹窗时所在 pane 的会话 ID。

### 3.3 Skill 同步

在 `bridge/agent_harbor_skill.md` 的 `ah new` 常用标志列表中轻量补充 `--role`、`--standalone` 与 `--parent`，并说明 `ah new --pane` 在受管会话内调用时会自动记录父子关系（`ah sessions --json` 返回 `parent_session_id` / `root_session_id` / `role`）。

---

## 4. 树构建、跨状态归组与折叠策略

### 4.1 建树与顺序（先建树定组，再搜索过滤）

- 仅对主视图中**非 External、非 Archived** 的受管会话建树（`Archived` 子视图与 `External` 分组保持扁平）。
- 若会话 `s` 的 `ParentID` 指向当前非归档集合内存在的另一条非 External 会话，且沿父链追溯不构成环，则 `s` 挂到该父节点下；否则（父已删除、父已归档、或无 `ParentID`）作为当前可见树的顶层根展示。
- 同一父节点下的子会话排序：保留既有活跃时间先后顺序，且在 `Active` 簇内将**已停止的子会话排在活跃子会话之后**。
- **先建树定组，再搜索过滤**：先在完整非归档集合上建树并决定每棵树进入 `Active` 还是 `Stopped`，之后再执行 `m.filter` 匹配（搜索文本额外包含 `s.Role`）。若某棵树中任一后代命中搜索词，则保留命中项及其全部祖先并临时展开其祖先链，且**绝不改变该簇原本所在的 `Active` / `Stopped` 分组**。

### 4.2 跨生命周期归组（父活子停不拆散）

以**整棵树（Cluster）**为归组单元决定进入 `Active` 还是 `Stopped`：
- 只要树中（根或任意后代）存在至少 1 个活跃会话（`Running || Runtime.Presence == "observed"`），**整棵树留在 `Active` 组**。已停止的子会话保留在父节点下方（显示原有 `■` 状态）。
- 仅当整棵树全部停止时，整棵树一起进入 `Stopped` 组。
- `Active` / `Stopped` 分组栏右侧数字（`Meta`）统计该组内的**全部会话总数**（含当前折叠隐藏的后代，不因折叠跳变）。
- `Pin` 置顶：若簇内根节点或任一成员被置顶，整个簇按 `pinFirst` 上浮至组顶部，不把子节点从父树中撕裂。

### 4.3 与既有 `Show N more` 组内折叠的协同

`foldSessionGroup` 在 Tree 模式下按**顶层簇**为原子单元切分 `head` 与 `tail`（绝不把一棵树从中间劈开）：
- 判断整簇是否可折叠时，**按每个成员自身所处状态分别调用 `sessionRowCollapsible`**（运行中成员按 `"active"` 判定，已停成员按 `"stopped"` 判定）：只要簇内任一成员不可折叠（如 `Working`、`Blocked`、`Starting`、`Pinned`、需要关注诊断等），整簇留在 `head`；仅当整簇所有成员均可折叠时，该簇才计入 `groupCollapseLimit`（5）并在超限后进入 `tail`。
- `▸ Show N more` 中的 `N` 统计隐藏的顶层簇或会话总数（与现有语义保持清晰一致：隐藏的会话数）。
- 若 `keepSelectedID` 落在 `tail` 中某簇的任一成员上，整簇保留在 `head` 且临时展开其祖先路径。

### 4.4 展开/折叠默认规则与焦点联动

- `harborModel` 维护：
  - `nodeCollapsed map[string]bool`：按父会话 ID 记录用户显式折叠态（`true` = 折起，`false` = 展开）；后台刷新不重置。
  - `flatSessions bool`：默认 `false`（Tree 模式），按 `t` 切换至 `Flat` 模式。
- 默认状态（`nodeCollapsed` 中无显式记录时）：
  - `Active` 组内的父会话**默认展开**；
  - `Stopped` 组内的父会话**默认折叠**（历史任务簇默认收成 1 行）。
- 焦点保持规则：
  - 清除搜索、切回 Tree 或后台自动刷新时，若 `keepSelectedID` 指向折起子树中的后代，自动按 ID 保住它（临时展开其祖先链直到该后代可见）。
  - 用户主动按 `Space`、`z`、`Z` 或点击折叠箭头收起当前选中后代的祖先时，先将选中目标切换为那个仍可见的父行，再执行折叠。
  - `z` 在 `Show N more` 展开组内继续优先执行既有 `collapseCurrentGroup()` 并回到 `toggle:<groupID>` 行。

---

## 5. 视觉呈现、列宽预算与对齐规则

### 5.1 宽屏双栏（`width >= 90 && body >= 12`，左栏 32–55 列）

```text
Active                                   11 │ @audit 安全审查                  ◆ Blocked
    ● 📌 线上报警排查                       │ pay-service · codex · Magpie · gpt-6.2
  ▾ ◐ 支付模块重构                          │ ──────────────────────────────────────────
    ├─ ◐ @api   重写下单接口                │ 正在核对订单回调验签逻辑...
>   ├─ ◆ @audit 安全审查                    │
    │  └─ ● @log 拉取审计日志               │ 发现 1 处越权风险：/v2/refund 未校验租户 ID
    └─ ■ @docs  生成接口文档                │
  ▸ ◐ 首页性能优化                   ◐2 +3  │ Waiting for permission:
    ● 日常问答                              │ Run `git diff services/refund.go`? [y/N]
Stopped                                   5 │
  ▸ ■ 登录页改版                        +3  │
    ■ 数据库迁移脚本               [Review] │
```
*(上例计数：`Active` 含 `线上报警排查` 1 + `支付模块重构` 含 4 子共 5 + `首页性能优化` 含 3 折起子共 4 + `日常问答` 1 = 11；`Stopped` 含 `登录页改版` 含 3 折起子共 4 + `数据库迁移脚本` 1 = 5。)*

关键对齐与列宽预算规则：
1. **无树零回归**：当当前列表在 Tree 模式下**没有任何带子节点的父会话**（或处于 `Flat` / `Archived` 模式）时，不预留折叠列，渲染与现有平铺界面 100% 一致。
2. **有树时状态点严格垂直对齐**：当存在至少 1 个父子簇时，所有顶层会话统一在光标 `> `（2 列）后预留 2 列折叠位（共 4 列前缀）：
   - 有子节点的顶层会话：`▾ `（展开）或 `▸ `（折叠），标题使用 `Bold(true)`。
   - 无子节点的独立顶层会话：`  `（2 格空白），状态圆点与父会话状态圆点严格对齐在同一列。
3. **子节点缩进与 2 层深度上限**：
   - Depth 1：光标 2 + `  ├─ ` / `  └─ `（5 列）→ 前缀 7 列
   - Depth 2：光标 2 + `  │  ├─ ` / `     └─ `（8 列）→ 前缀 10 列
   - Depth ≥ 3：不再继续右移缩进，停留在 Depth 2 起始列，连接符改为 `↳ `（ASCII `> `）。
   - 树连接线使用 `muted` 低对比度色，不抢标题焦点。
4. **折叠状态冒泡（仅在折叠态 `▸` 显示，展开态 `▾` 右侧不堆数字）**：
   - 左侧状态圆点**始终只表示父会话自身状态**。
   - 折叠时统计隐藏后代的总数 `total`、`Blocked` 数 `blocked`、需要关注诊断数 `attention`（`sessionNeedsAttention`）与 `Working` 数 `working`，按紧急度单选最高信号 + `+total`：
     - `blocked > 0`：红 `◆<blocked>` + 灰 `+<total>`（例：`◆1 +4`）
     - 否则 `attention > 0`：琥珀 `⚠<attention>` + 灰 `+<total>`（例：`⚠1 +4`）
     - 否则 `working > 0`：橙 `◐<working>` + 灰 `+<total>`（例：`◐2 +3`）
     - 否则：灰 `+<total>`（例：`+3`）
5. **拥挤时的列宽预算与省略顺序**（宽屏最窄左栏 32 列、窄屏弹窗约 45 列）：
   - 统一按终端显示单元格计算：`usable = lineW - prefixW - iconSpace(2) - pinW - rightW`。
   - 省略顺序（优先保状态图标、可读标题与诊断标签）：
     1. 剩余标题宽 `< 8` 列时先省略 `@role`；
     2. 仍 `< 6` 列且同时存在折叠冒泡与诊断标签时，先省略折叠冒泡保留诊断标签；
     3. 同名消歧后缀按既有逻辑先于标题截断；
     4. 标题以 `ansi.Truncate(..., "…")` 单行截断，绝不换行或溢出 `lineW`。

### 5.2 窄屏单栏（`< 90` 列，如外层 `60×24` 对应约 45 列弹窗）

```text
Active                                     11
    ● 📌 线上报警排查                    Idle
  ▾ ◐ 支付模块重构                    Working
      pay-service  codex  Magpie
    ├─ ◐ @api 重写下单接口            Working
         pay-service  codex  Magpie
>   ├─ ◆ @audit 安全审查              Blocked
         pay-service  codex  Magpie
    │  └─ ● @log 拉取审计日志            Done
           pay-service  codex  Magpie
    └─ ■ @docs 生成接口文档           Stopped
         pay-service  codex  Magpie
  ▸ ◐ 首页性能优化              ◐2 +3 Working
      web-app  codex  Native
Stopped                                     5
  ▸ ■ 登录页改版                   +3 Stopped
      web-app  codex  Native
```

- 第 1 行沿用相同树前缀、状态点对齐、折叠冒泡与右对齐文字状态（空间紧时先省 `@role`，再省冒泡摘要，保证状态词与标题可读）。
- 第 2 行元数据缩进对齐到第 1 行图标/名称起始列（深度封顶至 8 列），避免撞到左侧竖线。

### 5.3 `i` Details 视图

仅当会话存在 `ParentID`、`Role` 或子会话时，在 `WORKSPACE` 分区中补充：
- `Role`：`@<role>`（若有）
- `Parent`：父会话名称与短 ID；若父已归档标 `(archived)`，若父记录已删除标 `removed (<shortID>)`
- `Lineage`：深度 ≥ 2 或历史根与当前可见根不同时展示完整祖先路径
- `Subagents`：直接子会话数及活跃/阻塞摘要（若有子节点）

普通独立会话的 Details 输出零改动。

### 5.4 `NO_COLOR` 与 ASCII 降级

- `NO_COLOR`：保留 `▸`、`▾`、`├─`、`└─`、`│`、`↳`、`◆`、`⚠`、`◐` 等字形，去色后所有层级与折叠冒泡依然清晰可辨。
- `AGENT_HARBOR_ASCII=1` / `TERM=dumb`：
  - `▸` → `>`、`▾` → `v`、`├─` → `|-`、`└─` → `` `- ``、`│` → `|`、`↳` → `>`
  - 折叠冒泡：`◆1` → `!1`、`⚠1` → `!1`、`◐2` → `~2`、`+3` → `+3`

---

## 6. 键盘与鼠标交互

避开 Harbor 顶层 Tab 已占用的 `h/l` 与 `←/→`：
- `Space`：
  - 光标在有子节点的父行上：切换该节点的展开/折叠。
  - 光标在子行上：折叠其直接父节点，并将光标移动到该父节点。
  - 光标在 `Show N more` 切换行上：展开/折叠该分组。
- `z`：
  - 若当前处于 `Show N more` 展开态，维持既有行为（收起分组并回到 `toggle:<groupID>`）。
  - 否则，若当前位于已展开的父行或任意子行，收起对应父子树并将光标移至父行。
- `Z`：一键折叠所有展开的父子树（若已全部折叠，则全部展开）；若当前选中的后代因全部折叠而隐藏，先把焦点移至其顶层可见父行。
- `t`：切换 `Tree` / `Flat` 列表视图，并给出简短 `notice`（`Sessions: flat view` / `Sessions: tree view`）。
- **鼠标点击优先级**：
  - `uiPage.target` 按注册顺序返回第一个命中的矩形。对带子节点的父行，将折叠箭头区域与整行拆成**互不重叠**的两个热区（先注册箭头热区 `fold:<sessionID>`，再注册右侧内容热区 `session:<sessionID>`），保证单击当前选中父行的折叠箭头只切换折叠、单击同行标题仍触发 Enter 进入终端。
- **底栏与 Help**：当选中行可折叠/展开时，底栏按宽度条件展示 `Space Fold` / `Space Expand`，有层级时展示 `t Flat` / `t Tree`；`?` Help 同步说明 `Space`、`z`/`Z`、`t` 及折叠冒泡格式。

---

## 7. 验证计划

1. **Go 单元测试（含 `-race`）**：
   - 持久化与事务：`ParentID`/`RootID`/`Role` 在 `sessions.json` 同事务写入与校验；`--role` 规范化与非法值拒绝；`--standalone` 与 `--parent` 互斥；Pin/Archive/Unarchive/Rename 保留关系。
   - 自动继承：`AGENT_HARBOR_SESSION_ID` 优先、运行中旧 pane `HERDR_PANE_ID`+socket 身份兜底（已停旧会话不误挂、多匹配不误挂）、弹窗 `New session` 不误继承。
   - 树引擎：先建树定组再过滤、父活子停与父停子活留在 `Active`、全停进 `Stopped` 默认折叠、`Pin` 整簇上浮、`Show N more` 按成员自身状态判定整簇折叠资格且不腰斩树、环保护、孤儿提升与历史 `RootID` 保留、深度 ≥ 3 拍扁、搜索展开祖先、折叠冒泡优先级（`◆` > `⚠` > `◐` > `+N`）。
   - 渲染与交互：`160×45`、`100×30`、`80×24`、`60×24` 与 `45×15` 零溢出校验；有树状态点列对齐、无树零回归；`Space`/`z`/`Z`/`t` 与 `fold:` 点击互不干扰 Enter；`NO_COLOR` 与 `AGENT_HARBOR_ASCII=1`。
2. **隔离真机 Herdr/tmux 弹窗验收**：
   - 隔离 HOME / state / socket / 进程下，用编译版 `agent-harbor` 在 `160×45`、`100×30`、`80×24`、`60×24` 采集树展开、折叠冒泡、窄屏、Details 与 Flat 切换脱敏 ANSI；使用 `bridge/tests/render_terminal.cjs`（针对含树枝竖线的单栏不误用 `--check-divider`，直接核验行宽、列对齐与 PNG 视觉）。
3. **审计文档同步**：更新 `docs/ui-flow-audit.md` 与 `docs/ui-visual-review.md`。
