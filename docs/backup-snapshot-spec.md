# Agent Harbor 安全快照、云网盘增量备份与跨机恢复规格（Snapshots & Backup）

状态：已完成实施与双轮 `Codex GPT-6.2-Sol (High)` 审阅修复，并通过 macOS 四尺寸 Herdr 弹窗门禁与 CNB Linux 6 道全组件端到端门禁 · 分支 `feat/backup-snapshot`（基线 `main` `09d233b`） · 目标平台：Linux 优先（兼顾 macOS 本地工作区与隔离验收）。

本规格定义 Agent Harbor 的“时光机（Time Machine）”安全快照、周期性块级增量同步、同机误操作/升级回滚与临时机销毁后的异机恢复重绑定机制。术语沿用 [glossary.md](glossary.md)，目录与身份边界遵循 [profile-contract.md](profile-contract.md)、[runtime-state.md](runtime-state.md) 与 [tui.md](agents/tui.md)。

---

## 1. 目标、定位与非目标边界

### 1.1 核心目标
1. **统一存储后端（云网盘 + 对象存储 + 外接 SSD/NAS）**：底层采用 `restic` 作为块级去重、多版本快照与客户端强加密引擎，并通过 `restic -r rclone:<remote>:<path> -o rclone.program=<bin>` 无缝接入云网盘（OneDrive、Google Drive、Dropbox、WebDAV、OpenList/Alist 挂载网盘等），同时原生支持本地目录/外接 SSD（`/mnt/ssd/...`、`/Volumes/...`）、SFTP（`sftp:...`）与 S3 兼容对象存储（`s3:...`）。
   OCI 注册表使用 `oci://...`，其他传输插件使用 `plugin:<name>://...`。见 [Transport Plugin spec](backup-transport-plugin-spec.md)。
2. **准实时自动保护（定时 + 关键节点打点）**：支持后台单实例守护进程按分钟间隔自动增量快照，并在 `ah stop` / `ah stop-session` 停机及脚本安装的 `ah update` 升级前自动创建带标签的安全还原点。外接硬盘未挂载时自动静默跳过并记录状态，不误建挂载点空目录、不阻塞主流程。
3. **同机时光机回滚（Rollback）与异机一键复活（Cross-host Restore & Rebind）**：
   - **同机回滚**：同一已初始化工作区回滚前先自动打一个完整校验的 `pre-rollback` 兜底快照，在独立暂存区完成完整替换构建与校验后再原子提交切换，并重算目录身份。
   - **异机复活**：18 小时临时容器/远端机销毁后，在新机器**全新/空目标 `<bridgeHome>`**（或已执行 `remote prepare` 的空远端工作区）通过 `ah restore` 一键拉回 Harbor 状态、隔离 Profile（Codex / Claude 对话历史与配置）及关联项目源码，**显式执行 Harbor 原生重绑定（Rebind）**——对齐目标机 `WorkspaceID`、重算磁盘 `fsid/vol + inode` 身份、刷新 `ClaudeEnvironment` / `AGYEnvironment` 目录身份、保留托管 Magpie 持久化模式与端口、清洗死亡进程/Socket 字段并重装隔离 Profile 的 Herdr hooks，使历史会话直接回到 `Stopped` 可恢复状态。

### 1.2 明确不做（防范围膨胀边界）
- **不做多机并发双写合并（Multi-writer Sync / CRDT）**：`restic backup` 本身使用仓库追加锁而非跨机排他租约，因此 Harbor 通过快照标签 `ws:<workspace_id>` + 本地 `WriteAuthorized` 提供**单写者防误写保护（Advisory Single-Writer Guard）**，要求切换写入主机前先停用旧写入端。异机恢复完成后默认置 `WriteAuthorized = false`（挂起一切写入操作，含 `now`、定时守护、停机/升级钩子与 `prune`），直到用户在 TUI 确认 `Take over & back up` 或执行 `ah backup now --allow-new-writer` 接管写入权。
- **不做活进程内存热迁移（CRIU / PTY 续接）**：恢复后所有曾处于运行态的会话统一归入已停止（`historical_exit`），按 Harbor 既有确认流 `resume` 续接上一轮已落盘对话。
- **不导出/注入操作系统钥匙串，也不篡改上游内部数据格式**：
  - 存储在 macOS Keychain 或 Linux Secret Service 内的凭据（如 Antigravity CLI 官方 Google 登录态）不在文件备份范围内，新机恢复后由用户重新登录客户端；
  - 凭据开关（`include_credentials`）严格定义在**可观测宿主文件路径边界**（见 §2.3），绝不解析或改写 Magpie `data/` 内部私有字段，也绝不静默改写 Codex rollout `.jsonl` 或 Claude `.jsonl` 对话正文；
  - 明确向用户披露：用户主动纳入采集的项目文件（如白名单 `.env`）以及 `stopped-previews/` 终端屏幕文本可能包含敏感输出，统一依赖 `restic` 客户端仓库强加密保护。
- **本期发行包不内置捆绑 `restic` / `rclone` 二进制**：通过明确的环境变量覆盖、`<bridgeHome>/cli-bin/`、随包同级目录与系统 `PATH` 探测外部工具，由 `ah backup status` 给出缺失诊断与安装指引。

---

## 2. 存储布局、安全边界与快照采集规则

### 2.1 `<bridgeHome>/backup/` 私有目录结构
所有目录权限强制 `0700`（非符号链接），文件权限强制 `0600`（通过原子写落盘）：

