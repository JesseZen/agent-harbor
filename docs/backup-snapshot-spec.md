# Agent Harbor 安全快照、云网盘增量备份与跨机恢复规格（Snapshots & Backup）

状态：草案待审阅 · 分支 `feat/backup-snapshot`（基线 `main` `09d233b`） · 目标平台：Linux 优先（兼顾 macOS 本地工作区与隔离验收）。

本规格定义 Agent Harbor 的“时光机（Time Machine）”安全快照、周期性块级增量同步、同机误操作/升级回滚与临时机销毁后的异机恢复重绑定机制。术语沿用 [glossary.md](glossary.md)，目录与身份边界遵循 [profile-contract.md](profile-contract.md)、[runtime-state.md](runtime-state.md) 与 [tui.md](agents/tui.md)。

---

## 1. 目标、定位与非目标边界

### 1.1 核心目标
1. **统一存储后端（云网盘 + 对象存储 + 外接 SSD/NAS）**：底层采用 `restic` 作为块级去重、多版本快照与客户端强加密引擎，并通过 `restic -r rclone:<remote>:<path>` 无缝接入云网盘（OneDrive、Google Drive、Dropbox、WebDAV、OpenList/Alist 挂载网盘等），同时原生支持本地目录/外接 SSD（`/mnt/ssd/...`、`/Volumes/...`）、SFTP（`sftp:...`）与 S3 兼容对象存储（`s3:...`）。
2. **准实时自动保护（定时 + 关键节点打点）**：支持后台单实例守护进程按分钟间隔自动增量快照，并在 `ah stop` / `ah stop-session` 停机及 `ah update` 升级前自动创建带标签的安全还原点。外接硬盘未挂载时自动静默跳过并记录状态，不误建挂载点空目录、不阻塞主流程。
3. **同机时光机回滚（Rollback）与异机一键复活（Cross-host Restore & Rebind）**：
   - **同机回滚**：误删配置、错误更新或 Agent 改坏环境后，先自动打一个 `pre-rollback` 兜底快照，再按选定时间点回滚并重算目录身份。
   - **异机复活**：18 小时临时容器/远端机销毁后，在新 Linux 机器通过 `ah restore` 一键拉回 Harbor 状态、隔离 Profile（Codex / Claude 对话历史与配置）及关联项目源码，**显式执行 Harbor 原生重绑定（Rebind）**——生成新机 `WorkspaceID`、重算磁盘 `fsid/vol + inode` 身份、清洗旧机死亡进程/Socket 字段、支持项目路径重映射并重装隔离 Profile 的 Herdr hooks，使历史会话直接回到 `Stopped` 可恢复状态。

### 1.2 明确不做（防范围膨胀边界）
- **不做多机并发双写合并（Multi-writer Sync / CRDT）**：一个备份仓库同一时期对应单一写入工作区（Single Writer）。跨机迁移使用显式 `ah restore` 接力；若另一台不同 `WorkspaceID` 的机器尝试向已有快照仓库执行 `ah backup now`，默认阻断并要求显式传 `--allow-new-writer` 确认接管。
- **不做活进程内存热迁移（CRIU / PTY 续接）**：恢复后所有曾处于运行态的会话统一归入已停止（`historical_exit`），按 Harbor 既有确认流 `resume` 续接上一轮已落盘对话。
- **不导出/注入操作系统钥匙串，也不篡改上游内部数据格式**：
  - 存储在 macOS Keychain 或 Linux Secret Service 内的凭据（如 Antigravity CLI 官方 Google 登录态）不在文件备份范围内，新机恢复后由用户重新登录客户端；
  - 凭据开关（`include_credentials`）严格定义在**可观测宿主文件路径边界**（见 §2.3），绝不解析或改写 Magpie `data/` 内部私有数据库/JSON 字段，也绝不静默改写 Codex rollout `.jsonl` 或 Claude `.jsonl` 对话正文。
- **本期发行包不内置捆绑 `restic` / `rclone` 二进制**：通过明确的环境变量覆盖、`<bridgeHome>/cli-bin/`、随包同级目录与系统 `PATH` 探测外部工具，由 `ah backup status` 给出缺失诊断与安装指引。

---

## 2. 存储布局、安全边界与快照采集规则

### 2.1 `<bridgeHome>/backup/` 私有目录结构
所有目录权限强制 `0700`（非符号链接），文件权限强制 `0600`（通过原子写落盘）：

