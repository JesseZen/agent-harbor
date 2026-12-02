# Agent Harbor 备份存储桥接插件协议与通用 OCI 对象存储插件规格

状态：已纳入 `Codex GPT-6.2-Sol (High)` 规格审阅全部 P0/P1/P2 修订（v2 实施基线） · 分支 `feat/backup-snapshot` · 关联主规格：[backup-snapshot-spec.md](backup-snapshot-spec.md)。

本规格为 Agent Harbor 安全快照系统引入**零厂商耦合的外部存储桥接插件协议（Backup Transport Plugin）**，并提供首个参考插件 **`ah-backup-oci`**（基于标准 OCI Distribution Spec v2 / OCI 1.1 Artifact，原生打通 CNB `oci.cnb.cool` 200 GiB 对象存储配额以及 GitHub `ghcr.io`、腾讯云 TCR、阿里云 ACR 等任意标准 OCI 制品库）。

---

## 1. 真机探针结论与架构边界

1. **真机已验证能力**：
   - `oci.cnb.cool` 随私有代码仓（如新建的 16 核 32 GiB / `67h` 私有仓 `sshdev/harbor-backups`）自动提供，不污染 Git 分支，直接计入对象存储配额；
   - `Bearer` 令牌换取（`scope=repository:<repo>:pull,push`）、`HEAD/POST/PUT` 分片上传、**`GET .../blobs/sha256:<hex>` 带 `Range: bytes=start-end`（`206 Partial Content`）**、以及单 `image.manifest.v1+json` 与多片 `image.index.v1+json` 对可变 `<tag>` 的覆盖发布（`201 Created`）与真实 `restic 0.18 init/backup/check/restore` 全链路实测通过。
2. **核心解耦与诚实边界**：
   - **Harbor 核心零写死 CNB**：核心层仅支持通用 `plugin:<name>://...`（及标准语法糖 `oci://...` → 插件 `oci`）的子进程生命周期与 `127.0.0.1` `restic REST v2` 握手协议。
   - **零知识口令隔离**：Harbor 构建独立的插件子进程环境，剥离一切 `RESTIC_PASSWORD*`、`RESTIC_REPOSITORY*` 及任何密码文件路径变量，存储插件永远只接触 `restic` 客户端加密后的密文块。
   - **GC 与 `prune` 语义说明**：`ah-backup-oci` 将全部活跃密文块固定在根 `<tag>` 可达的 OCI Manifest/Index `layers` 中；`ah backup prune` 从新发布的目录与分片清单中移除已淘汰块（逻辑删除），物理配额释放取决于远端制品库的未引用 Blob 垃圾回收策略。

---

## 2. Harbor 核心：通用存储桥接插件契约

### 2.1 仓库定位符语法与校验
在 `validateBackupRepositoryURI`、`checkBackupRepository` 与 `isRemoteBackupRepository` 中新增：
1. **通用插件 URI**：`plugin:<name>://<target>`（`<name>` 匹配 `^[a-z0-9][a-z0-9_-]{0,31}$`；`<target>` 非空且不含空白、控制字符、`?`、`#` 或 URL userinfo）。
2. **标准 OCI 语法糖**：`oci://<host>[:<port>]/<repo_path>[:<tag>]`
   - 映射到插件 `"oci"`；`<host>` 合法且无 userinfo；`<repo_path>` 至少包含两段规范路径（如 `sshdev/harbor-backups/cnb-dev`），禁止 `.`、`..`、空白、`?`、`#`；可选 `:<tag>` 位于末段之后（默认 `"latest"`，匹配 `^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`）。

### 2.2 插件发现优先级与独立包结构
给定插件 `<name>`：
1. `AGENT_HARBOR_BACKUP_PLUGIN_<UPPER_NAME>_BIN`（`-` 转 `_`）；
2. `<bridgeHome>/plugins/ah-backup-<name>`（校验非符号链接父目录、常规可执行文件且 `perm & 0022 == 0`）；
3. Harbor 可执行同级目录 `<exe_dir>/ah-backup-<name>`；
4. 系统 `PATH` 中的 `ah-backup-<name>`；
5. 当 `<name> == "oci"` 时，回退调用 `<resolved_agent_harbor_exe> _backup-plugin-oci`。
   - `oci` 插件实现位于 `bridge/ociplugin`，Harbor 与独立入口 `bridge/cmd/ah-backup-oci/main.go` 共用 OCI 仓库路径和标签校验。
   - `ah backup status [--json]` 在配置了插件仓库时报告 `plugin:<name>` 工具可用性与解析路径。

### 2.3 子进程握手、`RESTIC_REPOSITORY_FILE` 与只读 `--no-lock`
1. **只读命令免写锁（防读者覆盖写者 Catalog — 解决 P0）**：
   - Harbor 对远程/插件仓库的只读命令（`snapshots`、`ls`、`dump`、`restore`、`cat`）及 `forget --dry-run` 传入 **`--no-lock`**。
   - 这样 `ah backup snapshots`、`ah restore --dry-run` 与 `ah restore` 全程仅向插件发起只读 `HEAD`/`GET` 请求，**绝不写入或删除 `locks/*`，也绝不会触发远端 Manifest `PUT`**，彻底杜绝恢复端/查看端用旧目录覆盖最新备份。