| 路径 | 是否纳入快照 | 用途 |
| --- | --- | --- |
| `backup/backup.json` | 是（脱敏配置） | 无凭据仓库定位符、调度间隔、包含策略、写入授权位、文件系统标识、保留策略（不含任何密钥明文） |
| `backup/repo.key` | **否（严禁入包）** | 托管保存的 `restic` 仓库加密口令 |
| `backup/backend.env` | **否（严禁入包）** | 当前仓库的可选后端环境变量文件（`KEY=VALUE`，注入对应的 `restic`/`rclone` 或传输插件环境，CLI/UI 仅回显键名） |
| `backup/status.json` | 否（本地运行态） | 最近一次备份尝试时间、成功时间、已完成快照 ID、触发源、状态、耗时、新增字节与告警列表 |
| `backup/backup.lock` | 否 | `flock(LOCK_EX)` 跨进程互斥锁，串行化 `init`、`now`、`prune` 与 `restore` |
| `backup/daemon.lock` / `daemon.json` | 否 | 后台定时快照守护进程单实例锁与元数据（`pid`、`started_at`、`workspace_id`、`interval_minutes`） |
| `backup/stage/` | 作为快照源根 | 固定快照源根 `<bridgeHome>/backup/stage`，其中 `harbor/` 保存工作区状态，`projects/` 保存通过过滤的项目文件（运行前清空重建、结束后清理） |
| `backup/restore-stage/` | 否 | 同机回滚与异机恢复的原子替换暂存与回退交换目录 |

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
    Repository             string          `json:"repository"`                    // 严禁含内联密码/连接串密钥参数
    TargetFilesystemID     string          `json:"target_filesystem_id,omitempty"`// 本地/外接盘仓库 init 时记录的稳定 fsID/volID
    PasswordFile           string          `json:"password_file,omitempty"`       // 为空时默认使用 <bridgeHome>/backup/repo.key 或环境传入
    RcloneConfig           string          `json:"rclone_config,omitempty"`
    WriterWorkspaceID      string          `json:"writer_workspace_id,omitempty"`
    WriteAuthorized        bool            `json:"write_authorized"`              // 异机 restore 后置 false，需 --allow-new-writer 激活
    ScheduleMinutes        int             `json:"schedule_minutes"`              // 0=仅手动/事件触发；启用时合法范围 5..1440
    AutoOnStop             bool            `json:"auto_on_stop"`                  // 默认 true
    AutoPreUpdate          bool            `json:"auto_pre_update"`               // 默认 true
    IncludeCredentials     bool            `json:"include_credentials"`           // 默认 false
    IncludeProjects        bool            `json:"include_projects"`              // 默认 true
    IncludeSharedSkills    bool            `json:"include_shared_skills"`         // 默认 true（~/.agents/skills）
    IncludeExistingClients bool            `json:"include_existing_clients"`      // 默认 false
    RespectGitignore       bool            `json:"respect_gitignore"`             // 默认 true
    MaxFileSizeMB          int             `json:"max_file_size_mb"`              // 默认 100（0 表示不限）
    ExtraProjectDirs       []string        `json:"extra_project_dirs,omitempty"`
    ExcludedProjectDirs    []string        `json:"excluded_project_dirs,omitempty"`
    Retention              backupRetention `json:"retention"`
}
```
默认保留策略：`KeepLast: 10, KeepHourly: 24, KeepDaily: 7, KeepWeekly: 4`。

### 2.2 外部工具契约、口令隔离与外接盘挂载检测
1. **可执行文件探测与显式绑定**（校验常规可执行文件而非目录）：
   - `restic`：`AGENT_HARBOR_RESTIC_BIN` → `<bridgeHome>/cli-bin/restic/restic` → Harbor 同级目录 `restic` → `PATH`。
   - `rclone`（当 `repository` 以 `rclone:` 开头时必需）：`AGENT_HARBOR_RCLONE_BIN` → `<bridgeHome>/cli-bin/rclone/rclone` → Harbor 同级目录 `rclone` → `PATH`。调用 `restic` 时通过 `-o rclone.program=<resolved_rclone_path>` 显式指定可执行路径（即使覆盖二进制文件名不是 `rclone` 也能生效）。
   - `sqlite3`：`AGENT_HARBOR_SQLITE3_BIN` → `PATH` 中的 `sqlite3`。
2. **仓库定位符与口令防泄漏红线**：
   - **拒绝含凭据的仓库字符串**：禁止 URL userinfo（如 `sftp://user:pass@...`、`rest:https://user:pass@...`）及带内联配置参数的 `rclone:` 连接串（如 `rclone::s3,access_key_id=...:` 或含空白/控制字符）；`rclone:` 仅接受规范 `<remote_name>:<path>`（`remote_name` 仅含字母、数字、`_`、`-`），所有后端密钥通过 `RcloneConfig` 或 `backup/backend.env` 提供。
   - **FD 校验派生私有口令副本**：打开口令源文件（`PasswordFile` 或 `backup/repo.key`）时使用 `O_RDONLY|O_NOFOLLOW|O_NONBLOCK` 校验已打开描述符为常规文件、`perm & 0077 == 0`、大小 `1..4096` 字节且去除首尾 `\r\n` 后非空；从该已校验 FD 读出内容写入单次运行独占的 `0600` 临时文件，传给 `restic` 的子进程环境**清除继承的 `RESTIC_PASSWORD`、`RESTIC_PASSWORD_COMMAND`、`RESTIC_PASSWORD_FILE`、`RESTIC_REPOSITORY`、`RESTIC_REPOSITORY_FILE`** 后，显式注入该临时 `RESTIC_PASSWORD_FILE` 并在命令结束后立即删除临时文件（杜绝源路径在子进程重开前被替换的 TOCTOU）。
   - 若配置了 `RcloneConfig`，校验为常规文件且权限安全，显式注入 `RCLONE_CONFIG=<path>`。
   - 本地仓库、口令文件和 rclone 配置必须与 `<bridgeHome>` 无重叠，包括父目录和子路径。托管口令 `<bridgeHome>/backup/repo.key` 例外。恢复在停机前检查当前配置及本次选用的仓库和凭据路径。
