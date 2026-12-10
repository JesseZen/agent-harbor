# P3 热切换续接 · 2026-12-10

新分支 `dot/p3-resume-20261210` 从上一轮集成分支的
`4da8a03c52da1ec4faabf10c378f092a71994d0b` 分出。
没有改动原有七个 P3 worktree。默认仍关闭，只在 Linux 隔离 Profile
显式启用。B1 的 reviewed resume 和要求逐窗回调的状态栏仍然走私有 App Server：
共享服务器能读出兄弟窗的 UUID，但这不能证明当前窗挂载了它。

## 起点和验收口径

[上一轮报告](codex-p3-account-switch-evidence-20261210.md)的 45 次切换、
960/960 个原生 Codex TUI 下一请求，使用真实 Codex、替身 Herdr 和本地合成账号。
N=50 的组返回中位数从 16.094 s 降至 0.281 s（57.3×），逐窗首请求从
8.312 s 降至 0.742 s（11.2×）。这是上述旧版矩阵，不是本分支的新性能成绩。
后续 N=100 单桶有 300/300 个请求，但没有配对的 100 窗私有组；不据此
外推 100×。未声称全仓测试通过或代码已减半。

**联合原生烟测已越过一个旧门槛。** 在 CNB 的隔离 Linux 环境，真实 Herdr
承载两个官方 Codex TUI；两窗经同一个 App Server 接入，调用实际
`switchProfileCodexLogin`，切换前两窗的请求均走合成 A，切换后均走合成 B，
本地端点共返回 4/4 个 HTTP 200。一次 N=2 切换约 108 ms，无私有对照；
这验证了这条联合链路，不是 50 窗速度复测、性能分布或公网账户验收。
这一轮针对旧集成基线，不给后面的代码修订倒签。

## 准入：不能把类型未知当成 hooks 已关闭

旧代码把整个 features 对象解码成 Go 布尔值映射并忽略错误；
例如 `{"features":{"hooks":null}}` 里的 null 会变成零值 false。
只有原生协议中的布尔字面值 `false` 是关闭钩子的正面证据。
私有回退不代替明确的运行错误，其他资格判断保持不变。

- 红测试：`4ee9b1d`；修复：`f583056`。
- 生产属性 `TestP3PoolNeedsExplicitBooleanHooksProperty` 固定种子，生成
  180 组配置，覆盖 9 种 hooks 类型/缺失值与通知回调。用合成协议输入
  发现错误；不声称官方当前会发出这些反例。
- 复审又提出了一个合成协议边界：`features` 原始对象中，即便最后一个
  同名 `hooks` 恰为 `false`，重复成员也不是明确证据。红测试 `98090e6`
  至修复 `121ac29`；另有 27 种顺序、值和拼写组合。这里验证的是
  `features` 对象内的重复，不声称拦截整个原生 RPC 的所有重复成员。
- 复现：在各自 commit 的 `bridge/` 目录执行
  `go test -v -run '^TestP3Pool(NeedsExplicitBooleanHooks|RejectsDuplicateHooks)Property$' .`。
  Linux 竞态回归见[测试说明](../../bridge/tests/README.md#codex-pooled-account-switching-linux-experimental)。

## 后续独立议题（不是共享切换已验收功能）

- 私有状态栏的 quota 视图在 `bridge/codex_statusline.go:213–215,264–288`
  按 workspace / 第一项 active 放行；共享/私有显式账号确认在
  `bridge/codex_accounts.go:223–245` 需要唯一的完整 user + workspace。
  不应将后者的保证写到前者名下；应另做同一 workspace 不同用户、
  多个 active 和真正单一 active 的独立回归。