| 路径 | 是否纳入快照 | 用途 |
| --- | --- | --- |
| `backup/backup.json` | 是（脱敏配置） | 仓库 URI、调度间隔、包含策略、保留策略、项目白/黑名单（不含任何密钥明文） |
| `backup/repo.key` | **否（严禁入包）** | 托管保存的 `restic` 仓库加密口令（单行，通过 `RESTIC_PASSWORD_FILE` 传递给子进程） |
| `backup/backend.env` | **否（严禁入包）** | 可选后端环境变量文件（`KEY=VALUE`，仅注入 `restic`/`rclone` 子进程环境，CLI/UI 仅回显键名） |
| `backup/status.json` | 否（本地运行态） | 最近一次备份尝试时间、成功时间、快照短 ID、触发源、状态、耗时、新增字节与告警列表 |
| `backup/backup.lock` | 否 | `flock(LOCK_EX)` 跨进程互斥锁，串行化 `init`、`now`、`prune` 与 `restore` |
| `backup/daemon.lock` / `daemon.json` | 否 | 后台定时快照守护进程单实例锁与元数据（`pid`、`started_at`、`workspace_id`、`interval_minutes`） |
| `backup/stage/` | 作为快照源根 | 固定路径的本地一致性采样暂存目录（每次运行前清空重建、上传结束后立即清理） |

#### `backup.json` 结构（Version 1）
```go
type backupRetention struct {
    KeepLast   int `json:"keep_last,omitempty"`
    KeepHourly int `json:"keep_hourly,omitempty"`
    KeepDaily  int `json:"keep_daily,omitempty"`
    KeepWeekly int `json:"keep_weekly,omitempty"`
}

type backupConfig struct {
    Version                int             `json:"version"`
    Repository             string          `json:"repository"`
    PasswordFile           string          `json:"password_file,omitempty"` // 为空时默认使用 <bridgeHome>/backup/repo.key 或 RESTIC_PASSWORD_FILE
    RcloneConfig           string          `json:"rclone_config,omitempty"`
    WriterWorkspaceID      string          `json:"writer_workspace_id,omitempty"`
    ScheduleMinutes        int             `json:"schedule_minutes"`        // 0=仅手动/事件触发；启用时合法范围 5..1440
    AutoOnStop             bool            `json:"auto_on_stop"`            // 默认 true
    AutoPreUpdate          bool            `json:"auto_pre_update"`         // 默认 true
    IncludeCredentials     bool            `json:"include_credentials"`     // 默认 false
    IncludeProjects        bool            `json:"include_projects"`        // 默认 true
    IncludeSharedSkills    bool            `json:"include_shared_skills"`   // 默认 true（~/.agents/skills）
    IncludeExistingClients bool            `json:"include_existing_clients"`// 默认 false（显式开启才采集共享现有客户端根）
    RespectGitignore       bool            `json:"respect_gitignore"`       // 默认 true
    MaxFileSizeMB          int             `json:"max_file_size_mb"`        // 默认 100（0 表示不限）
    ExtraProjectDirs       []string        `json:"extra_project_dirs,omitempty"`
    ExcludedProjectDirs    []string        `json:"excluded_project_dirs,omitempty"`
    Retention              backupRetention `json:"retention"`
}
```
默认保留策略：`KeepLast: 10, KeepHourly: 24, KeepDaily: 7, KeepWeekly: 4`。

### 2.2 外部工具解析与子进程口令传递契约
1. **可执行文件探测优先级**（均校验常规可执行文件而非目录）：
   - `restic`：`AGENT_HARBOR_RESTIC_BIN` → `<bridgeHome>/cli-bin/restic/restic` → Harbor 可执行同级目录 `restic` → `PATH` 中的 `restic`。
   - `rclone`（仅当 `repository` 以 `rclone:` 开头时必需）：`AGENT_HARBOR_RCLONE_BIN` → `<bridgeHome>/cli-bin/rclone/rclone` → Harbor 可执行同级目录 `rclone` → `PATH` 中的 `rclone`（注入 `PATH` 确保 `restic` 子进程能调到该 `rclone`）。
   - `sqlite3`（用于在线热备 SQLite）：`AGENT_HARBOR_SQLITE3_BIN` → `PATH` 中的 `sqlite3`。
2. **口令与凭据安全红线**：
   - **严禁**通过命令行参数（如 `--password`）传递口令，也**严禁**在错误消息、日志、`status.json` 或 `backup.json` 中拼接或回显口令与 `backend.env` 的值。
   - 口令文件（`PasswordFile` 或托管 `backup/repo.key`）打开前使用 `O_RDONLY|O_NOFOLLOW` 校验为常规文件、权限 `perm & 0077 == 0`、大小 `1..4096` 字节且去除首尾换行后非空，通过环境变量 `RESTIC_PASSWORD_FILE=<path>` 传给 `restic`。
   - 若配置了 `RcloneConfig`，校验为常规文件（非目录）并注入 `RCLONE_CONFIG=<path>`。