3. **外接 SSD / 本地路径未挂载检测（启动前核验承诺）**：
   - 本地路径仓库要求为规范绝对路径且不含符号链接组件。`ah backup init` 初始化成功后，通过 `openVerifiedDirectory` + `stableFilesystemIdentityFromFD` 记录可选的 `TargetFilesystemID`。
   - 在后续任何写入/清理启动前（不承诺防御运行中途物理拔盘导致的 `restic` 内部报错，仅承诺启动前核验不误创目录）：绝不调用 `MkdirAll`；以 `openVerifiedDirectory` 打开 `<repo>`，确认 `<repo>/config` 为常规文件，且当记录了非空 `TargetFilesystemID` 时核对当前挂载卷标识一致（防止硬盘拔出后空挂载点位于根分区被误写）：
     - 未通过核验时：若触发源为 `schedule` 或 `stop`，记录 `last_state = "skipped_unmounted"` 并返回退出码 `0`；若为 `manual`、`pre-update` 或 `prune`，返回明确错误提示挂载目标磁盘或重新 `init`。

### 2.3 锁顺序、宿主路径凭据隔离与快照完整性标记
1. **严格无死锁锁顺序**：
   - 外层互斥：`backup/backup.lock`（`stop` 钩子使用非阻塞 `LOCK_EX|LOCK_NB`，拿不到立即静默跳过，绝不死锁）。
   - 采样 Harbor 会话状态时：短暂获取 `sessions.lock`，在锁内合并会话记录、Pin、Archive 和 Responses 设置，并采集匹配的 `stopped-previews/*.json`。释放 `sessions.lock` 后，将已采集的会话记录写入 `<stage>/harbor/state/workspace.sqlite`，随后再采集 `profiles.json`、各 Profile 目录与 Magpie 状态（**严禁在持有 `sessions.lock` 期间调用 `WithProfileClient` 或执行外部子进程/网络 I/O**）。
2. **全源统一的受保护路径强排除（Protected Paths — 优先级高于一切白名单）**：
   - 在任何目录遍历（含项目源码遍历与 `.harbor-backup-include` 白名单）生效**之前**，先计算规范绝对受保护路径集合，命中其自身或子孙路径一律强制跳过，防止项目内嵌套密钥或客户端目录被意外上传：
     - `<bridgeHome>` 及其全部子路径；
     - 本地备份仓库路径 `<Repository>`（当为本地路径时）；
     - 当前生效的 `PasswordFile`、`RcloneConfig`、`backup/repo.key`、`backup/backend.env`；
     - `profiles.json` 中注册的所有客户端根目录（`Home`、`SQLite`、`Runtime`，它们仅由各自受控 Profile 采集器按凭据策略处理）。AGY 只保护 `$HOME/.gemini/antigravity-cli` 与 `$HOME/.gemini/config`。
3. **Harbor 状态、Magpie 与 Profile 采集规则**：
   - **Harbor 核心状态（`<stage>/harbor/state/`）**：`workspace.sqlite`（清单标记 `session_store: sqlite-v1`，每行一条会话记录，恢复时核对会话 ID 和总数）、`profiles.json`、`magpie.json`、`shortcuts.json`、`workspace-hooks.json`、`cli-clients.json`、`stopped-previews/*.json`、`model-race/` 静态结果 JSON、`backup/backup.json`。始终排除 `herdr/`、`remote-context.json`、`runtime/`、`cli-bin/`、`cli-jobs/`、`cli-update-cache.json`、`shortcuts.pending`、`*.lock`、`*.sock`、`*.pid`。
   - **托管 Magpie 元数据与数据**：
     - 无论 `include_credentials` 取值如何，若存在 `magpie/instance.json`，从中提取**不含进程所有权**的持久化运行偏好（`address`、`web_address`、`codex_caller_only`）记入 `manifest.json` 的 `managed_magpie` 字段；
     - `include_credentials == false`（默认）：不采集 `magpie/bin/data/`、`magpie/home/`、`magpie/web.key`；
     - `include_credentials == true`：在 `lockManagedLifecycle` 保护下采集 `magpie/bin/data/`（其中 SQLite 文件走在线 `.backup`）、`magpie/home/`、`magpie/web.key` 至 `<stage>/harbor/magpie/`，排除可执行文件与 `instance.json` PID 记录。
   - **隔离 Profile（`<bridgeHome>/profiles/<id>/` → `<stage>/harbor/profiles/<id>/`）**：
     - 始终排除 `runtime/`、`claude-runtime/`、socket/FIFO/设备文件、`*.lock`、以及临时 `claude/magpie-settings-*.json`。
     - `include_credentials == false` 时排除 `codex/auth.json`、整个 Codex `accounts/` 目录（含口令备份）、`claude/.credentials.json`、`.credentials*`、`*oauth*`（大小写不敏感文件名匹配）；`include_credentials == true` 时保留。
     - **SQLite 在线一致性热备（`sqlite3 .backup`）**：对 Profile `sqlite/`（及启用时的外部客户端/Magpie 数据目录）中的所有 SQLite 数据库文件（扩展名 `.sqlite`/`.sqlite3`/`.db` 或头部匹配 `SQLite format 3\x00`），调用 `sqlite3 <src> ".timeout 5000" ".backup '<stage_dest>'"` 使用官方 Online Backup API 生成完整一致的单文件备份，跳过源 `-wal`/`-shm`/`-journal`；若系统缺失 `sqlite3` 可执行文件且存在需备份的 SQLite 数据库，直接报错失败（绝不裸拷无 WAL 合并的残缺库）。
   - **可选共享目录（`<stage>/harbor/shared/`）**：
     - `include_shared_skills == true` 时采集真实目录 `$HOME/.agents/skills`；
     - `include_existing_clients == true` 时严格按 `profiles.json` 中 `existing-environment` **实际注册的 `Home` / `SQLite` 路径**（及 AGY 对应的 `.gemini/antigravity-cli` 与 `.gemini/config`）采集至 `<stage>/harbor/shared/existing/<profile_id>/<client_env_id>/`，同样执行凭据过滤与 `sqlite3 .backup`。采集前核对注册的目录身份，AGY 同时校验用户主目录身份及两个实际根目录。跳过被替换或不匹配的根，记录告警并要求恢复后人工复核。
