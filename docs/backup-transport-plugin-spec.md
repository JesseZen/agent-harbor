# Agent Harbor 备份存储桥接插件协议与通用 OCI 对象存储插件规格

状态：基于 CNB `oci.cnb.cool` 真机实测制定 · 分支 `feat/backup-snapshot` · 关联主规格：[backup-snapshot-spec.md](backup-snapshot-spec.md)。

本规格为 Agent Harbor 安全快照系统引入**零厂商耦合的外部存储桥接插件协议（Backup Transport Plugin）**，并提供首个参考插件 **`ah-backup-oci`**（基于标准 OCI Distribution Spec v2 / OCI 1.1 Artifact，原生打通 CNB `oci.cnb.cool` 200 GiB 对象存储配额以及 GitHub `ghcr.io`、腾讯云 TCR、阿里云 ACR 等任意标准 OCI 制品库）。

---

## 1. 真机探针结论与设计目标

经针对 `oci.cnb.cool` 与 `restic 0.18.0` 的实机联调验证，确认以下关键事实：
1. **标准 OCI 1.1 通用制品完备支持**：`oci.cnb.cool` 随任意私有代码仓库（如已创建的 16 核 32G 专用私有仓 `sshdev/harbor-backups`）自动附带，与 Git 分支/提交完全隔离，直接计入对象存储配额。
2. **读写与字节范围能力**：
   - `Bearer` 令牌交换（`scope=repository:<repo>:pull,push`）支持个人访问令牌（`OCI_TOKEN` / `OCI_TOKEN_FILE`）、容器内标准 `git credential fill` 与本机 `cnb login`（`~/.cnb/token`）；
   - `HEAD /v2/.../blobs/sha256:<hex>`、`POST .../blobs/uploads/` + `PUT ...?digest=sha256:<hex>`（`201 Created`）以及 **`GET .../blobs/sha256:<hex>` 带 `Range: bytes=start-end`（`206 Partial Content`）** 均实测通过，完整支撑 `restic` 的按需分片局部读取；
   - 自定义 `artifactType` 的 `application/vnd.oci.image.manifest.v1+json` 与多片索引 `application/vnd.oci.image.index.v1+json` 均支持对同一可变 `<tag>` 原地覆盖更新（`201 Created`）并具备即时写后读一致性；普通令牌无 `DELETE` 权限，通过从新版本 Manifest/Index 移除已删条目即可完成逻辑删除并交由远端 GC 回收未引用分片。
3. **架构解耦原则**：
   - **Agent Harbor 核心代码零写死 CNB 逻辑**：Harbor 核心仅定义通用的 `plugin:<name>://...`（含语法糖 `oci://...` → 插件 `oci`）子进程拉起与一次性本地回环 `restic REST` 握手协议，且**绝不向存储插件传递 `restic` 仓库加密口令**（插件仅接触 `restic` 已加密的密文块）。
   - **独立 `ociplugin` 包与可插拔二进制**：`oci` 插件实现位于完全独立、不依赖 `package main` 的子包 `bridge/ociplugin`（同时提供独立插件入口 `bridge/cmd/ah-backup-oci` 与单二进制内置子命令兜底 `_backup-plugin-oci`），任何第三方网盘也可按同一 10 行 JSON 握手协议编写 `ah-backup-<name>` 放入 `<bridgeHome>/plugins/` 接入。

---

## 2. Harbor 核心：通用存储桥接插件契约（Transport Plugin Protocol）

### 2.1 仓库定位符语法与校验
在 `validateBackupRepositoryURI` 与 `checkBackupRepository` 中新增两类远程插件 URI（`isRemoteBackupRepository` 返回 `true`）：

1. **通用插件 URI**：`plugin:<name>://<target>`
   - `<name>` 必须匹配 `^[a-z0-9][a-z0-9_-]{0,31}$`；
   - `<target>` 非空，禁止包含空白字符、控制字符、`?`、`#` 或 URL userinfo（`user:pass@`）。