3. **外接 SSD / 本地路径未挂载保护**：
   - 判定本地路径仓库：不带 `rclone:`、`s3:`、`sftp:`、`rest:`、`gs:`、`azure:`、`b2:`、`swift:` 等后端 scheme 的绝对路径（本地仓库要求必须是规范绝对路径）。
   - **仅 `ah backup init` 允许创建仓库目录并执行 `restic init`**。
   - 在 `ah backup now` / 定时 / hook 运行期间，若本地路径仓库目录不存在或缺少 `<repo>/config` 文件，**绝不调用 `MkdirAll`**（防止外接盘拔出后在 `/mnt/ssd` 或 `/Volumes/SSD` 下造出本地假目录）：
     - 若触发源为 `schedule` 或 `stop`：记录 `last_state = "skipped_unmounted"`、更新时间与原因，返回退出码 `0`；
     - 若触发源为 `manual` 或 `pre-update`：返回明确错误提示挂载磁盘或先执行 `ah backup init`。

### 2.3 宿主路径级凭据隔离与采集范围
快照采集严格按以下路径白名单/黑名单执行：

1. **Harbor 核心状态（采入 `<stage>/harbor/state/`）**：
   - 包含：`sessions.json`（持 `sessions.lock` 共享/互斥安全读取）、`session_organization.json`、`session_responses.json`、`profiles.json`、`magpie.json`、`shortcuts.json`、`workspace-hooks.json`、`cli-clients.json`、`stopped-previews/*.json`、`model-race/` 下的静态历史记录文件、`backup/backup.json`。
   - **始终排除**：`herdr/`、`remote-context.json`、`runtime/`、`cli-bin/`、`cli-jobs/`、`cli-update-cache.json`、`shortcuts.pending`、`*.lock`、`*.sock`、`*.pid`、`backup/repo.key`、`backup/backend.env`、`backup/status.json`、`backup/daemon.*`、`backup/stage/`。
2. **托管 Magpie 数据（`<bridgeHome>/magpie/`）**：
   - `include_credentials == false`（默认）：**不采集** `magpie/bin/data/`、`magpie/home/`、`magpie/web.key`（仅保留第 1 项中的 `magpie.json` 实例声明，避免泄露上游 API Keys 与 `web.key`）。
   - `include_credentials == true`：采集 `magpie/bin/data/`、`magpie/home/`、`magpie/web.key` 至 `<stage>/harbor/magpie/`；**始终排除** `magpie/bin/magpie` 可执行文件、`magpie/instance.json` 运行 PID 记录与 `lifecycle.lock`。
3. **隔离 Profile 目录（`<bridgeHome>/profiles/<profile_id>/` → `<stage>/harbor/profiles/<profile_id>/`）**：
   - **始终排除**：`runtime/`、`claude-runtime/`、所有 socket/FIFO/设备节点、`*.lock`、以及 Claude Magpie 单次运行生成的临时 `claude/magpie-settings-*.json`。
   - **Codex `codex/`**：`include_credentials == false` 时排除 `auth.json`、`.credentials*`、`*oauth*`（大小写不敏感文件名匹配）；`include_credentials == true` 时保留。
   - **Codex `sqlite/`（SQLite 在线热备）**：
     - 识别目录内所有常规 SQLite 数据库文件（扩展名 `.sqlite`、`.sqlite3`、`.db` 或文件头匹配 `SQLite format 3\x00`），跳过对应的 `-wal`、`-shm`、`-journal` 附属文件；
     - 优先调用 `sqlite3` 执行 `.timeout 5000` + `VACUUM INTO '<stage_dest>'`，生成无锁、已合并 WAL 的完整单文件副本；
     - 若系统无 `sqlite3`：仅当可立即非阻塞获取该 Profile 的 `WithProfileClient` 锁且确认该 Profile 无运行中会话时，才允许执行常规文件一致性拷贝；若该 Profile 存在活跃会话且缺少 `sqlite3`，报错阻断本次备份（或对后台调度记录明确错误），绝不裸拷写入中的 SQLite/WAL。
   - **Claude `claude/`**：`include_credentials == false` 时排除 `.credentials.json`、`.credentials*`、`*oauth*`；`include_credentials == true` 时保留。
4. **可选共享目录（`<stage>/harbor/shared/`）**：
   - `include_shared_skills == true` 且 `$HOME/.agents/skills` 为真实目录（非符号链接）时，采集至 `<stage>/harbor/shared/agents-skills/`。
   - `include_existing_clients == true` 时，按 `profiles.json` 中已注册的 `existing-environment` 采集真实存在的客户端配置目录（Codex `~/.codex`、Claude `~/.claude`、AGY `~/.gemini/antigravity-cli` 与 `~/.gemini/config`），同样套用上述 `include_credentials` 凭据过滤与 SQLite `VACUUM INTO` 规则。