4. **项目源码遍历与精确文件清单契约**：
   - 收集 `sessions.json` 中受管会话的 `WorkingDirectory` 与 `ExtraProjectDirs`，剔除 `ExcludedProjectDirs`，拦截危险宽泛根（`/`、`$HOME`、`/Users`、`/home`、`/tmp`、`/private/tmp`、`/var`、`/etc`、`/usr`、`/opt`、`/Volumes`、`/mnt` 及任何包含受保护路径的祖先目录，记入 `skipped_projects`），并归并父子嵌套项目根。
   - 检测 Git 链接工作树（`.git` 为普通文件而非目录）：正常备份工作树源码文件，并在 `manifest.projects[i].linked_git_worktree = true` 及告警中明确提示外部主仓库 `.git/worktrees/...` 元数据不在该目录内。
   - 遍历项目时排除默认构建目录（`node_modules`、`.venv`、`venv`、`__pycache__`、`target`、`dist`、`build`、`.next`、`.nuxt`、`turbo`、`.cache`、`.gradle`、`.terraform`、`.tox`、`pytest_cache`、`mypy_cache`）及 `.gitignore` / `.harbor-backup-ignore` 匹配项（始终遍历 `.git/` 本身，其中的路径仍应用 `.harbor-backup-ignore`；`.harbor-backup-include` 可显式放行 `.env` 等非受保护常规文件），跳过超过 `MaxFileSizeMB` 的大文件并记入 `skipped_large_files`。
   - 将通过过滤的常规文件和已验证的内部相对符号链接存入 `<stage>/projects/<project_id>/`。从已验证的文件描述符复制常规文件，检查大小、修改时间和权限在复制期间保持一致。复制完成后，源文件的原地编辑不会改变暂存内容。Restic 以 `<stage>` 为唯一源根。空目录由 `manifest.projects[i].empty_dirs` 记录并按需恢复。
5. **快照两阶段完成标记与 `forget` 分组规则**：
   - 执行 `restic backup` 时初始打标签 `--tag agent-harbor --tag harbor-pending --tag trigger:<trigger> --tag ws:<workspace_id>`；
   - **仅当 `restic backup` 退出码严格为 `0`**（退出码 `1` 或部分读取失败的退出码 `3` 均视为未完成，绝不打完成标！）且解析返回 `snapshot_id` 并通过 `restic ls --json` 核验 `<stage_harbor_path>/manifest.json` 与各项目暂存文件数后，才调用 `restic tag --add harbor-complete --remove harbor-pending <snapshot_id>` 发布为有效还原点！
   - `ah backup snapshots`、TUI 列表、`latest` 解析、`pre-rollback` 校验与 `ah restore` 默认仅认带有 `harbor-complete` 标签的快照（`latest` 在 Harbor 内解析为匹配 `harbor-complete` 的最新完整 64 位快照 ID，不直接把裸字符串 `"latest"` 传给 `restic` 以免命中残缺的 `exit 3` 快照）。
   - `ah backup prune` 执行 `restic forget --tag harbor-complete --tag ws:<workspace_id> --group-by tags --prune ...`，按工作区与标签组合应用保留策略。

### 原生 S3 实例仓库

- 使用 `ah backup init --isolated-s3 --repo s3:https://ENDPOINT/BUCKET[/PREFIX]`，桶须已存在。设置 `AWS_DEFAULT_REGION`、`AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`，临时凭据另设 `AWS_SESSION_TOKEN`。Restic 负责加密和去重。Harbor 使用同一套 S3 环境凭据读写完成记录。
- 工作区实例写入 `.harbor-workspaces/v1/<逻辑工作区 ID>/<实例 ID>/repo`。Harbor 验证 restic 已上传的清单，再以 S3 `If-None-Match: *` 在同一实例前缀创建 `completed/<完整快照 ID>.json`，保留 restic 原快照 ID。完成记录绑定清单摘要和父恢复点。上传中断的快照不会出现在默认列表，恢复前核对完成记录与清单。
- `ah backup snapshots --workspace-history` 从任一实例仓库查同一逻辑工作区的可用恢复点。每条结果附来源仓库。恢复时使用该条目的仓库和完整快照 ID。目录查询需要读取各实例的仓库与完成记录，并使用同一仓库口令。
- 异机恢复在清单中记录所选父恢复点，为新实例分配独立仓库前缀。用户可以先打开已恢复的工作区，随后单独确认首次备份。首次备份按需初始化该实例的仓库，计划仍为 Manual。
- 保留策略仅从当前实例中已发布且仍存在的快照选取待删除项，按标签组合和 UTC 日历时段应用规则。完成记录保留，已裁剪的快照从历史目录消失。

