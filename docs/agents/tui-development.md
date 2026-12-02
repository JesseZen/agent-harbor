# Harbor TUI 和业务层协作

Harbor 的 TUI 和 CLI 共用 `bridge/` 内的 Go 业务服务，继续由同一个 `ah` 二进制交付。这轮按功能划清代码职责。页面负责输入、焦点和渲染，服务负责数据、校验、状态变更和并发。优先复用现有服务接口。页面直接访问底层实现时，在改到该流程时把相关调用收进服务。等多个功能有稳定的依赖边界，再考虑提取独立 Go 包。 [业务服务](../../bridge/service.go) · [TUI 组件计划](../tui-shared-components-plan.md)

## 接口与异步结果

- **先定最小接口。** 每个并行任务先约定请求、返回数据和可见错误。涉及长任务时，再约定进度、取消、重试和最终结果。Mock 和真实服务使用同一组 Go 类型和接口。
- **业务与显示各自管理状态。** 服务以 `context.Context` 接收取消请求，返回普通 Go 数据和错误。UI 用 `tea.Cmd` 将结果转换成 `tea.Msg`，由 `Update` 更新焦点、加载提示和错误反馈。常规读取返回单次结果即可。只有安装、传输等需要持续反馈的操作才使用进度事件。
- **按任务处理进度。** 旧任务的结果只能影响对应任务。进度流的背压、取消和关闭应有明确行为，最终成功、失败或取消必须可观测。会话身份、连接意图和授权校验继续在业务层执行。 [产品约定](../spec.md)

## Codex 和 AGY 的分工

| 角色 | 负责的交付 |
| --- | --- |
| 主编排 | 选定一个可验收的功能，确定公共基线和文件归属，安排接口交接、合并顺序和验收。核对实际提交、测试和弹窗效果。 |
| Codex | 复用或定义功能接口，提交 Mock 所需的数据结构和约定。实现真实服务、校验、并发、取消和错误语义，编写业务测试。 |
| AGY | 用 Mock 在现有 Bubble Tea 程序中搭建页面。复用布局、配色与控件，覆盖键鼠、窄屏、加载、空结果和失败状态。合入真实服务后负责把结果接进 `Update` 并做 UI 回归。 |

接口和最小 Mock 先落到共同基线。若新增或调整的 Go 接口与最小 Mock 规模不大（两三百行以内），优先由主编排直接落盘提交公共基线，随后 Codex 与 AGY 双 worktree 同时并行起跑，省去单独拆一轮接口会话的串行等待；只有后端契约本身需要先做深入调研时，才单拆第一阶段给 Codex。并行写入的实现任务使用各自的分支和 worktree，双方从同一提交开始。接口变更由接口负责人更新类型和 Mock，再同步给另一方。两边分别交付提交和测试结果，由同一负责人按依赖顺序合入集成分支。 [现有 Mock](../../bridge/service_fake.go) · [Agent Harbor 编排技能](../../bridge/skills/agent-harbor/SKILL.md)

## 主编排与模型档位

AGY 的独立 Gemini 4 Carbon（High/Medium）适合做外层主编排，负责定接口基线、拆任务、逐行审 diff、合流与实机弹窗验收；跨客户端后端开发用受管 Codex（如 `gpt-6.2-sol` High），重度 TUI 页面重构推荐拉起受管 AGY `gemini-4-neon-high`。涉及并行改代码时给每个写入者独立 worktree：在用户授权无人值守开发时，写入 Worker 开 full access（Codex `--sandbox danger-full-access --approval never`，AGY `--permission-mode auto --dangerously-skip-permissions`）以放行 git worktree 提交与 `httptest` 本地回环端口，同时强制限定只改各自 worktree、测试一律走 `sh bridge/test-local.sh` 隔离运行，合并后立即 `ah stop-session --yes` 回收；只读审阅（`@review`）始终锁死 `--sandbox read-only`。以产出的 diff、提交和实机验收为准。 [模型标识](https://antigravity.google/docs/cli/headless/#select-a-model-effort-or-agent) · [Agent Harbor 编排技能](../../bridge/skills/agent-harbor/SKILL.md)

Google 内置的 `Orchestrator (Carbon)` 在单个 AGY 对话内安排规划和执行模型。独立 Carbon High 会话可以在 Harbor 外层协调有明确职责和 worktree 的 Codex 与 AGY 工作会话。开始前通过客户端模型目录确认模型可用。 [Google Antigravity 模型说明](https://antigravity.google/docs/models#orchestrator)

## 首批试点

用 Remote 安装进度页试跑这个流程。它已有 `RunRemoteSetup(ctx, req, emit)`、真实服务、假服务和进度消息。Codex 核对本次改动所需的进度、取消与重试约定，AGY 用现有 Mock 改善进度页并接回真实服务。一次改动覆盖一条完整路径，让流程能用同一份接口分别验证界面和业务。 [Remote 服务接口](../../bridge/app_remote.go) · [Remote 测试替身](../../bridge/app_remote_test.go)

本地先跑改动相关的 Go 测试，再按 TUI 规范做隔离的 Herdr/tmux 弹窗验收。交付时报告实际覆盖的窗口尺寸和状态。 [开发检查](../../bridge/tests/README.md#development-checks) · [TUI 一致性规范](tui.md)