5. **关联项目源码（`include_projects == true`，原位增量直读）**：
   - **候选收集**：合并 `sessions.json` 中所有受管会话的 `WorkingDirectory` 与 `ExtraProjectDirs`，剔除 `ExcludedProjectDirs`。
   - **危险宽泛路径拦截（Fail-safe）**：自动拒绝 `/`、`$HOME`、`/root`（当其等于 `$HOME` 时）、`/Users`、`/home`、`/tmp`、`/private/tmp`、`/var`、`/etc`、`/usr`、`/opt`、`/Volumes`、`/mnt`，以及任何包含 `<bridgeHome>` 或本地备份仓库路径（或位于其内部）的目录；被拦截目录不中断整体备份，记入 `manifest.skipped_projects` 与 `status.json` 告警。
   - **父子目录归并**：若项目列表同时存在 `/workspace/repo` 与 `/workspace/repo/sub`，归并为单一顶层项目根 `/workspace/repo` 采集一次，会话自身的子路径偏移在恢复时按前缀映射保留。
   - **过滤与大文件保护（Harbor Go 遍历器生成精确文件清单）**：
     - 不跟随符号链接越界（目录内相对符号链接原样交给 `restic`，越界或特殊文件如 socket/FIFO 跳过）；
     - **保留 `.git/`**（使本地分支、未推送 commit、stash 与工作区改动完整随时间点快照保存）；
     - 默认排除重型构建/依赖目录名：`node_modules`、`.venv`、`venv`、`__pycache__`、`target`、`dist`、`build`、`.next`、`.nuxt`、`.turbo`、`.cache`、`.gradle`、`.terraform`、`.tox`、`.pytest_cache`、`.mypy_cache`；
     - `respect_gitignore == true` 时解析项目内 `.gitignore` 常见文件/目录忽略规则；若项目根存在 `.harbor-backup-include`（每行一个相对路径/通配符，如 `.env`、`.env.local`），白名单优先级高于 `.gitignore` 与默认排除目录；若存在 `.harbor-backup-ignore`，额外排除匹配项；
     - 若 `max_file_size_mb > 0`，超过阈值的单个常规文件跳过采集并记入 `manifest.projects[i].skipped_large_files`（防止误塞 GB 级模型权重撑爆网盘）。
   - **零拷贝传参**：将 `<stage>/harbor` 与所有纳入采集的项目文件/空目录写入 NUL 分隔清单文件，调用 `restic backup --json --files-from-raw <list>`（避免把数 GB 项目重复拷贝到暂存盘，同时保持 `restic` 基于原路径 inode/mtime 的极速增量缓存）。

### 2.4 快照清单 `<stage>/harbor/manifest.json`（Version 1）
每次备份在上传前生成 `<stage>/harbor/manifest.json`，记录：
- `version`: `1`，`created_at`（UTC RFC3339），`harbor_version`，`goos`，`goarch`，`hostname`
- `trigger`: `"manual"` | `"schedule"` | `"stop"` | `"pre-update"` | `"pre-rollback"`
- `stage_harbor_path`: 本次暂存根绝对路径 `<bridgeHome>/backup/stage/harbor`（供 `ah restore` 在解压树中精确定位 Harbor 载荷）
- `source_bridge_home`、`source_home_dir`、`source_workspace_id`
- 策略快照：`include_credentials`、`include_projects`、`include_shared_skills`、`include_existing_clients`
- 统计与映射表：`profiles_count`、`sessions_count`、`projects`（含 `id`、`original_path`、`git_head`、`file_count`、`total_bytes`、`skipped_large_files`）、`skipped_projects`、`shared_roots`。

**单写者保护校验**：`ah backup now` 执行前（仓库已有快照时）读取最近一次 `agent-harbor` 快照标签中的 `ws:<workspace_id>`；若非空且与本机当前 `WorkspaceID` 不同，且 `backup.json` 的 `WriterWorkspaceID` 未授权该接管，默认拒绝写入并提示 `"repository belongs to another Harbor workspace (<old_ws>); pass --allow-new-writer to claim this repository"`（传 `--allow-new-writer` 后更新 `WriterWorkspaceID` 并继续）。

---

## 3. 恢复、同机回滚与异机重绑定（Rebind）规格