---

## 3. 恢复、同机回滚与异机重绑定（Rebind）规格

### 3.1 模式判定、工作区维护闸门与防覆盖规则
1. **严格的同机回滚 vs 异机恢复边界（禁止静默覆盖无关工作区）**：
   - **同机回滚（Rollback）**：目标 `<bridgeHome>` 已初始化（合法 `.agent-harbor-bridge` 标记与 `profiles.json`），且 `profiles.json.WorkspaceID == manifest.source_workspace_id` 且规范路径 `targetRoot == manifest.source_bridge_home`；
   - **异机/新工作区恢复（Cross-host Restore）**：要求目标 `<bridgeHome>` **不存在、为空目录、或仅包含已执行 `remote prepare` 生成的 `remote-context.json` / `herdr` 外壳（尚无 `sessions.json` 与 `profiles.json`）**！若目标 `<bridgeHome>` 已包含其他 `WorkspaceID` 的非空 Harbor 状态，**直接拒绝恢复**，提示选择全新状态目录（彻底杜绝跨机恢复误覆盖另一个无关工作区）。
2. **无死锁停机与工作区维护互斥闸门**：
   - `ah restore` 全程持有 `backup/backup.lock`（新目录先通过 `ensureHome(targetRoot)` 建立 `0700` 目录与 `.agent-harbor-bridge` 所有权标记后再建锁）。
   - 若 `--stop-running` 被启用：通过内部无备份钩子的停机入口（并注入环境哨兵 `AGENT_HARBOR_SUPPRESS_BACKUP_HOOK=1`）停止活跃受管会话与托管 Magpie，绝不重入触发 `AutoOnStop` 造成自死锁。
   - 在提交切换阶段，按固定顺序获取 `herdr-open.lock` → `profiles-init.lock` → Profile 客户端锁创建闸门 → 按文件名排序的 `profile-client-*.lock` → `sessions.lock` → `magpie/lifecycle.lock` → 根目录锁 → `magpie.lock`，并在锁内复验：无任何活跃受管会话（`agent.list` 无 `observed`/`run_verified` 且无任何 `running-<id>.lock` 被占用）、托管 Magpie 未运行（若 `managedStopForeign` 或 `managedStopUnverifiable` 直接阻断恢复）。
3. **Dry-run 契约**：
   - `ah restore --dry-run` 通过 `restic ls --json <snapshot_id>` 定位 `manifest.json` 并用 `restic dump <snapshot_id> <manifest_path>` 直接流式读取清单，不向磁盘解压文件，不修改目标项目目录或 Harbor 配置。读取远程仓库时传入 `--no-lock`，`rclone` OAuth 远端仍可能刷新其 token。
4. **目标项目路径全局预检与防覆盖**：
   - 在写入任何文件前，一次性校验所有项目的目标映射路径：必须为规范绝对路径、不含符号链接父组件、不与任何受保护路径（`<targetBridgeHome>`、本地仓库、口令/配置文件、客户端根）重叠、且**不同源项目不得映射到同一个或互相嵌套的目标路径**（防止 `--projects-root` 同名目录碰撞）。
   - 若任一目标项目目录已存在且非空，未显式传 `--overwrite-projects --yes`（或 `--harbor-only`）时阻断实际恢复。`--dry-run` 仍列出该项目，标记不写入并提示执行所需的参数。

### 3.2 原子暂存替换与 Harbor 原生重绑定（Rebind）
1. **暂存区构建与同机回滚安全交换**：
   - 同机回滚在提交切换或写入项目文件前必须取得完整的 `trigger:pre-rollback` 快照，除非显式传入 `--skip-pre-snapshot`。允许覆盖项目时，本次安全快照临时启用项目采集，并纳入即将被覆盖的目标文件。
   - 将快照提取至 `<targetBridgeHome>/backup/restore-stage/extract/`，在 `<targetBridgeHome>/backup/restore-stage/next/` 内完整生成重绑后的状态文件与 Profile 目录；校验全部通过后，同机回滚先将原状态文件与 `profiles/` 移入 `restore-stage/prev/` 备份，再将 `next/` 原子移入就位（若中途失败自动从 `prev/` 回退，成功后清理 `restore-stage/`）。
2. **目标 `WorkspaceID` 对齐规则**：
   - 同机回滚：保留本机 `WorkspaceID`；
   - 已执行 `remote prepare` 的远端工作区（存在合法 `remote-context.json`）：读取并绑定 `targetWorkspaceID = remoteWorkspace.ID`（满足 `profiles.go` 对远端工作区 `WorkspaceID == remoteWorkspace.ID` 的强制一致性校验）；
   - 全新本地工作区恢复：生成全新的 16 字节随机十六进制 `WorkspaceID`。
