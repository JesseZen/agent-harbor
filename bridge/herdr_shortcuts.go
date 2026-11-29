package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// herdrKeyUnbound marks an explicitly unbound Herdr built-in shortcut whose
// upstream default is non-empty (serialized in herdr.toml as `key = []`).
const herdrKeyUnbound = "none"

// herdrKeyOverrides stores optional per-action overrides for common Herdr
// built-in keybindings. Empty string inherits Herdr's built-in default;
// "none" explicitly unbinds it; otherwise it is a space-separated binding list.
// Keep this struct comparable (only string fields) so shortcutPreferences
// remains comparable with == and safe to copy by value.
type herdrKeyOverrides struct {
	ToggleSidebar     string `json:"toggle_sidebar,omitempty"`
	Goto              string `json:"goto,omitempty"`
	WorkspacePicker   string `json:"workspace_picker,omitempty"`
	PreviousWorkspace string `json:"previous_workspace,omitempty"`
	NextWorkspace     string `json:"next_workspace,omitempty"`
	PreviousAgent     string `json:"previous_agent,omitempty"`
	NextAgent         string `json:"next_agent,omitempty"`
	LastPane          string `json:"last_pane,omitempty"`
	NewTab            string `json:"new_tab,omitempty"`
	PreviousTab       string `json:"previous_tab,omitempty"`
	NextTab           string `json:"next_tab,omitempty"`
	SplitVertical     string `json:"split_vertical,omitempty"`
	SplitHorizontal   string `json:"split_horizontal,omitempty"`
	Zoom              string `json:"zoom,omitempty"`
	ClosePane         string `json:"close_pane,omitempty"`
	CopyMode          string `json:"copy_mode,omitempty"`
	Detach            string `json:"detach,omitempty"`
	Help              string `json:"help,omitempty"`
}

type herdrKeySpec struct {
	Key         string
	Group       string
	Label       string
	Default     string
	Description string
	Get         func(herdrKeyOverrides) string
	Set         func(*herdrKeyOverrides, string)
}

