# Harbor TUI Design System

This contract applies to pages, dialogs and shared controls. Check the current implementation and accepted visuals before using an older capture as a reference. [Flow audit](../ui-flow-audit.md) · [Visual review](../ui-visual-review.md)

## Semantic Color Tokens

Use the semantic roles in `harborPalette` through shared styles and controls. Page code must never hard-code hex values or substitute roles that happen to share a color. Preserve the dark gray surface, readable status colors and established icons in color, `NO_COLOR` and ASCII modes. [Palette source](../../bridge/app_style.go)

| Token | Hex | Use |
| --- | --- | --- |
| `bg` | `#282A33` | Default page and row background |
| `brand` | `#80D8CF` | Keyboard cursor, active controls and active pane heading |
| `ink` | `#22252E` | Dark foreground on a light accent fill |
| `text` | `#ECECF2` | Primary content and default row label |
| `label` | `#9397A4` | Secondary labels |
| `value` | `#9397A4` | Secondary values and metadata |
| `muted` | `#777D8C` | Supporting copy, placeholders, disabled and inactive content |
| `border` | `#4B505F` | Borders, dividers and idle control outlines |
| `button` | `#333742` | Group bands and neutral chrome fills |
| `section` | `#BEB7F2` | Section accent, focused search outline and applied selection |
| `title` | `#94B9EF` | Informational titles and starting status |
| `key` | `#B4B7C2` | Secondary key labels and table headers |
| `clientCodex` | `#BEB7F2` | Codex identity in Accounts |
| `clientAGY` | `#94B9EF` | Antigravity identity in Accounts |
| `clientClaude` | `#E5A277` | Claude Code identity in Accounts |
| `ok` | `#99C793` | Healthy, verified or successful state |
| `warn` | `#DAB77E` | Warnings, blocked states and unapplied edits |
| `bad` | `#E3A09B` | Errors and failed states |
| `idle` | `#9397A4` | Neutral idle status accent |
| `selBg` | `#3A4050` | Mouse hover background for rows and controls |
| `closeBg` | `#6E383C` | Resting close-button background |
| `closeHoverBg` | `#B84A52` | Hovered close-button background |

## Row State Machine

Start with `row := m.rowStyle(id, cursor, selected)`. Render the marker, optional selection mark and primary label together with `row.line(row.marker()+mark+label, "text", lineW)`. `row.marker()` supplies the cursor marker and `mark` supplies the selection mark when the list uses one. Apply hover to every physical line and its trailing cells. [Shared row style](../../bridge/app_ui.go) · [Accounts table](../../bridge/app_accounts_ui.go)

| State | Primary foreground | Background | Symbols and standard call |
| --- | --- | --- | --- |
| Normal | `text` | `bg` | Blank cursor slot. Use `row.line(row.marker()+label, "text", lineW)`. |
| Cursor | `brand` | `bg` | `>` shares the label's style. Use `row.line(row.marker()+label, "text", lineW)`. |
| Selected | `section` | `bg` | Blank cursor slot, then `✓` when the list shows applied selection. Use `row.line(row.marker()+mark+label, "text", lineW)`. |
| Cursor + selected | `section` | `bg` | `>` and `✓` share the label's style. Use `row.line(row.marker()+mark+label, "text", lineW)`. |
| Hovered | Foreground from the underlying state | `selBg` | Keep the underlying symbols and reuse the same row for `row.line(indent+subtitle, "muted", lineW)` on every subtitle line. Register each full line under the same hover ID. |
| Disabled | `muted` for every role | `bg`, or `selBg` if passed a hovered row | Skip disabled targets in cursor navigation and hit testing. Use `row.line(row.marker()+label, "text", lineW)` with `disabled` set and no cursor. A disabled `choiceRow` supplies `×`. |

For the default `text` role, foreground precedence is disabled, selected, cursor, normal. Explicit status, warning, client and measurement roles retain their semantics except when disabled. Accounts uses these roles for table cells and paints the marker with the primary cell. Never paint `row.marker()` separately with `brand`. Use `chromeText` for symbols with ASCII equivalents.