2. **标准 OCI 语法糖**：`oci://<host>[:<port>]/<repo_path>[:<tag>]`
   - 等价映射到插件 `<name> = "oci"`；
   - `<host>` 合法非空且无 userinfo；`<repo_path>` 清洗后至少包含两级路径段（如 `sshdev/harbor-backups/cnb-dev`），各段不含 `..` 或空白；可选 `:<tag>` 位于最后一段路径之后（默认 `latest`，合法字符 `[A-Za-z0-9_.-]{1,128}`）。

### 2.2 插件可执行文件解析优先级
给定插件名 `<name>`（如 `oci`）：
1. 环境变量 `AGENT_HARBOR_BACKUP_PLUGIN_<UPPER_NAME>_BIN`（将 `-` 转为 `_`，如 `AGENT_HARBOR_BACKUP_PLUGIN_OCI_BIN`）；
2. `<bridgeHome>/plugins/ah-backup-<name>`（校验非符号链接目录、`0700` 父目录、常规可执行文件且无组/其他写权限 `perm & 0022 == 0`）；
3. Harbor 可执行文件同级目录 `<exe_dir>/ah-backup-<name>`；
4. 系统 `PATH` 中的 `ah-backup-<name>`；
5. 当 `<name> == "oci"` 且外部未安装独立 `ah-backup-oci` 时，回退调用当前已解析 Harbor 可执行文件自身的隔离入口 `<resolved_exe> _backup-plugin-oci`（同样作为独立子进程启动并走完整 stdio 握手）。

`ah backup status [--json]` 在配置了插件仓库时，在 `Tools` 列表中报告对应插件（如 `plugin:oci`）的可执行路径与可用性。

### 2.3 零知识子进程生命周期与 `RESTIC_REPOSITORY_FILE` 传递
每次 `backupRestic` 对插件仓库执行单次 `restic` 命令时：
1. **环境隔离**：
   - 子进程环境继承系统基础环境与 `<bridgeHome>/backup/backend.env` 键值对；
   - **强制剥离**一切 `RESTIC_PASSWORD*`、`RESTIC_REPOSITORY*` 变量（存储插件对明文数据与加密口令零知情）。
2. **启动与握手**：
   - 执行 `<plugin_cmd> serve --target <repo_uri>`，建立匿名 `stdin` 管道（供父进程通知优雅退出）与 `stdout`/`stderr` 管道；
   - 插件在 `10s` 启动超时内在 `127.0.0.1:0` 开启 HTTP 服务，生成单次运行随机 32 字节十六进制 Basic Auth 凭据（`harbor:<hex_secret>`），向 `stdout` 输出单行 JSON 并刷新：
     ```json
     {"version":1,"rest_url":"http://harbor:<hex_secret>@127.0.0.1:<port>/"}
     ```
3. **无命令行泄露调用 `restic`**：
   - Harbor 校验 `rest_url` 严格指向 `http://harbor:<non_empty>@127.0.0.1:<port>/`；
   - 将 `"rest:" + rest_url` 写入单次 `0600` 临时文件，通过环境变量 **`RESTIC_REPOSITORY_FILE=<tmp_repo_file>`**（而非命令行 `-r <url>` 参数！）传给 `restic`，确保 `ps` / `/proc/<pid>/cmdline` 不暴露回环鉴权口令；命令结束后立即删除临时文件。
4. **优雅刷盘与收尾**：
   - `restic` 进程退出后，Harbor 立即关闭插件 `stdin` 管道；
   - 等待插件在 `15s` 内完成最终刷盘校验并以退出码 `0` 退出（超时则发 `SIGTERM` → `SIGKILL`）；
   - **严格结果判定**：若 `restic` 成功但插件子进程以非零退出码退出（例如最终刷盘失败），本次操作整体按失败返回，绝不静默丢块。

### 2.4 `backend.env` 写入辅助与受保护路径联动
- 在 `ah backup init` 与 `ah backup config` 增加便捷参数：
  - `--set-backend-env KEY=VALUE`（可重复，校验合法键名、拒绝 `RESTIC_PASSWORD*`/`RESTIC_REPOSITORY*`，原子合并写入 `0600` 的 `<bridgeHome>/backup/backend.env`）
  - `--unset-backend-env KEY`（可重复）
  - `--oci-token-file PATH`（校验 `PATH` 为规范绝对路径、常规文件且 `perm & 0077 == 0`，等价设置 `OCI_TOKEN_FILE=<PATH>`；同时在 `ah restore` 新增可选 `--oci-token-file PATH` 透传给读取器并在落盘配置时写入目标 `backend.env`）。