var herdrKeySpecs = []herdrKeySpec{
	{
		Key: "toggle_sidebar", Group: "Navigation", Label: "Toggle sidebar", Default: "prefix+b",
		Description: "Collapse or expand Herdr's left sidebar.",
		Get:         func(h herdrKeyOverrides) string { return h.ToggleSidebar },
		Set:         func(h *herdrKeyOverrides, v string) { h.ToggleSidebar = v },
	},
	{
		Key: "goto", Group: "Navigation", Label: "Session navigator", Default: "prefix+g",
		Description: "Open Herdr's quick session and agent navigator.",
		Get:         func(h herdrKeyOverrides) string { return h.Goto },
		Set:         func(h *herdrKeyOverrides, v string) { h.Goto = v },
	},
	{
		Key: "workspace_picker", Group: "Navigation", Label: "Workspace nav", Default: "prefix+w",
		Description: "Enter Herdr's workspace navigation mode.",
		Get:         func(h herdrKeyOverrides) string { return h.WorkspacePicker },
		Set:         func(h *herdrKeyOverrides, v string) { h.WorkspacePicker = v },
	},
	{
		Key: "previous_workspace", Group: "Navigation", Label: "Previous workspace", Default: "",
		Description: "Switch directly to the previous workspace.",
		Get:         func(h herdrKeyOverrides) string { return h.PreviousWorkspace },
		Set:         func(h *herdrKeyOverrides, v string) { h.PreviousWorkspace = v },
	},
	{
		Key: "next_workspace", Group: "Navigation", Label: "Next workspace", Default: "",
		Description: "Switch directly to the next workspace.",
		Get:         func(h herdrKeyOverrides) string { return h.NextWorkspace },
		Set:         func(h *herdrKeyOverrides, v string) { h.NextWorkspace = v },
	},
	{
		Key: "previous_agent", Group: "Navigation", Label: "Previous agent", Default: "",
		Description: "Focus the previous agent listed in the sidebar.",
		Get:         func(h herdrKeyOverrides) string { return h.PreviousAgent },
		Set:         func(h *herdrKeyOverrides, v string) { h.PreviousAgent = v },
	},
	{
		Key: "next_agent", Group: "Navigation", Label: "Next agent", Default: "",
		Description: "Focus the next agent listed in the sidebar.",
		Get:         func(h herdrKeyOverrides) string { return h.NextAgent },
		Set:         func(h *herdrKeyOverrides, v string) { h.NextAgent = v },
	},
	{
		Key: "last_pane", Group: "Navigation", Label: "Last pane", Default: "",
		Description: "Jump back to the previously focused pane across workspaces.",
		Get:         func(h herdrKeyOverrides) string { return h.LastPane },
		Set:         func(h *herdrKeyOverrides, v string) { h.LastPane = v },
	},
	{
		Key: "new_tab", Group: "Tabs & Panes", Label: "New tab", Default: "prefix+c",
		Description: "Open a new shell tab in the active workspace.",
		Get:         func(h herdrKeyOverrides) string { return h.NewTab },
		Set:         func(h *herdrKeyOverrides, v string) { h.NewTab = v },
	},
	{
		Key: "previous_tab", Group: "Tabs & Panes", Label: "Previous tab", Default: "prefix+p",
		Description: "Switch to the previous tab in the active workspace.",
		Get:         func(h herdrKeyOverrides) string { return h.PreviousTab },
		Set:         func(h *herdrKeyOverrides, v string) { h.PreviousTab = v },
	},
	{
		Key: "next_tab", Group: "Tabs & Panes", Label: "Next tab", Default: "prefix+n",
		Description: "Switch to the next tab in the active workspace.",
		Get:         func(h herdrKeyOverrides) string { return h.NextTab },
		Set:         func(h *herdrKeyOverrides, v string) { h.NextTab = v },
	},
	{
		Key: "split_vertical", Group: "Tabs & Panes", Label: "Split right", Default: "prefix+v",
		Description: "Split the focused pane side by side.",
		Get:         func(h herdrKeyOverrides) string { return h.SplitVertical },
		Set:         func(h *herdrKeyOverrides, v string) { h.SplitVertical = v },
	},
	{
		Key: "split_horizontal", Group: "Tabs & Panes", Label: "Split down", Default: "prefix+minus",
		Description: "Split the focused pane top and bottom.",
		Get:         func(h herdrKeyOverrides) string { return h.SplitHorizontal },
		Set:         func(h *herdrKeyOverrides, v string) { h.SplitHorizontal = v },
	},
	{
		Key: "zoom", Group: "Tabs & Panes", Label: "Zoom pane", Default: "prefix+z",
		Description: "Toggle zoom on the focused pane.",
		Get:         func(h herdrKeyOverrides) string { return h.Zoom },
		Set:         func(h *herdrKeyOverrides, v string) { h.Zoom = v },
	},
	{
		Key: "close_pane", Group: "Tabs & Panes", Label: "Close pane", Default: "prefix+x",
		Description: "Close the focused pane.",
		Get:         func(h herdrKeyOverrides) string { return h.ClosePane },
		Set:         func(h *herdrKeyOverrides, v string) { h.ClosePane = v },
	},
	{
		Key: "copy_mode", Group: "Tabs & Panes", Label: "Copy mode", Default: "prefix+[",
		Description: "Enter Herdr keyboard scrollback and copy mode.",
		Get:         func(h herdrKeyOverrides) string { return h.CopyMode },
		Set:         func(h *herdrKeyOverrides, v string) { h.CopyMode = v },
	},
	{
		Key: "detach", Group: "Global", Label: "Detach client", Default: "prefix+q",
		Description: "Detach from the Herdr server while leaving sessions running.",
		Get:         func(h herdrKeyOverrides) string { return h.Detach },
		Set:         func(h *herdrKeyOverrides, v string) { h.Detach = v },
	},
	{
		Key: "help", Group: "Global", Label: "Herdr keybinds", Default: "prefix+?",
		Description: "Open Herdr's built-in keybinding reference overlay.",
		Get:         func(h herdrKeyOverrides) string { return h.Help },
		Set:         func(h *herdrKeyOverrides, v string) { h.Help = v },
	},
}

var (
	herdrPrefixBindingSyntax = regexp.MustCompile(`^prefix\+((shift\+)?[a-z]|minus|(shift\+)?tab|[,.;/\[\]\?])$`)
	herdrDirectBindingSyntax = regexp.MustCompile(`^((ctrl\+(alt\+)?|alt\+)(shift\+)?[a-z]|f([1-9]|1[0-2]))$`)
)

