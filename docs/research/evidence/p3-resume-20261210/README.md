# P3 热切换：2026-12-10 CNB 验收收据

**候选** `6684871cc26bb49d85bbaf7f41331334971dc48f`，Git `bridge/` tree `90b25e023c1cf07e54a1159cdf67a294fdc57bff`。归档的 615 个 tracked blob 全部与提交逐个比对。临时 Go 驱动仅新增一个测试文件；未替换产品函数、Herdr RPC 或 TUI。未创建远程 Work/Codex 任务。

**真实部分**：Linux 内核前台进程组；从项目锁定的源码与补丁独立构建的 Herdr 0.9.5；官方 Codex 0.174.0 Linux amd64 二进制（TUI 和 App Server）；产品入口 `switchProfileCodexLogin`。**合成部分**：两套不可用于公网的身份 A/B、独立 Profile、TLS 回环响应服务；无真实账户、模型推理或额度。每窗命令由 Herdr 运行，真实 TUI 自己向真实 App Server 发起请求。TUI 只能访问合成服务对应的本机端口和隔离目录的 Unix socket，不读实际用户配置。未经过 Harbor 桌面 UI，不是 B1 恢复验收、跨平台保证或性能 SLA。

| 检查 | 观察到的结果 |
|---|---|
| 2 窗，共享池，3 个全新实验 | 每轮同一 App Server；6 个请求 A→B→A，各窗自有历史连续、无兄弟标记。18/18。 |
| 2 窗，私有服务器对照，1 个全新实验 | 两个不同 App Server；相同断言，6/6。 |
| 真实 working 负对照 | 在合成服务暂扣一个真实请求。原生状态 working 与前台 PID 匹配，切换被拒，auth 文件内容和 inode 均未变。恢复后切换成功。该轮合计 7 个合成请求，不纳入上面 24/24。 |
| Linux race、属性、固定 fuzz 种子 | 运行两次；40 个顶层通过，0 失败，4 次直接调用子进程辅助入口按设计 skip。不是持续 fuzz，也不是整个软件库都通过。 |
| 有限形式化检查 | 7 项有限抽象；59 个刻意弱化的规则均有反例。Mac 与 CNB 的模型输出 SHA-256 一致；不等于全程序无界证明。 |

`native-receipts.json` 保存逐窗归因、状态和原始收据摘要；不包含会话文本、身份材料或主机标识。`validation.json` 保存二进制、离线红绿、Linux race 与模型的哈希。原始 JSONL 不入库。N=2 切换耗时是观测值，不可外推成历史 N=50 或“100×”。实际运行结束时专用 UID 没有残留进程。

## 在已准备好的专用 CNB 重放

使用 12 月 10 日原实验的 **合成测试支持包**（`src/lab.py`、`src/driver.py`、隔离 guard、回环 TLS、vendored Python websockets）和独立编译的 Herdr。两份 Python helper、guard 与原生二进制的内容哈希由 `harness/native_pair.py` 在导入/启动前核对。支持包的脚本在原 Mac 实验检查点 `p3-native-20261210-qIdXm6R7/src` 有备份。本目录不是带有所有第三方二进制和依赖的离线发行包。**不要在日常主机启动；不要复制账户、日常配置或 SSH 材料。** 使用专用 CNB，独立的临时目录和未使用的测试 UID 49423。合成 TLS 私钥留在专用实验环境，不需要输出或上传。

以下在已有以上测试资产、Go 离线依赖和精确候选归档的 Linux amd64 实验机上执行。将 `P3_NATIVE_SUPPORT` 设为支持包根（包含 `src` 和 `bin`）；将 `P3_HERDR_PREFIX` 设为包含 `bin/herdr` 的测试前缀；`PROOF` 为本目录绝对路径。`SNAPSHOT_TAR` 应是 `git archive 6684871cc26bb49d85bbaf7f41331334971dc48f bridge` 的输出。模块缓存提前准备好；不允许命令随意下载替代依赖。