- **受保护路径联动**：在 `backup_stage.go` 与 `backup_restore.go` 构建受保护路径集合时，自动将 `backend.env` 中所有以 `_FILE` 结尾且值为绝对路径的条目（如 `OCI_TOKEN_FILE=/Users/jesse/.ssh/.cnb_token`）加入强排除列表，确保外部令牌文件绝不会被项目遍历器误上传或被恢复覆盖。

---

## 3. `ah-backup-oci` 插件规格（`bridge/ociplugin`）

### 3.1 远端鉴权解析链（按优先级依次尝试）
针对目标 `<host>`（如 `oci.cnb.cool`、`ghcr.io` 等）：
1. **显式令牌文件 `OCI_TOKEN_FILE`**：使用 `O_RDONLY|O_NOFOLLOW|O_NONBLOCK` 校验为私有常规文件（`perm & 0077 == 0`，`<= 16 KiB`）读取 token；用户名取 `OCI_USERNAME`（未设时若域名为 `cnb.cool` / `*.cnb.cool` 默认 `"cnb"`，否则默认 `"token"`）。
2. **显式环境变量 `OCI_TOKEN` / `OCI_PASSWORD`**：用户名规则同上（在 CNB 流水线中若设置了 `CNB_TOKEN` 且未设 `OCI_TOKEN`，当目标域名属于 `cnb.cool` / `*.cnb.cool` 时兼容读取 `CNB_TOKEN_USER_NAME` / `"cnb"` + `CNB_TOKEN`）。
3. **标准 `git credential fill`**：依次对 `<host>` 及其上级主域名（如 `oci.cnb.cool` → `cnb.cool`）执行带 5s 超时与 `GIT_TERMINAL_PROMPT=0` 的非交互 `git credential fill`（在 CNB 开发容器内开箱即用，零手工配置）。
4. **本机 CLI / Docker 凭据文件回退**：
   - 若 `$DOCKER_CONFIG/config.json` 或 `~/.docker/config.json` 中存在精确 `<host>` 的 `auth` 条目则解析使用；
   - 当目标域名属于 `cnb.cool` / `*.cnb.cool` 且 `~/.cnb/token` 存在对应 `access_token` 时读取使用（若距离 `expires_at` 不足 5 分钟且 `PATH` 中有 `cnb`，先带 5s 超时运行一次 `cnb status` 触发刷新再重读）。

支持标准 OCI `401 WWW-Authenticate: Bearer realm="...",service="..."` 令牌换取（请求 `scope=repository:<repo_path>:pull,push`）并在内存缓存令牌，遇到 `401` 自动重换一次。单测与回环验收中对 `127.0.0.1` / `localhost`（或显式 `OCI_INSECURE_HTTP=1`）支持 `http://`。

### 3.2 Restic REST Server v2 完整实现与分片 OCI 清单
本地回环服务仅绑定 `127.0.0.1`，所有请求强制常量时间校验 `Authorization: Basic` 单次口令，仅接受 `restic` 标准路径（`/?create=true`、`/config`、`/{type}/`、`/{type}/{name}`，其中 `type ∈ {data, index, keys, locks, snapshots}`，`name` 为合法单段无路径分隔符标识）：