### 3.1 模式判定与前置安全门禁
1. **同机回滚 vs 异机恢复判定**：
   - 若目标 `<bridgeHome>` 已初始化（存在合法 `.agent-harbor-bridge` 标记与 `profiles.json`）且 `profiles.json.WorkspaceID == manifest.source_workspace_id` 且 `targetRoot == manifest.source_bridge_home` → **同机回滚（Rollback）**；
   - 若目标 `<bridgeHome>` 不存在、为空目录、或 `WorkspaceID` / 路径不同 → **异机恢复/重绑定（Cross-host Restore）**。
2. **运行态互斥门禁**：
   - 若目标 `<bridgeHome>` 当前存在活跃受管会话（Herdr `agent.list` 中 `observed`/`run_verified` 或持有 `running-<id>.lock`）或正在运行的托管 Magpie（`magpie/instance.json` 进程存活）：
     - 未传 `--stop-running` 时直接拒绝恢复并列出运行项；
     - 显式传 `--stop-running --yes`（或交互确认）时，先调用 Harbor 既有停机路径停止受管会话与托管 Magpie，复验全部退出后再继续。
3. **同机回滚前自动兜底快照（`pre-rollback`）**：
   - 同机回滚且未传 `--skip-pre-snapshot` 时，在覆盖本地状态前自动向当前仓库打一个 `trigger:pre-rollback` 快照；若该兜底快照失败，终止回滚且不修改任何本地文件。
4. **项目目录防静默覆盖门禁**：
   - 当恢复包含项目源码（非 `--harbor-only`）且目标项目目录在磁盘上**已存在且非空**时：
     - 默认**绝不静默覆盖**已有项目目录！`--dry-run` 标记为 `conflict_existing_dir`；非交互运行必须显式传 `--overwrite-projects --yes` 才将快照文件覆盖写入目标项目目录（仅覆盖/补充快照内包含的文件，**绝不删除**目标项目目录中现有的 `node_modules/`、`.venv/` 或未入包本地文件！），或传 `--harbor-only` 仅恢复 Harbor 状态与 Profile。

### 3.2 Harbor 原生重绑定算法（Rebind — 核心契约）
数据从 `restic restore <snapshot_id> --target <temp_extract_dir>` 提取并校验 `manifest.json` 后，在持有 `backup.lock` 下按顺序执行：

1. **确定目标 `WorkspaceID`**：
   - 同机回滚：保留本机原 `WorkspaceID`；
   - 异机恢复：生成全新的 16 字节随机十六进制 `WorkspaceID`（严禁在新机直接沿用旧机 `WorkspaceID` 伪装同机身份）。
2. **恢复隔离 Profile 与状态文件**：
   - 将 `<extract>/<stage_harbor_path>/profiles/<id>/` 恢复到 `<targetBridgeHome>/profiles/<id>/`，并补建空 `runtime` / `claude-runtime` 目录（权限全部 `0700`）；
   - 若恢复包含托管 Magpie 数据（`include_credentials == true`），恢复至 `<targetBridgeHome>/magpie/{bin/data,home,web.key}`（不覆盖本机二进制，不恢复旧 `instance.json`）；
   - 若恢复包含 `shared/agents-skills` 或 `existing_clients`：仅在目标对应目录缺失或用户显式传 `--overwrite-shared` 时写入对应宿主路径。
3. **重写 `profiles.json` 并重算目标磁盘身份**：
   - 更新顶层 `registry.WorkspaceID = targetWorkspaceID`；
   - 遍历每个 `profile`：
     - 更新 `p.WorkspaceID = targetWorkspaceID`；
     - `p.Kind == profileIsolated`：将各 `profileClientHome` 的 `Home`、`SQLite`、`Runtime` 重写为 `<targetBridgeHome>/profiles/<p.ID>/...` 下的规范绝对路径，使用 `openVerifiedDirectory` + `directoryIdentityFromFD` **重新计算当前目标磁盘的 `HomeIdentity`、`SQLiteIdentity`、`RuntimeIdentity`**；
     - `p.Kind == profileExisting`：按路径映射表（或 `$HOME` 前缀替换：`manifest.source_home_dir -> targetHomeDir`）映射 `Home` / `SQLite`；若目标目录真实存在且合规，重算其目录身份；若目标机尚未准备该外部目录，保留原路径并写入恢复报告的 `manual_steps`（由用户在启动对应客户端前修复或复核）。