// Static Herdr built-in prefix bindings not exposed in herdrKeySpecs.
var herdrStaticReservedPrefix = map[string]bool{
	"prefix+e":         true, // edit_scrollback
	"prefix+h":         true, // focus_pane_left
	"prefix+j":         true, // focus_pane_down
	"prefix+k":         true, // focus_pane_up
	"prefix+l":         true, // focus_pane_right
	"prefix+o":         true, // open_notification_target
	"prefix+r":         true, // resize_mode
	"prefix+s":         true, // Herdr settings
	"prefix+tab":       true, // cycle_pane_next
	"prefix+shift+tab": true, // cycle_pane_previous
	"prefix+shift+h":   true, // swap_pane_left
	"prefix+shift+j":   true, // swap_pane_down
	"prefix+shift+k":   true, // swap_pane_up
	"prefix+shift+l":   true, // swap_pane_right
	"prefix+shift+n":   true, // new_workspace
	"prefix+shift+g":   true, // new_worktree
	"prefix+shift+w":   true, // rename_workspace
	"prefix+shift+d":   true, // close_workspace
	"prefix+shift+t":   true, // rename_tab
	"prefix+shift+x":   true, // close_tab
	"prefix+shift+p":   true, // rename_pane
	"prefix+shift+r":   true, // reload_config
}

func (p shortcutPreferences) herdrBindings(index int) []string {
	if index < 0 || index >= len(herdrKeySpecs) {
		return nil
	}
	spec := herdrKeySpecs[index]
	raw := strings.TrimSpace(spec.Get(p.HerdrKeys))
	if raw == "" {
		return strings.Fields(spec.Default)
	}
	if raw == herdrKeyUnbound {
		return nil
	}
	return strings.Fields(raw)
}

func (p *shortcutPreferences) setHerdrBindings(index int, bindings []string) {
	if index < 0 || index >= len(herdrKeySpecs) {
		return
	}
	spec := herdrKeySpecs[index]
	cleaned := make([]string, 0, len(bindings))
	for _, b := range bindings {
		b = strings.ToLower(strings.TrimSpace(b))
		if b != "" {
			cleaned = append(cleaned, b)
		}
	}
	defaults := strings.Fields(spec.Default)
	if slices.Equal(cleaned, defaults) {
		spec.Set(&p.HerdrKeys, "")
		return
	}
	if len(cleaned) == 0 {
		if spec.Default == "" {
			spec.Set(&p.HerdrKeys, "")
		} else {
			spec.Set(&p.HerdrKeys, herdrKeyUnbound)
		}
		return
	}
	spec.Set(&p.HerdrKeys, strings.Join(cleaned, " "))
}

func (p shortcutPreferences) herdrOverrideCount() int {
	n := 0
	for _, spec := range herdrKeySpecs {
		if strings.TrimSpace(spec.Get(p.HerdrKeys)) != "" {
			n++
		}
	}
	return n
}

func (p shortcutPreferences) herdrKeyModified(other shortcutPreferences, index int) bool {
	if index < 0 || index >= len(herdrKeySpecs) {
		return false
	}
	return !slices.Equal(p.herdrBindings(index), other.herdrBindings(index))
}

func (p shortcutPreferences) herdrModifiedCount(other shortcutPreferences) int {
	n := 0
	for i := range herdrKeySpecs {
		if p.herdrKeyModified(other, i) {
			n++
		}
	}
	return n
}

func validateHerdrKeyBinding(spec herdrKeySpec, key string) error {
	if !herdrPrefixBindingSyntax.MatchString(key) && !herdrDirectBindingSyntax.MatchString(key) {
		return fmt.Errorf("%s has an unsupported shortcut: %s", spec.Label, key)
	}
	if key == "ctrl+v" || herdrStaticReservedPrefix[key] {
		return fmt.Errorf("%s is reserved by Herdr", key)
	}
	return nil
}

func (p shortcutPreferences) herdrKeysConfigLines() []string {
	var lines []string
	if !slices.Equal(p.prefixes(), defaultShortcuts().prefixes()) {
		lines = append(lines, "prefix = "+herdrShortcutValue(p.prefixes()))
	}
	for _, spec := range herdrKeySpecs {
		raw := strings.TrimSpace(spec.Get(p.HerdrKeys))
		if raw == "" {
			continue
		}
		if raw == herdrKeyUnbound {
			lines = append(lines, spec.Key+" = []")
			continue
		}
		keys := strings.Fields(raw)
		if len(keys) == 0 {
			continue
		}
		lines = append(lines, spec.Key+" = "+herdrShortcutValue(keys))
	}
	return lines
}