3. **`profiles.json` 重绑与共享现有环境审慎门禁**：
   - `p.Kind == profileIsolated`：将 `Home`、`SQLite`、`Runtime` 重写到 `<targetBridgeHome>/profiles/<p.ID>/...`，补建 `0700` `runtime`/`claude-runtime`，用 `openVerifiedDirectory` + `directoryIdentityFromFD` 重算目标盘目录身份；同时检查隔离 Codex `config.toml` 中是否残留指向旧主机的 `sqlite_home` 或 `log_dir`（若有则在恢复报告中告警或对齐到新 Profile 根）。
   - `p.Kind == profileExisting`：保留 `OriginalPaths`；若本次快照已包含并恢复了该 `existing-environment` 数据（`include_existing_clients == true` 且写入目标路径），核验后更新目录身份；若该外部环境**不在快照载荷内**，异机恢复时将其身份置为待复核状态（不盲目信任目标机上碰巧同名但可能属于另一账号的 `~/.codex` 或 `~/.claude`），要求用户确认环境后再启动。采集时因身份不匹配而跳过的环境在同机回滚后同样需要复核。
4. **`sessions.json`、`ClaudeEnvironment`、`AGYEnvironment` 与停机预览重绑**：
   - 路径重映射同步覆盖 `s.WorkingDirectory`、`s.Candidates[i].Directory`、`s.CodexOptions.WritableDirs` 与 `s.AGYOptions.AdditionalDirs`（去重并校验规范绝对路径）。
   - 更新 `s.Profile.WorkspaceID = targetWorkspaceID` 及隔离 Codex 会话的 `s.CodexHome`。
   - 清空死亡运行态字段：`RunnerPID = 0`、`ProcessGroup = 0`、`StopRequested = false`、`HerdrSocket = ""`、`HerdrAgentName = ""`、`CodexServerPID = 0`、`CodexServerSocket = ""`、`CodexServerSocketID = ""`、**`Ended = nil`**（清除旧 `herdr.reviewed_idle_shell` 等失效窗格 shell 证据，防止恢复时再去核验死窗格）。
   - 合成确定性的历史退出时间：若 `s.Started == true` 且（`s.LastExitAt == nil` 或 `s.LastStartedAt != nil && s.LastExitAt.Before(*s.LastStartedAt)`），令 `exitAt = max(restoreTime, *s.LastStartedAt)` 并置 `s.LastExitAt = &exitAt`。
   - **保持 `stopped-previews/<id>.json` 原始归属不变**：保留 `s.RunToken`、`s.HerdrSocketIdentity`、`s.HerdrTab`、`s.HerdrPane` 以及 `stoppedPreviewRecord.Workspace`（该字段记录的是捕获时 Herdr 的窗口工作区标识如 `w2`，`stopped_preview.go` 按 `RunToken` / `SocketIdentity` / `Tab` / `Pane` / `ProfileID` 匹配，绝不误改为 `targetWorkspaceID`）。
   - **刷新客户端会话级目录证据**：
     - **Claude 会话（`s.ClaudeEnvironment != nil`）**：当绑定的恢复后 Profile 配置根与目标 `s.WorkingDirectory` 均已核验存在时，保留原连接证据（`AuthMethod`、`BaseURL`、`MagpieURL`、`MagpieModel` 等），将 `ConfigDir`、`ConfigIdentity`、`ProjectIdentity` 刷新为目标盘实测目录身份；若 `WorkingDirectory` 发生了跨路径映射（`oldDir != newDir`），由于 Claude `.jsonl` 首部 `cwd` 校验会拦截，保持会话停机并在恢复报告的 `manual_steps` 明确标注需原始路径或人工复核（同规范原路径恢复则必须支持直接精确 `claude --resume <UUID>`）。
     - **AGY 会话（`s.AGYEnvironment != nil`）**：当目标项目目录与已恢复/同机的 AGY 历史根通过校验时，刷新 `ProjectIdentity` 与 `HistoryIdentity`。
5. **托管 Magpie 记录与连接一致性**：
   - 若快照包含 `manifest.managed_magpie`：
     - 当 `include_credentials == true`（已恢复 `magpie/bin/data`、`home`、`web.key`）：写入停机态 `magpie/instance.json`（`PID: 0`、`Executable: ""`、`Digest: ""`、更新 `ConfigDir` 为 `<targetBridgeHome>/magpie/bin/data`，完整保留原 `Address`、`WebAddress` 与 `CodexCallerOnly`），并同步更新 `magpie.json` 中 `managed` 实例的 `ConfigDir` 与各受管会话 `InstanceSnapshot.ConfigDir`，确保后续 `ah magpie start` 继续保持原端口与 `caller-only` / 禁用账号发现模式！
     - 当 `include_credentials == false` 时，同机回滚在提交前将本机 `magpie/bin/data`、`magpie/home`、`magpie/web.key` 和停机配置同步到暂存区。同机回滚也保留匹配的隔离 Profile 客户端环境中的本机登录文件。异机恢复在 `manual_steps` 提示配置并启动托管 Magpie。
6. **隔离 Profile Hooks 重整与写入授权挂起**：
   - 若 `<bridgeHome>` 路径改变且本机具备 `Herdr 0.9.5`，对未禁用 hooks 的隔离 Codex / Claude Profile 执行 `herdr integration install <codex|claude>` 刷新 hook 脚本绝对路径。
   - 写入 `<targetBridgeHome>/backup/backup.json`：**同机回滚**保持 `WriteAuthorized = true` 与原 `ScheduleMinutes`；**异机恢复**置 `ScheduleMinutes = 0` 且 **`WriteAuthorized = false`**（阻断新机一切自动/手动备份与 `prune`，直到用户确认恢复无误后执行 `ah backup now --allow-new-writer` 正式接管）。