2. **子进程隔离环境与有界生命周期（解决 P1/P2）**：
   - 插件子进程以独立进程组（`Setsid: true`）启动 `<plugin> serve --target <repo_uri>`；
   - 插件环境仅包含基础系统变量（`PATH`、`HOME`、`TMPDIR`、`SSL_CERT_*`、`DOCKER_CONFIG`、`HTTPS_PROXY`/`HTTP_PROXY`/`NO_PROXY` 等）与校验后的 `backend.env` 键值，**绝不传入 `RESTIC_*` 或 `backup.json` 的 `PasswordFile`**；
   - 启动握手受 `min(ctx.Deadline, 10s)` 约束，读取 `stdout` 首行 JSON：`{"version":1,"rest_url":"http://harbor:<hex_secret>@127.0.0.1:<port>/"}`（校验 loopback 地址与非空凭据）。
3. **`RESTIC_REPOSITORY_FILE` 互斥传参（解决 P2）**：
   - `restic 0.18` 禁止同时指定 `-r` 与 `RESTIC_REPOSITORY_FILE`。因此对插件仓库，Harbor **不传 `-r` 命令行参数**，而是将 `"rest:" + rest_url` 写入单次 `0600` 临时文件，仅通过 `RESTIC_REPOSITORY_FILE=<tmp_repo_file>` 传给 `restic`（同时保持 `RESTIC_PASSWORD_FILE` 私有临时文件），命令结束后立即清理。
4. **受调用方超时约束的收尾与错误传播**：
   - `restic` 返回后关闭插件 `stdin`，在 `min(remaining_ctx, 10s)`（若 `ctx` 已取消则给 `2s` 回收预算后向插件进程组发 `SIGTERM` → `SIGKILL`）内等待插件退出；
   - Harbor 为每次插件调用创建私有 `TMPDIR`。回收插件主进程后，Harbor 向该进程组发送 `SIGKILL` 清理遗留的凭据助手等子进程，再删除临时目录。
   - 若插件退出码非 `0`，即使 `restic` 退出码为 `0` 也判定本次操作失败并返回脱敏错误。

### 2.4 凭据配置辅助与全源受保护路径排除
- `ah backup init` / `ah backup config` 支持 `--set-backend-env KEY=VALUE`、`--unset-backend-env KEY` 与 OCI 专用的 `--oci-token-file PATH`。所有 `*_FILE` 值均须指向规范绝对路径的常规文件，权限为 `0600` 或 `0400`。
- 已保存的 `backend.env` 仅用于当前配置的仓库。`--repo` 选择其他仓库时，由显式参数或系统凭据提供鉴权。`ah backup init` 切换仓库时，只保存本次提供的变量。
- `ah backup snapshots` 与 `ah restore` 的临时 `--oci-token-file PATH` 仅传给本次读取的 `oci` 插件。通过 `--save-oci-token-file` 可显式保存到匹配的 OCI 仓库配置。
- **受保护路径强排除**：采集排除和恢复碰撞检查覆盖 `backend.env` 中所有 `*_FILE`、显式 `--oci-token-file`、`$HOME/.cnb/token`、`$HOME/.docker/config.json` 和 `$DOCKER_CONFIG/config.json`。相对 `DOCKER_CONFIG` 以当前工作目录解析。

---

## 3. `ah-backup-oci` 插件规格（`bridge/ociplugin`）

### 3.1 源绑定的鉴权链与跨源重定向脱敏（解决 P1）
1. **源绑定的凭据解析链**：凭据仅发送给目标 `<host>` 原点及其返回的可信 `https://` Bearer `realm`（本地测试仅对 `127.0.0.1`/`localhost` 或 `OCI_INSECURE_HTTP=1` 允许 `http://`，严禁 `https → http` 降级）：
   - 优先级：`OCI_TOKEN_FILE` → `OCI_TOKEN` / `OCI_PASSWORD`（在 `*.cnb.cool` 下若未设 `OCI_TOKEN` 兼容 `CNB_TOKEN`；`OCI_USERNAME` 未设时对 `*.cnb.cool` 默认 `"cnb"`，其余默认 `"token"`） → `git credential fill`（带 `GIT_TERMINAL_PROMPT=0` 与 5s 超时，依次查 `<host>` 与上级主域名如 `cnb.cool`） → `$DOCKER_CONFIG/config.json` / `~/.docker/config.json` → `~/.cnb/token`（仅限 `*.cnb.cool`）。