4. **清洗并重绑 `sessions.json` 与 `stopped-previews/`**：
   - 计算每个会话的新 `WorkingDirectory`：先匹配用户显式传入的 `--map-dir OLD=NEW`（最长前缀优先），再匹配 `--projects-root <DIR>`（将 `manifest.projects` 中的顶层项目映射到 `<DIR>/<basename>` 并保留会话子目录偏移），否则保持原路径；同步映射 `Candidates[i].Directory`、`CodexOptions.AdditionalDirs` 与 `AGYOptions.AddDirs`。
   - 对每条 `session` 记录：
     - 若 `s.Profile != nil`：`s.Profile.WorkspaceID = targetWorkspaceID`；
     - 若绑定隔离 Codex Profile：更新 `s.CodexHome` 为该 Profile 新的 `Home` 路径；
     - **清洗跨机/旧运行态字段**：置 `s.RunnerPID = 0`、`s.ProcessGroup = 0`、`s.StopRequested = false`、`s.HerdrSocket = ""`、`s.HerdrAgentName = ""`、`s.CodexServerPID = 0`、`s.CodexServerSocket = ""`、`s.CodexServerSocketID = ""`；
     - **保留停机预览与恢复证据一致性**：保留 `s.RunToken`、`s.HerdrSocketIdentity`、`s.HerdrTab`、`s.HerdrPane` 与 `s.Conversation`；若 `s.Started == true` 且（`s.LastExitAt == nil` 或 `s.LastStartedAt != nil && s.LastExitAt.Before(*s.LastStartedAt)`），置 `s.LastExitAt = &restoreTime` 且清空不匹配的旧 `s.Ended = nil`，使 `unknownRuntime(s)` 确定性地归入 `Presence = "historical_exit"`（`Stopped`），同时让 `stopped-previews/<id>.json`（同步更新其中的 `Workspace = targetWorkspaceID`）在宽屏右栏继续正常展示最后屏幕快照；
     - 若 `s.CLI == "agy"` 且 `s.AGYEnvironment != nil`：当目标机上该会话的 `WorkingDirectory` 与 AGY 历史目录均存在时，用目标机实时观测的 `ProjectIdentity`、`HistoryIdentity`（及可用时的 `nativeAGYPath()`）刷新 `s.AGYEnvironment`，避免因换盘 inode 变化误报“目录被替换”；
     - 追加审计记录 `s.Overrides = append(s.Overrides, sessionOverride{At: restoreTime, Reason: "restored from snapshot " + shortID})`。
5. **隔离 Profile 的 Herdr Hooks 重整与 Claude 路径迁移提示**：
   - 当异机恢复导致 `<bridgeHome>` 路径变化且本机可解析到 `Herdr 0.9.5` 时，对每个未禁用 hooks 的隔离 Codex / Claude Profile 在其绑定环境下执行一次 `herdr integration install <codex|claude>`，刷新配置文件中指向 `<bridgeHome>/profiles/<id>/.../hooks/herdr-agent-state.sh` 的绝对路径；若本机暂未安装 `python3` 或客户端二进制，不中断恢复，记入 `warnings` 供首次恢复会话时按 Harbor 原生流程准备。
   - 若某条 Claude 会话的 `WorkingDirectory` 发生了跨路径重映射（`oldDir != newDir`），由于 Claude 原生 transcript 头部记录了原始 `cwd`，恢复报告明确输出告警提示（保持原路径软链/挂载或手动复核，绝不篡改 `.jsonl`）。
6. **配置落盘与守护衔接**：
   - 将仓库连接信息写入 `<targetBridgeHome>/backup/backup.json`（异机恢复时更新 `WriterWorkspaceID = targetWorkspaceID`，默认置 `ScheduleMinutes = 0` 暂停自动覆盖写入，待用户确认环境正常后再开启定时同步，防止新机刚恢复完立即自动写回仓库造成意外覆盖！同机回滚则保持原调度配置不变）。

---

## 4. CLI、生命周期钩子与 TUI 交互规格

### 4.1 CLI 命令面
在 `bridge/main.go` 注册顶层命令 `backup` 与 `restore`（均支持 `-h` / `--help` 与 `--json`）：