---

## 4. CLI、生命周期钩子与 TUI 交互规格

### 4.1 CLI 命令面
顶层注册 `ah backup` 与 `ah restore`（全部支持 `-h`/`--help` 与 `--json`）：
- `ah backup init --repo <URI> [--isolated-s3] [--password-file PATH | --password-stdin] [--rclone-config PATH] [--schedule MINUTES] [--include-credentials] [--include-projects=true|false] [--allow-new-writer] [--json]`
- `ah backup status [--json]`
- `ah backup config [--schedule MIN] [--auto-on-stop=true|false] [--auto-pre-update=true|false] [--include-credentials=true|false] [--include-projects=true|false] [--include-shared-skills=true|false] [--include-existing-clients=true|false] [--respect-gitignore=true|false] [--max-file-size-mb N] [--add-project DIR] [--remove-project DIR] [--exclude-project DIR] [--unexclude-project DIR] [--keep-last N] [--keep-hourly N] [--keep-daily N] [--keep-weekly N] [--json]`
- `ah backup now [--tag TAG] [--prune] [--allow-new-writer] [--operation-id ID [--detach]] [--json]`（别名 `ah backup run`）。隔离 S3 仓库支持持久手动任务。`ID` 为 32 位小写十六进制，重复提交相同参数可继续查看同一任务。服务在发布前记录核验后的上传，重启后继续处理同一快照。`ah workspace backup-status [ID]` 查询任务。
- `ah backup snapshots [--repo URI] [--password-file PATH | --password-stdin] [--rclone-config PATH] [--limit N] [--all-raw | --workspace-history] [--json]`。默认仅列已发布快照。`--all-raw` 同时列原始快照供排障。
- `ah backup prune [--dry-run] [--allow-new-writer] [--json]`
- `ah backup daemon <start|stop|status> [--json]`（及内部 `_backup-daemon`）
- `ah restore [--snapshot ID|latest] [--repo URI] [--password-file PATH | --password-stdin] [--save-password] [--rclone-config PATH] [--map-dir OLD=NEW ...] [--projects-root DIR] [--harbor-only] [--overwrite-projects] [--overwrite-shared] [--stop-running] [--skip-pre-snapshot] [--dry-run] [--yes] [--json]`

### 4.2 自动守护与钩子执行顺序
1. 计划备份由 `prepareHerdr` 启动。CLI 的 `backup init`、`backup config` 与 `backup now --allow-new-writer` 在释放备份锁后同步计划，启动失败时输出告警。隔离 S3 由工作区服务持久化下次执行时间和到期任务，其他仓库由 `_backup-daemon` 执行。`ah backup daemon stop` 关闭计划并保留配置的间隔。已经登记待发布的 S3 上传可以继续完成发布，手动任务独立运行。
2. **`ah stop` / `ah stop-session`**：当 `AGENT_HARBOR_SUPPRESS_BACKUP_HOOK != "1"`、`backup.json` 存在、`WriteAuthorized == true` 且 `AutoOnStop == true` 时，以非阻塞锁与 30s 超时 best-effort 执行一次 `trigger:stop` 快照，任何跳过或失败均不阻塞停机或改变退出码。
3. **`ah update [--skip-backup]`**：
   - **严格先校验安装归属**：先在 `distributionCommand` 中解析并剥离 `--skip-backup`，**先完成 `.agent-harbor-distribution` 脚本安装校验**（其他安装来源或开发构建会先报错）；
   - 确认属于受支持的脚本安装后，若 `backup.json` 存在、`WriteAuthorized == true`、`AutoPreUpdate == true` 且未传 `--skip-backup`，执行同步 `trigger:pre-update` 快照；成功取得 `harbor-complete` 后再调用 `manage.sh update ...`，失败则阻断升级并提示修复或显式传 `--skip-backup`。

隔离 S3 的停机和升级前备份都进入工作区服务的持久任务队列。服务重启后仍执行原停机期限，已登记待发布的上传可以继续确认原快照。已经提交的升级前任务如果遇到仓库变更或备份策略撤销，当前升级会被阻断。