## Layout Archetypes

Choose the layout from the controls the user needs. A split page must never show two interactive `>` cursors at once.

| Archetype | Focus and responsive layout | Golden examples |
| --- | --- | --- |
| Wizard / Form | One cursor in the left form. The right summary is read-only, with no cursor, focus or action targets. Stack it below the form on narrow screens. | [Add remote machine Step 2](../../bridge/app_remote_ui.go) · [First-run Step 2](../../bridge/app_first_run_ui.go) |
| Dual-Pane Workbench | Use `Tab` to switch panes only for a long interactive candidate drawer. Brighten the active `▸ Title` with `brand`. Mark the unfocused interactive pane with `uiPage.Inactive` so its heading, group bands, unselected rows, metadata, inline choice bars and scroll rail dim symmetrically to `muted` while preserving a soft `section` anchor on the applied selection and removing its `>`. Pure read-only previews (such as Launch summary or Native connection) stay un-dimmed. Keep drawer and search state when a resize returns the page to one column. | [New session](../../bridge/app_new_workbench.go) · [Options](../../bridge/app_codex_options_ui.go) |
| List / Table | Keep one row cursor. Use shared list rendering for ordinary results and aligned semantic cells for tables. Any adjacent preview is read-only. | [Accounts](../../bridge/app_accounts_ui.go) · [Sessions](../../bridge/app_sessions_ui.go) |

## Global Keyboard & Mouse