1. **目录与分片模型（Sharded OCI 1.1 Layout）**：
   - 内存目录表 `Catalog` 维护 `key ("config" | "<type>/<name>") -> {Digest: "sha256:<hex>", Size: int64}`。
   - 为确保远端 OCI Registry 垃圾回收（GC）永远不会误删任何活跃 `restic` 分片，同时避免超大规模仓库单 Manifest 体积超限：
     - 将去重后的活跃数据块描述符按 `Digest` 字典序每 **500 个** 切分为一个分片 Manifest（`application/vnd.oci.image.manifest.v1+json`，`artifactType: "application/vnd.agent-harbor.restic.shard.v1+json"`），未发生变动的分片缓存其 Manifest Digest 无需重复上传；
     - 目录表 JSON 本身作为单独的 Catalog Blob（`application/vnd.agent-harbor.restic.catalog.v1+json`）；
     - 当活跃块总数 `<= 500` 时，直接向 `PUT /v2/<repo_path>/manifests/<tag>` 发布单层组 `image.manifest.v1+json`（`layers[0]` 为 Catalog Blob，`layers[1..N]` 为全部活跃数据块）；
     - 当活跃块总数 `> 500` 时，按摘要上传有变动的分片 Manifest（`PUT /v2/<repo_path>/manifests/<shard_digest>`）与 Catalog Manifest，并向 `manifests/<tag>` 发布顶层 `application/vnd.oci.image.index.v1+json`（`artifactType: "application/vnd.agent-harbor.restic.root.v1+json"`）。
2. **流式传输与组提交（Group Commit）一致性**：
   - **仓库状态判定**：启动时读取 `GET /v2/<repo_path>/manifests/<tag>`；若返回 `404`，标记仓库未初始化（此时 `HEAD /config` 返回 `404` 以便 `restic` 识别未建库返回退出码 `10`；收到 `POST /?create=true` 后标记已创建并提交初始空清单）。
   - **流式上传防爆内存**：`POST /config` 与 `POST /{type}/{name}` 将请求体边读边算 `SHA-256` 落入临时文件（上限 `512 MiB`），先发 `HEAD /blobs/<digest>` 去重，不存在则流式上传至 OCI（支持 `202 Location` 单次 `PUT` 上传），严禁把多个 `16 MiB` pack 全塞进内存字节切片。
   - **Group Commit 合并刷盘**：并发完成的多个 `POST` / `DELETE` 请求通过组提交协调器合并入同一次远端 Manifest `PUT`；**任何 `POST` 或 `DELETE` 必须在包含该变更的远端 Manifest `PUT` 成功返回 `200/201` 后，才向 `restic` 返回 `200 OK`**，确保断电或强杀绝不丢失已确认块。
   - **流式读取与 `Range` 透传**：`GET /config` 与 `GET /{type}/{name}` 将 `Range` 请求头直接透传给远端 `GET /v2/<repo_path>/blobs/<digest>`，原样流式转发 `200 OK` 或 `206 Partial Content`、`Content-Length` 与 `Content-Range`。

---

## 4. 实施与验收标准

1. **单元与竞态测试（`bridge/ociplugin/*_test.go` + `bridge/backup_plugin_test.go`）**：
   - 本地回环模拟 OCI v2 Registry（含 Bearer 挑战令牌交换、超过 500 个对象的多片 `OCI Image Index` 分片升级与收缩、并发 `POST` 组提交合并、`Range: bytes=...` `206` 局部读取、`401` 令牌过期重刷、插件异常退出阻断标记、`OCI_TOKEN_FILE` 受保护路径排除、`RESTIC_REPOSITORY_FILE` 进程命令行无泄露）；
   - 真实 `restic 0.18` 对接回环 `ah-backup-oci` 完成 `ah backup init --repo oci://127.0.0.1:<port>/org/vault:dev` → `ah backup now` → `ah backup prune` → `ah restore` 闭环测试。
2. **独立审阅（至多两轮 `Codex GPT-6.2-Sol High`）**：规格审阅 + 实现审阅与回归复审。
3. **真实 CNB 线上 `sshdev/harbor-backups` 端到端实测**：
   - 使用新建私有仓 `oci://oci.cnb.cool/sshdev/harbor-backups/e2e-live`：
     1. 在本机 Mac（或 CNB 容器 #1）通过 `~/.ssh/.cnb_token`（`--oci-token-file`）执行 `ah backup init` + `ah backup now` 将真实 Harbor 会话、Profile 与测试项目加密推入 CNB 200G 对象存储；
     2. 在 16 核 32G CNB 远端容器内（零额外配置，直接走容器内凭据或 `--oci-token-file`）执行 `ah restore --repo oci://oci.cnb.cool/sshdev/harbor-backups/e2e-live --yes` 异机恢复并校验完整性，测试完成后清理临时测试制品包。