### 4.3 TUI 交互入口（`Settings → Environment & Profiles → Snapshots & backup`）
遵循 [tui.md](agents/tui.md) 共用视觉语言，在 `Settings` 的 `Environment & Profiles` 分组新增 **`Snapshots & backup`** 项：
- 使用 `uiPage`、固定第 0 行 `PinnedTop` + 右上角共享 `←` / `✕` 控件、`groupBand`、`controlRow`、`choiceRow`、`boxedInput` 与 `scrollRail`；宽屏（`>= 90` 列）双栏或清晰上下分区，窄屏（`100×30`、`80×24`、`60×24`）单列零裁切退化，完整支持 `NO_COLOR=1` 与 `AGENT_HARBOR_ASCII=1`。
- 支持配置仓库（URI、口令文件或掩码口令初始化）、步进调整 `Schedule` / `Auto on stop` / `Before update` / `Include projects` / `Include credentials`、`b Backup now`、`r Refresh`、浏览 `harbor-complete` 快照列表并按 `Enter` 查看 `manifest` 预览与显式确认同机回滚（自动停止/拒绝活跃会话提醒、默认不覆盖非空项目目录、可选覆盖切换）。只允许执行与当前快照及覆盖选项匹配的最新成功预览。上下键移动焦点，预览完成后保持焦点行可见。备份或恢复正在写入时，忽略 `✕` 和 `Ctrl+C`。
- 选中已知不同 `WorkspaceID` 的快照时额外提供 `w Replace workspace`，不改变 `Enter` 的普通回滚/空目标恢复流程。确认页显示快照与当前工作区 ID、将替换的 Harbor 状态、逐项核实需停止的受管会话、共享配置保留策略、项目文件处理和写入权暂停状态。项目文件默认恢复到按快照 ID 命名的新同级目录；覆盖原有项目文件须选独立覆盖选项并再次按 `o` 确认。执行前重新核验目标 ID、项目计划和停止清单；任务交给 detached server worker，关闭发起 TUI 不会取消，重连后读取持久任务结果。
- `Replace workspace` 复用快照提取、Profile/Session 重绑定和状态交换引擎，但保留当前远端 `WorkspaceID`、`remote-context.json`、Herdr 启动入口、状态目录与备份仓库配置；Profile 与会话身份按 `WorkspaceID` 而不是相同的文件系统路径绑定。恢复会话保持停止，未随快照恢复的环境/凭据显示待检查。状态交换前写入事务日志。提交前中断会恢复旧状态，提交后中断会完成旧状态归档。成功后把旧 Harbor 状态及受影响的项目文件留在 `backup/replace-archives/`；可用 `ah backup replace-rollback --job-id <JOB_ID>` 预览，并加 `--yes` 交给服务器侧执行旧状态回退。每次接手都保持备份写入禁用，直到既有接手确认流程重新授权。新归档发布后保留最近 3 份已完成归档，并额外保留本次归档、运行中任务及未完成事务引用的归档。

- 当连接已有其他工作区快照的仓库，或在恢复或替换后选择 `b Take over & back up`，确认页显示完整仓库 URI、最近完成的快照 ID 和时间，并提示先停止旧工作区的备份。按 `y` 确认，`Esc` 返回原页。仓库配置入口保存写入授权，备份入口在新快照完成后保存写入授权。服务在提交前复查仓库和最近快照。仓库变化时要求返回刷新，快照变化时显示新快照并再次确认。
- 本地仓库的 TUI 只读快照列表使用 `--no-lock`，关闭弹窗时不会留下该查询的仓库读锁。确认后的写入沿用现有备份锁与 restic 锁。

---

## 5. 分阶段实施与验收标准

1. **Stage 1（`@core` 后端快照引擎与 `ah backup` CLI）**：`backup.json`、口令 FD 派生临时文件、`restic`（含 `-o rclone.program`）/`rclone`/`sqlite3` 封装、锁顺序与受保护路径强排除、SQLite `.backup` 在线热备、项目文件过滤（仅列常规文件/内部相对软链防递归泄漏 + `empty_dirs`）、两阶段 `harbor-complete` 标记、外接盘 `TargetFilesystemID` 挂载核验、`WriteAuthorized` 单写者守卫，以及 `ah backup init|config|status|now|snapshots|prune` + `ah update --skip-backup` 钩子单测。
2. **Stage 2（`@restore` 原生重绑定、原子回滚与 `@daemon` 后台守护）**：`ah restore`（`restic dump` 零落盘 `--dry-run`、同机 `pre-rollback` + `restore-stage` 原子回退交换、异机空目标门禁、`remote-context` `WorkspaceID` 对齐、`profiles.json` 与 `ClaudeEnvironment`/`AGYEnvironment` 身份刷新、托管 Magpie 停机 `instance.json` 保留端口与 `CodexCallerOnly`、`stopped-previews` 原样保留、隔离 Profile Herdr hooks 重装、异机恢复后 `WriteAuthorized=false` 挂起）及 `_backup-daemon` + `prepareHerdr`/`stop` 联动与单测。
3. **Stage 3（`@tui` 设置子页与四尺寸冒烟验收）**：`Settings → Snapshots & backup` 界面交互、单测与真实 Herdr `0.9.5` / tmux 四尺寸（`160×45`、`100×30`、`80×24`、`60×24`）弹窗门禁 `bridge/tests/backup_popup.py`，同步更新 [ui-flow-audit.md](ui-flow-audit.md) 与 [ui-visual-review.md](ui-visual-review.md)。
4. **Stage 4（`@e2e` CNB Linux 真实 `restic` + `rclone` 端到端验收与双轮独立审阅）**：
   - 在 CNB Linux (`linux/amd64`) 上用真实 `restic 0.18`、`rclone`（本地外接盘模拟 + `rclone serve webdav` 云网盘回环）、`sqlite3`、`Herdr 0.9.5`、原生 `codex` 与原生 `claude` 验证：
     1. 写入中 WAL SQLite `.backup` 热备完整性；
     2. `include_credentials=false` vs `true` 及项目内嵌受保护文件的零泄漏断言；
     3. 模拟 `restic` 未完成快照（`harbor-pending`）绝不被 `latest` / 回滚选中；
     4. 外接盘卸载/卷 ID 变化时 `skipped_unmounted` 零误创目录；
     5. 同机回滚（含 `pre-rollback` 与回退保护）；
     6. 模拟容器销毁后异机恢复（含同原规范路径下的精确 `claude --resume <UUID>` 与 `codex resume <UUID>` 恢复验证、路径映射下的 Claude 复核提示、托管 Magpie `CodexCallerOnly` 保留、以及恢复后 `WriteAuthorized=false` 防误写）。
   - 每个实现阶段经只读 `Codex GPT-6.2-Sol (High)` 独立审阅 + 修复后复审（同阶段至多两轮）。