```text
ah backup init --repo <URI> [flags]
  --password-file PATH       使用已有 0600/0400 口令文件（不拷贝口令）
  --password-stdin           从标准输入读取口令并安全写入 <bridgeHome>/backup/repo.key (0600)
  --rclone-config PATH       可选 rclone 配置文件路径
  --schedule MINUTES         定时快照间隔（0 或 5..1440，默认 0）
  --include-credentials      加密备份中包含隔离 Profile 认证文件与托管 Magpie 数据（默认 false）
  --include-projects         包含关联项目源码（默认 true；可传 --include-projects=false）
  --allow-new-writer         若仓库已存在其他 WorkspaceID 快照，显式接管写入权
  --json                     输出结构化 JSON

ah backup status [--json]
ah backup config [flags] [--json]
  --schedule MINUTES
  --auto-on-stop=true|false
  --auto-pre-update=true|false
  --include-credentials=true|false
  --include-projects=true|false
  --include-shared-skills=true|false
  --include-existing-clients=true|false
  --respect-gitignore=true|false
  --max-file-size-mb N
  --add-project DIR          （可重复）
  --remove-project DIR       （可重复）
  --exclude-project DIR      （可重复）
  --unexclude-project DIR    （可重复）
  --keep-last N --keep-hourly N --keep-daily N --keep-weekly N

ah backup now [--tag TAG] [--prune] [--allow-new-writer] [--json]   # 别名：ah backup run
ah backup snapshots [--repo URI] [--password-file PATH | --password-stdin] [--rclone-config PATH] [--limit N] [--json]
ah backup prune [--dry-run] [--json]
ah backup daemon <start|stop|status> [--json]

ah restore [flags]
  --snapshot ID              目标快照 ID 或 latest（默认 latest）
  --repo URI                 新机未配置 backup.json 时直接指定仓库地址
  --password-file PATH       口令文件路径
  --password-stdin           从标准输入读取口令（加 --save-password 可写入目标机 repo.key）
  --save-password            配合 --password-stdin 将口令保存至 <targetBridgeHome>/backup/repo.key
  --rclone-config PATH       可选 rclone 配置文件路径
  --map-dir OLD=NEW          可重复，显式映射原项目路径前缀到新机绝对路径
  --projects-root DIR        将快照中的所有顶层项目统一恢复到 DIR/<project_basename>
  --harbor-only              仅恢复 Harbor 状态与 Profile，不写项目源码目录
  --overwrite-projects       允许覆盖写入已存在且非空的目标项目目录（不删额外文件）
  --overwrite-shared         允许恢复 shared skills / existing client 目录到已存在路径
  --stop-running             恢复前自动停止当前运行中的受管会话与托管 Magpie
  --skip-pre-snapshot        同机回滚时跳过自动 pre-rollback 快照
  --dry-run                  仅拉取 manifest.json 校验并输出完整恢复计划，零磁盘修改
  --yes                      非交互确认执行
  --json                     输出结构化 JSON 结果（含 restored_sessions、rebound_profiles、mapped_projects、warnings、manual_steps）
```

### 4.2 自动守护进程与生命周期钩子
1. **后台守护进程（`_backup-daemon`）**：
   - 参考 `_sidebar-observer` 的单实例文件锁模型（`backup/daemon.lock` + `backup/daemon.json`）：当 `backup.json` 存在且 `ScheduleMinutes >= 5` 时，`prepareHerdr`（工作区打开）自动确保 `_backup-daemon` 在后台 `Setsid` 运行；`ah stop` 时向已验证自有 `_backup-daemon` 发送 `SIGTERM` 退出。
   - 守护循环每分钟唤醒检查配置变更与距上次尝试的时间间隔；到达 `ScheduleMinutes` 时以 `trigger = "schedule"` 执行快照（外接盘未挂载静默记 `skipped_unmounted`）。
2. **`stop` 与 `update` 安全打点**：
   - **`ah stop` / `ah stop-session`**：当 `backup.json` 已配置且 `AutoOnStop == true` 时，在停机收尾阶段以有界超时（例如 `30s`）尝试触发一次 `trigger = "stop"` 快照（若已有备份在跑或外接盘未挂载，静默跳过，**绝不阻塞停机或改变停机退出码**）。
   - **`ah update [--version TAG] [--skip-backup]`**：在调用 `manage.sh` 升级前，若 `backup.json` 已配置且 `AutoPreUpdate == true` 且未传 `--skip-backup`，自动执行一次同步的 `trigger = "pre-update"` 快照；若该快照失败，阻断升级并提示修复备份仓库或显式传 `ah update --skip-backup` 跳过。

### 4.3 TUI 交互入口（`Settings → Environment & Profiles → Snapshots & backup`）
遵循 [tui.md](agents/tui.md) 共用视觉语言，不新增顶层主 Tab，在 `Settings` 的 `Environment & Profiles` 分组新增 **`Snapshots & backup`** 项（摘要显示 `Not configured`、`Manual · Last 5m ago`、`Every 15m · Ready`、`Drive unmounted` 或告警）：