2. **COS / 对象存储跨源重定向与分步上传安全处理**：
   - 自定义 HTTP 客户端重定向策略：当重定向（如 `GET /blobs/...` 302/307 到腾讯云 COS 预签名地址，或 `POST /blobs/uploads/` 返回跨源 `Location`）发生**跨源（scheme/host/port 任一变化）**时，**立即剥离 `Authorization` 与 `Cookie` 头**（既防凭据外泄，又避免 COS 因携带多余 Bearer 头报 `400 Unsupported Authorization Type`）；
   - 上传 `Location` 基于当前请求 URL 解析并完整保留预签名 opaque query 参数；支持标准 `POST -> 202 Location -> PUT (+ ?digest=...)` 单体上传，若 `307/308` 重定向则基于已落盘临时文件可重放请求体；任何错误输出均剥离 URL query 参数以防泄露预签名签名串。

### 3.2 精确 OCI 1.1 Wire Schema、乐观并发与 Restic REST v2 语义
1. **精确 OCI Schema 与摘要校验**：
   - 统一空配置 Blob：`{}`（`size: 2`, `digest: sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a`, `mediaType: "application/vnd.oci.empty.v1+json"`），首次建库时确保该 Blob 已上传。
   - Catalog JSON 结构：`{"version":1,"revision":<uint64>,"files":{"config":{"digest":"sha256:...","size":...},"data/<hex>":...}}`。
   - 单片模式（去重活跃块 `<= 500`）：`PUT /v2/<repo>/manifests/<tag>`，`Content-Type: application/vnd.oci.image.manifest.v1+json`，`artifactType: "application/vnd.agent-harbor.restic.index.v1+json"`，`layers[0]` 为 Catalog Blob（`application/vnd.agent-harbor.restic.catalog.v1+json`），`layers[1..N]` 为按 Digest 排序的活跃块（`application/vnd.agent-harbor.restic.blob.v1`）。
   - 多片模式（去重活跃块 `> 500`）：每 500 个活跃块构成一个分片 `image.manifest.v1+json`（`artifactType: "application/vnd.agent-harbor.restic.shard.v1+json"`，按其精确序列化字节的 `sha256:...` 执行 `PUT /v2/<repo>/manifests/sha256:...`，`Content-Type: application/vnd.oci.image.manifest.v1+json`），Catalog 单独封装为一个 `image.manifest.v1+json`，顶层向 `manifests/<tag>` 发布 `application/vnd.oci.image.index.v1+json`（`artifactType: "application/vnd.agent-harbor.restic.root.v1+json"`，携带 `Accept` 双类型读取并严格校验所有子 Manifest 与 Catalog Blob 的 `sha256` 和 `size`）。
2. **组提交事务隔离与防旧写覆盖（解决 P0/P1）**：
   - **候选隔离**：每批写入在候选目录上进行，根 `<tag>` `PUT` 确认成功后才更新内存中的已提交状态。明确失败时丢弃候选目录并返回 `500`。若根 `PUT` 超时或响应丢失，通过 `GET /manifests/<tag>` 确认候选摘要。若无法确认候选已生效（包括仍读取到旧摘要或 `404`），远端请求可能仍在执行，插件在本次调用剩余期间拒绝全部写入并以非零状态退出。
   - **单写者与尽力冲突检测**：OCI 注册表（包括 `oci.cnb.cool`）可能忽略或拒绝条件 `If-Match` Manifest PUT。Harbor 对每个仓库标签应用单写者策略。提交前通过 `HEAD /manifests/<tag>` 检查当前摘要（必要时用 `GET`），摘要与上次确认的根不符时返回 `409 Conflict`，相符时执行无条件 `PUT`。检查与发布之间存在竞态窗口，摘要检查只提供尽力而为的并发保护。
3. **严格 Restic REST v2 响应契约**：
   - **区分“未建库（404）”与“损坏/读取失败（500）”**：仅当启动或检查时远端 `GET /manifests/<tag>` 明确返回 `404`（仓库尚未初始化）时，`HEAD /config` 才返回 `404`（触发 `restic` 退出码 `10` 供 `ah backup init` 建库）；若根 `<tag>` 存在但子 Manifest / Catalog / `config` 缺失或校验失败，一律返回 `500`，防止误判为空库重初始化！
   - `POST /?create=true` 幂等。初次建库时，只在插件内存中暂存建库和 `POST /keys/...` 的目录变更，密文 Blob 可先上传。收到 `POST /config` 后，首次发布包含配置和密钥记录的根 `<tag>`（`revision: 1`）。在此之前中断 `restic init`，下次调用仍可从未建库状态重试。
   - `GET /{type}/`：当 `Accept` 含 `application/vnd.x.restic.rest.v2` 时返回 `Content-Type: application/vnd.x.restic.rest.v2` 及 `[{"name":"...","size":123}]`（无匹配返回 `[]`）；`HEAD` 成功返回 `200` 与精确 `Content-Length`。
   - `Range` 兜底切片：客户端带 `Range: bytes=start-end` 读取时，若远端返回 `206` 并带匹配 `Content-Range` 则直接流式透传；若某 OCI 实现忽略 `Range` 返回 `200` 全量流，插件在流上精确丢弃前 `start` 字节并截取 `end-start+1` 字节，向 `restic` 返回标准 `206 Partial Content` 与 `Content-Range`，确保 `restic` 部分包读取在任何兼容 Registry 上 100% 正确。