| Input or element | Contract |
| --- | --- |
| Primary tabs | Give each top-level target one cell of padding on either side. Leave a neutral two-cell gutter between targets (one cell when constrained), never included in the hit region or the fill/underline. Use a filled selection or plain-text brackets. `Left` / `Right` and `h` / `l` change pages. Keep all five targets visible and expand the current or focused tab's label on narrow screens. Profiles lives in Settings and remains reachable with `p`. |
| Secondary category tabs | Use `uiPage.categoryTabs` as in Extensions and Connections. Number the categories, bracket the active text, and underline **only the visible text** on hover, never the adjacent whitespace. `Tab` / `Shift+Tab` cycle; a number selects directly without changing the main tab or reloading the already active list. Text fields and modals keep their keys. Omit the right-aligned key hint before it would crowd a target. |
| Row navigation | `Up` / `Down` and `k` / `j` move through active rows, fields or documents. Skip read-only form controls. |
| `choiceRow` | `1` / `2` / `3` select the corresponding enabled choice and update its preview. `Enter` confirms the current choice. |
| Mouse rows | The first click on an unfocused row moves the cursor. Clicking the focused row applies it. Stepper arrows, explicit segments and right-pane Options candidates apply directly. |
| Single-value stepper | Pass all candidate labels in `Segments` for a control row. Use the shared `stepperValue` for an inline layout and reserve width with `stepperValueWidth`. Center the value in the reserved slot and keep both arrows at fixed X coordinates. Give each arrow its own target and make it move one choice in the indicated direction. Keep the reserved value slot clickable for the control's primary action. |
| `Tab` / `Shift+Tab` | Never focus footer actions. Follow the chosen layout. Inside a form, move among its interactive fields where supported. In Choose project, switch between the search and list. |
| Search and edit | Use the shared search box with a muted idle border, pale purple focus border, `⌕`, gray in-field placeholder and real input cursor. Text fields own ordinary characters. Typing replaces the placeholder and clearing restores it. Use shared `⎋` and `↵` labels while dispatching the actual keys. |
| Footer | Dock at most two lines at the bottom. Keep each key with its action, show only applicable hints and use `...` for overflow. Omitted hints remain available by key. Base body capacity on the displayed footer. |
| Activation feedback | A visible, enabled shared footer action may flash on its actual key or click. Dispatch first; only the paint expires asynchronously. Never wait, keep a stale frame, move hit targets, or replay an action. Cancel the previous pulse on repeat, resize or change of surface. Provide same-width non-color feedback. |
| Feedback and content | Show each condition once. Use one muted line for an empty state. Keep actionable consequences with the decision, key instructions in the footer, technical evidence in Details and general usage in Help. Unavailable actions must never duplicate an existing explanation. Preserve error evidence across Details and Help. |
| `Esc`, back and confirmation | Follow the [searchable list](#searchable-lists) and [window-level Back](#window-level-back) rules. Preserve visible Enter targets, the caller's context and safe confirmation defaults. Derive dangerous confirmations from product semantics and preserve Profile, Conversation and connection requirements. |
| Unsaved changes / exit confirmation | Use a centered `uiConfirmModal` over the current page when returning or exiting would discard edits. Apply it after window controls so row 0, including `←` and `✕`, dims with the page. Disable all underlying hit targets and give the modal exclusive keyboard and mouse input. Default to keeping edits and preserve the caller's focus on cancel. Reserve full-page `secondaryDocument` for standalone content. |
| Scroll | Show a proportional right-edge rail only on overflow. Reserve its cell and the narrow-layout safety margin, keep the rail out of the footer and clamp offsets on content or size changes. |

### Sessions and other page-local tools

- A compact **top utility bar** is an explicit exception for controls that act on the current page's panel, layout or search, like the Plugins filter/stepper controls. Keep Sessions' `1 Left`, `3 Right`, `= Layout` and on-demand `/ Search` together at the top. Do not duplicate those controls in the same page footer or copy unrelated global bindings into a settings page body.
- Keep Journal commands in the shared docked footer, including when the list is empty. Show the applicable actions; teach how to add the first item in the empty state, not by moving commands into the list. `w` opens Journal; `j` stays row navigation.
- Use the same search field in its current location for inline refinements such as Tags; visibly name the mode and keep the earlier ordinary query on cancel. Editing must not dispatch printable shortcut keys; changes that write tags still require a separate review.
- The last selected session remains visibly marked while another pane has real keyboard focus. Show a quieter retained marker, not a second active caret. Static inspectors must not steal focus from the list.

### Searchable lists

- Use [`uiListState`](../../bridge/app_ui_list.go) for search focus, query, cursor and navigation. From the list, `/` focuses search. While search has focus, printable keys edit the query, `↑`/`↓` and `PgUp`/`PgDn` move the list cursor without blurring search, and `Enter` returns focus to the list while retaining the filter.
- Apply `Esc` to the current state. Focused search with text clears the query and keeps search focused. Focused empty search returns focus to the list. An active filter in list focus clears and keeps the page open. An unfiltered list in list focus returns to its caller. Clearing the query resets the list cursor to the first result.
- Use `ClickRow` for ordinary list rows. Clicking an unfocused row blurs search, keeps the filter, moves the cursor and preserves the viewport so the row stays at the same Y coordinate. Clicking the focused row activates its action. [Connections › Models](../../bridge/app_model_race.go)

### Window-level Back

- Use [`withWindowControls`](../../bridge/app_header_controls.go) for the top-right `←`. Show Back on views with a return destination when returning is available.
- One click on `←` returns one navigation level, such as from a picker to its form or from a wizard step to the previous step. This applies while a search query, filter or inline editor is active. Reserve layered input handling for `Esc` and restore the caller's selection and focus where the flow tracks them.
- If returning would discard edits, run the flow's unsaved-changes guard before leaving. Keep the draft and current focus if the user cancels. [Archived Sessions, Extensions and Remote examples](../../bridge/app_header_controls_test.go)

## Shared Controls & Golden Exemplars

Reuse these controls before adding page-specific layout or styling. Use icons for navigation or meaningful data. New session and Options use group bands and aligned controls for field hierarchy.

| Shared control | Use | Golden exemplar |
| --- | --- | --- |
| [`uiPage`](../../bridge/app_ui.go) | Page shell, fields, search/edit input, hit targets and docked shortcuts | [Sessions](../../bridge/app_sessions_ui.go) |
| [`uiConfirmModal`](../../bridge/app_ui_modal.go) | Centered confirmation with a dimmed page, two exclusive hit targets and a safe cancel focus | [First-run](../../bridge/app_first_run_ui.go) · [New session](../../bridge/app_new_workbench.go) |
| [`groupBand`](../../bridge/app_ui.go) | Low-contrast section heading with optional count or status | [Accounts](../../bridge/app_accounts_ui.go) |
| [`controlRow`](../../bridge/app_ui.go) | Aligned form fields, fixed stepper or segmented choices, drawer affordance `›`, and dimmed read-only fields. Use the shared `inlineInputRow` for `[…]` text editing. | [Codex Options](../../bridge/app_codex_options_ui.go) · [First-run Mode](../../bridge/app_first_run_ui.go) |
| [`stepperValue` and `renderStepperButtons`](../../bridge/app_ui.go) | Share the centered value slot, separate arrow targets and ASCII fallback. The caller supplies the candidate width and owns the actions. | [Extensions scope bar](../../bridge/app_extensions_ui.go) · [Inline choice bar](../../bridge/app_ui_inline_bar.go) |
| [`choiceRow`](../../bridge/app_ui.go) | Single-choice radio row with a numbered key, optional metadata and wrapping | [First-run Welcome](../../bridge/app_first_run_ui.go) |
| [`uiRowStyle`](../../bridge/app_ui.go) | List and table cursor, selection, hover and disabled states | [Accounts](../../bridge/app_accounts_ui.go) · [First-run Snapshots](../../bridge/app_first_run_ui.go) |
| [`uiListSpec`](../../bridge/app_ui_list.go) | Shared list rows, groups, empty states and viewport | [Profiles](../../bridge/app_profiles.go) |
| [`uiMultiSelect`](../../bridge/app_ui_multiselect.go) | Multi-choice state, checked markers, filtering and optional group count | [Add remote machine](../../bridge/app_remote_ui.go) · [Workspace Event Hooks](../../bridge/app_extensions_hooks_ui.go) |
| [`uiProgressBar`](../../bridge/app_ui_progress.go) | Known progress or a measurable fraction such as quota | [CLI clients](../../bridge/app_cli_ui.go) · [Accounts Details](../../bridge/app_accounts_ui.go) |
| [`uiSpinner`](../../bridge/app_ui_spinner.go) | Prompt loading text for an indeterminate operation, with delayed animation | [First-run snapshot inspection](../../bridge/app_first_run_ui.go) · [Accounts refresh](../../bridge/app_feedback.go) |
| [`resolveUIColumnLayout`](../../bridge/app_ui_columns.go) | Shared split eligibility, pane widths and narrow fallback | [New session](../../bridge/app_new_workbench.go) · [First-run](../../bridge/app_first_run_ui.go) |

## Regression and Completion

1. Inspect the changed page, its closest siblings and all callers of a changed shared control. Verify state transitions with relevant tests and inspect rendered pages for palette, spacing, focus, footer and key regressions.
2. Follow the isolated runtime acceptance guide. Exercise real Herdr/tmux at outer sizes 160×45, 100×30, 80×24 and 60 columns using the actual popup dimensions. Check short and long content, empty and error states, editing, cancel, back and resize as applicable. [Acceptance guide](../../bridge/tests/README.md)
3. Retain sanitized ANSI evidence and inspect it with the repository's Unicode 15 renderer. Label terminal re-renderings, mockups and native pixel screenshots accurately. Real-client behavior requires runtime evidence.
4. Update the flow audit and visual review with implemented, partial, unimplemented and unverified items. Report pending implementation and missing runtime or platform evidence explicitly. Call the UI complete only after reconciling every in-scope item. [Flow audit](../ui-flow-audit.md) · [Visual review](../ui-visual-review.md)