1. **主视图（双栏宽屏 `>= 90` 列 / 窄屏单列退化）**：
   - 顶栏标题 `Settings › Snapshots & backup`，右上角渲染共享 `←` / `✕` 窗口控件（固定第 0 行 `PinnedTop`，滚动条自第 1 行起绘制）。
   - **`Configuration` 分组（`groupBand` + `controlRow`）**：
     - `Repository`（钻取编辑仓库 URI、口令文件路径或掩码输入口令并初始化 `init`）
     - `Schedule`（步进器 `◀ Manual · 5m · 15m · 30m · 60m ▶`）
     - `On session/workspace stop`（`◀ On · Off ▶`）
     - `Before ah update`（`◀ On · Off ▶`）
     - `Include projects`（`◀ On · Off ▶`）
     - `Include credentials`（`◀ Off · On ▶`，开启时显示单行加密存储与风险披露）
   - **`Recent snapshots` 分组**：
     - 展示最近快照列表（短 ID、本地格式化时间、触发标签 `manual`/`schedule`/`pre-update`/`stop`/`pre-rollback`、会话与项目计数）；空仓库显示单行 `muted` 空状态。
   - **底栏快捷键**（至多两行）：`b Backup now`、`Enter Inspect / Restore`、`r Refresh`、`c Configure repo`、`^S Save`（有未保存配置改动时高亮提示）、`Esc Back`。
2. **快照详情与回滚确认子页**：
   - 在快照行按 `Enter` 先异步读取 `manifest.json` 展示快照详情与 Dry-run 影响摘要；
   - 若存在运行中会话，提示需先停止会话；满足回滚条件时提供显式单选/勾选确认（默认不覆盖非空项目源码，可切换 `Harbor state only` vs `Harbor state + overwrite project files`），按 `Enter` 执行回滚并刷新界面。

---

## 5. 分阶段实施与验收标准

### 阶段划分
1. **Stage 1（`@core` 后端快照引擎与 CLI `ah backup`）**：`backup.json`/口令文件安全校验、`restic`+`rclone`+`sqlite3` 探测与调用封装、SQLite `VACUUM INTO` 在线热备、宿主路径凭据隔离、项目 `.gitignore`/`.harbor-backup-include`/大文件/危险根目录过滤、`manifest.json` 生成、单写者校验、外接盘未挂载静默跳过，以及 `ah backup init|config|status|now|snapshots|prune` 全套单元与集成测试。
2. **Stage 2（`@restore` 原生重绑定、回滚与 `@daemon` 自动调度/钩子）**：`ah restore`（`--dry-run`、同机 `pre-rollback` 回滚、异机全新 `WorkspaceID`、隔离 Profile 目录/inode 身份重算、`sessions.json` 运行态清洗与 `historical_exit` 承接、`stopped-previews` 保留、`AGYEnvironment` 刷新、`--map-dir`/`--projects-root`、隔离 Profile Herdr hooks 重装）、`_backup-daemon` 单实例守护进程及 `prepareHerdr` / `ah stop` / `ah update` 钩子联动。
3. **Stage 3（`@tui` 设置子页与四尺寸冒烟验收）**：`Settings → Snapshots & backup` 页面、仓库配置表单、步进器与快照列表/回滚确认页；完整覆盖 `NO_COLOR=1`、`AGENT_HARBOR_ASCII=1`、鼠标热区与外层 `160×45`、`100×30`、`80×24`、`60×24` 四尺寸真实 Herdr/tmux 弹窗门禁，同步更新 [ui-flow-audit.md](ui-flow-audit.md) 与 [ui-visual-review.md](ui-visual-review.md)。
4. **Stage 4（`@e2e` 真实 Linux `restic` + `rclone` 端到端验收与双轮独立审阅）**：
   - 在 CNB Linux (`linux/amd64`) 上使用真实 `restic`、`rclone`（含本地外接盘挂载模拟目录 + `rclone serve webdav` 云盘回环服务）、`sqlite3`、随包 `Herdr 0.9.5` 与原生 `codex`/`claude` 跑通：
     1. 活跃写入 WAL 的 SQLite 热备无损校验；
     2. `include_credentials=false` vs `true` 的快照包内容逐文件断言（严禁 `repo.key`/`backend.env`/`auth.json` 泄漏）；
     3. 外接盘拔出（目录不存在）时定时备份 `skipped_unmounted` 零误建目录；
     4. 同机误删会话/改坏代码后的 Time Machine 回滚（含 `pre-rollback` 快照验证）；
     5. 模拟 18 小时容器销毁（彻底删除原 `bridgeHome` 与原工作目录）后，在全新路径执行 `ah restore --repo rclone:... --map-dir ... --yes`，验证 `WorkspaceID` 更新、`profiles.json` inode 校验通过、`sessions` 状态为 `Stopped`、停机预览保留，且恢复后的 Codex / Claude 会话可通过 Harbor 正常重开。
   - 每个阶段由独立只读 `Codex GPT-6.2-Sol (High)` 会话审阅并完成回归复审（同一阶段至多两轮审阅）。