```sh
export C=6684871cc26bb49d85bbaf7f41331334971dc48f
export P3_NATIVE_ROOT="$(mktemp -d /workspace/harbor-p3-dot-resume-cnb.XXXXXXXX)"
R="$P3_NATIVE_ROOT"; umask 077
test -z "$(getent passwd 49423)" && ! pgrep -u 49423 >/dev/null
mkdir "$R/work" "$R/bin" "$R/$C" "$R/build-home"
chmod 711 "$R" "$R/work"; chmod 755 "$R/bin"
ln -s "$P3_NATIVE_SUPPORT/src" "$R/src"
for f in guard codex codex-0.174.0; do ln -s "$P3_NATIVE_SUPPORT/bin/$f" "$R/bin/$f"; done
tar -xf "$SNAPSHOT_TAR" -C "$R/$C"
sed "s|@LAB_ROOT@|$R|g" "$PROOF/harness/pinned_driver_test.go.tmpl" > "$R/$C/bridge/zz_native_herdr_driver_test.go"
(cd "$R/$C/bridge" && GOPROXY=off GOTOOLCHAIN=local HOME="$R/build-home" \
 go test -vet=off -mod=readonly -p 2 -c -o "$R/bin/p3driver-6684871" .)
chmod 555 "$R/bin/p3driver-6684871"
python3 -I -B -u "$PROOF/harness/native_pair.py" "$C" pooled
python3 -I -B -u "$PROOF/harness/native_pair.py" "$C" private
P3_NATIVE_BUSY=1 python3 -I -B -u "$PROOF/harness/native_pair.py" "$C" pooled
```

可携带版将原脚本的临时路径变为显式参数，合并 busy/normal 两个入口。原版与可携带版在这个候选上均已实际运行；后者独立复跑了 7 请求 busy 反例。编译测试驱动的 `-vet=off` 不影响单独执行的 race/属性检查；后者用原生 Go vet 默认值。`P3_NATIVE_ROOT` 与其他资料共享祖先目录时，原生程序仅需遍历（不可列出）父级。首次实验遇到 503 是夹具先等 idle、后绑定 PID 的顺序错误，修正为从物理前台核验 TUI PID 后先绑定、再等 idle；未改生产行为。

## 最终候选 N=10 对照（无注入延迟）

同一候选、真实 Herdr、十个同配置的真实 Codex TUI 窗口；按 **私有 / 共享 / 共享 / 私有** 的顺序运行，每次新建隔离 Profile 与全部进程。每轮验证十窗 A→B→A 的账号、逐窗历史和两次切换结果，四轮 **120/120** 合成回环请求正确。每种模式四个 Profile 整组切换样本（两个新实验，各正、反切一次）：私有中位数 **430.85 ms**，共享 **118.65 ms**，中位数之比 **3.63×**。这是 `switchProfileCodexLogin` 返回时间；后续标记按顺序发送，不能当作逐窗首响应对照。与旧 N=50 注入延迟实验不是同一工作负载，不外推到真实服务。用新的可携带脚本另行复跑的 30 个 N=10 请求与 7 个 N=2 busy 请求均正确，不计入上述 120 个。

逐轮原始 SHA-256、纳秒计时、环境边界及可携带 runner 哈希见 [native-scaling.json](native-scaling.json)。同一脚本现在支持 `P3_NATIVE_WINDOWS=10`（默认 2，busy 仅支持 2）；要复现四轮，在前文准备好的隔离环境中分别以 `private pooled pooled private` 运行。N=10 中两个 TUI 共用第一个 Herdr workspace，其余八个各有自己的 Herdr workspace，十个都绑定同一测试 Harbor Profile。`native-receipts.json` 中的旧 portable_wrapper_sha256 对应初版收据提交 `8234ab7` 的两窗脚本；最终版本见 N=10 收据。
