# Harbor TUI 共享组件重构计划

**Bubbles 做基础组件，Glyph 按需拿成品源码。** 沿用 Bubble Tea v2、Bubbles v2、Lip Gloss v2 和 Harbor 的 `uiPage`。当前依赖版本见 [`bridge/go.mod`](../bridge/go.mod)。从已经成熟的页面提取布局和控件，再分批用它们改善旧页面。后续页面应能通过传入数据、状态和动作组合已有组件。 [TUI 一致性规范](agents/tui.md) · [UI 和业务层协作](agents/tui-development.md)

## 组件来源

- **Bubbles**。现有搜索和编辑已使用 `textinput`。等待状态使用共享 `uiSpinner`，Accounts 是第一个调用方。普通可搜索列表、可滚动详情和进度条优先评估 `list`、`viewport` 和 `progress`，通过 Harbor 的共享层统一样式和交互。 [等待组件](../bridge/app_ui_spinner.go) · [Bubbles v2](https://github.com/charmbracelet/bubbles/blob/v2.2.2/README.md)
- **Glyph**。从 Gallery 选适用的组件，按需引入 Go 源码和相关测试。统一适配 Harbor 的配色、焦点、快捷键、鼠标和窄屏布局，保留采用版本或提交和许可证。Remote 的 CLI 勾选列表是 `multi-select` 的首个适配候选。 [Glyph Gallery](https://truffleagent.com/glyph/) · [多选组件源码](https://github.com/truffle-dev/glyph/tree/main/components/multi-select)
- **Harbor 现有控件**。以 `New session`、`Options` 为布局和交互样板，复用 `uiPage`、`controlRow`、`groupBand`、`choiceRow`、固定底栏和滚动条。`choiceRow` 已用于恢复目标选择和备份回滚确认。 [共享控件](../bridge/app_ui.go) · [当前视觉走查](ui-visual-review.md)

## 落地顺序

1. **优先共用双栏。** Codex 和 AGY 的 `Options` 已共用 `codexOptionColumns`。基于这段实现提取共享双栏布局，收拢列宽分配、分隔线、可视范围和鼠标热区换算。由页面提供分栏条件、窄屏内容和焦点行为。完成后用 `CLI clients` 或 `Remote` 验证列表加详情的调用方式。 [现有双栏代码](../bridge/app_codex_options_ui.go)
2. **接入列表、滚动和多选。** 用 Bubbles 处理普通列表及只读详情的滚动。`Sessions` 等有分组、折叠和不同高度行的列表继续管理自己的结构，按重复点共享光标和可见范围处理。用 Remote 验证 Glyph 多选适配。确认与进度页可共享外壳，各流程继续负责自己的确认文案、业务状态和授权。 [Remote 页面](../bridge/app_remote_ui.go) · [现有详情页外壳](../bridge/app_secondary_ui.go)
3. **分批改进旧页面。** 优先处理仍使用旧式交互字段的 Extensions、会话 Review 和 Magpie 页面。用共享字段行、分组和底栏改善布局、信息层级和焦点。每个共享组件保留一个容易找到的最小调用示例，供新页面复用。 [当前流程走查](ui-flow-audit.md)

## 验收

每批检查新旧调用方的焦点、点击、滚动、底栏和窄屏切换。在隔离的 Herdr/tmux 中覆盖外层 `160×45`、`100×30`、`80×24`、`60×24`，按实际弹窗大小核对。视改动补测取消、返回、缩放以及 `NO_COLOR` 和 ASCII 模式。留存脱敏 ANSI 供视觉对照，并更新流程走查和视觉检查的状态。 [弹窗验收指南](../bridge/tests/README.md#terminal-visual-evidence)
