package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

type mcpPreset string

const (
	mcpPresetChrome   mcpPreset = "chrome-devtools"
	mcpPresetComputer mcpPreset = "cua_repl"
	mcpPresetCustom   mcpPreset = ""
)

func resolveCodexMCPPreset(req mcpAddRequest, env profileClientEnvironment) (mcpAddRequest, error) {
	switch req.Preset {
	case mcpPresetChrome:
		if _, found := hookLookPathInEnv("npx", env.Environment); !found {
			return mcpAddRequest{}, errors.New("Chrome DevTools needs npx on the Codex Profile's PATH. Install Node.js and reopen Harbor.")
		}
		return chromeDevToolsMCP(req.AttachChrome), nil
	case mcpPresetComputer:
		if runtime.GOOS != "darwin" {
			return mcpAddRequest{}, errors.New("The OpenAI Computer Use preset requires a macOS host.")
		}
		userHome, _, _ := resolveExtensionBaseEnv(env.Environment)
		return openAIComputerUseMCP(userHome, env.Home)
	default:
		return mcpAddRequest{}, fmt.Errorf("unknown MCP preset %q", req.Preset)
	}
}

func chromeDevToolsMCP(attach bool) mcpAddRequest {
	args := []string{"-y", "chrome-devtools-mcp@latest"}
	if attach {
		args = append(args, "--autoConnect")
	} else {
		args = append(args, "--headless", "--isolated")
	}
	args = append(args, "--no-usage-statistics", "--no-performance-crux")
	return mcpAddRequest{Name: string(mcpPresetChrome), Command: "npx", Args: args, StartupTimeoutSec: 60}
}

func mcpPresetForItem(item mcpServerItem) mcpPreset {
	if isOpenAIComputerUseMCP(item) {
		return mcpPresetComputer
	}
	if item.Name == string(mcpPresetChrome) && filepath.Base(item.Command) == "npx" && slices.Contains(item.Args, "chrome-devtools-mcp@latest") {
		return mcpPresetChrome
	}
	return mcpPresetCustom
}

const openAIComputerUsePlugin = "unified-computer-use"

func openAIComputerUseMCP(userHome, profileHome string) (mcpAddRequest, error) {
	desktopHome := filepath.Join(userHome, ".codex")
	if filepath.Clean(profileHome) == desktopHome {
		raw, _, err := mcpReadRegularFile(filepath.Join(profileHome, "config.toml"))
		if err != nil {
			return mcpAddRequest{}, err
		}
		var config struct {
			Plugins map[string]struct{ Enabled bool }
		}
		if _, err := toml.Decode(string(raw), &config); err != nil {
			return mcpAddRequest{}, err
		}
		if config.Plugins[openAIComputerUsePlugin+"@openai-bundled"].Enabled {
			return mcpAddRequest{}, errors.New("This Profile already enables the desktop Computer Use plugin. Review it in Plugins.")
		}
	}

	dir := probeCodexCachedPluginDir(desktopHome, "openai-bundled", openAIComputerUsePlugin)
	if dir == "" {
		return mcpAddRequest{}, errors.New("Enable Any App in ChatGPT desktop Settings > Computer Use, then try again.")
	}
	raw, exists, err := mcpReadRegularFile(filepath.Join(dir, ".mcp.json"))
	if err != nil || !exists {
		return mcpAddRequest{}, errors.New("The installed ChatGPT Computer Use configuration could not be read. Update or re-enable Computer Use in ChatGPT.")
	}
	var manifest struct {
		MCPServers map[string]struct {
			Env               map[string]string `json:"env"`
			StartupTimeoutSec uint64            `json:"startup_timeout_sec"`
			EnabledTools      []string          `json:"enabled_tools"`
			OmitToolsFrom     []string          `json:"omit_tools_from"`
			Tools             map[string]struct {
				OutputTokenLimit uint64 `json:"output_token_limit"`
			} `json:"tools"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return mcpAddRequest{}, errors.New("The installed ChatGPT Computer Use configuration has an unsupported format.")
	}
	server := manifest.MCPServers[string(mcpPresetComputer)]
	node := filepath.Clean(server.Env["NODE_REPL_NODE_PATH"])
	binaries := filepath.Dir(node)
	repl := filepath.Join(binaries, "node_repl")
	modules := filepath.Join(binaries, "..", "lib", "node_modules")
	if !filepath.IsAbs(node) || !strings.HasSuffix(node, "/ChatGPT.app/Contents/Resources/cua_node/bin/node") ||
		!isExecutableFile(node) || !isExecutableFile(repl) ||
		filepath.Clean(server.Env["NODE_REPL_NODE_MODULE_DIRS"]) != modules {
		return mcpAddRequest{}, errors.New("The installed ChatGPT app has an unsupported or missing Computer Use runtime. Update ChatGPT and try again.")
	}
	helper := filepath.Join(desktopHome, "computer-use", "Codex Computer Use.app")
	if info, err := os.Stat(helper); err != nil || !info.IsDir() {
		return mcpAddRequest{}, errors.New("Enable Any App in ChatGPT desktop Settings > Computer Use to install its macOS helper.")
	}

	// Reuse the installed tool's instructions and runtime settings. Bind the
	// child to the selected Profile and expose only the computer surface.
	childEnv := map[string]string{
		"CODEX_HOME":                   profileHome,
		"CUA_REPL_ENABLED_SURFACES":    "computer",
		"NODE_REPL_NODE_PATH":          node,
		"NODE_REPL_NODE_MODULE_DIRS":   modules,
		"NODE_REPL_TRUSTED_CODE_PATHS": strings.Join([]string{profileHome, modules}, string(os.PathListSeparator)),
		"SKY_CUA_SERVICE_PATH":         helper,
	}
	for _, key := range []string{
		"BROWSER_USE_CODEX_APP_BUILD_FLAVOR", "BROWSER_USE_CODEX_APP_VERSION", "BROWSER_USE_TINYSKY_ENABLED",
		"CODEX_CLI_PATH", "NODE_REPL_INSTRUCTIONS_USE_CASE_COMPUTER_USE", "NODE_REPL_JS_BANNER",
		"NODE_REPL_JS_COMPLETION_SUMMARY", "NODE_REPL_NATIVE_PIPE_CONNECT_TIMEOUT_MS",
		"NODE_REPL_TOOL_OVERRIDES", "NODE_REPL_TRUSTED_SERVICES", "NODE_REPL_UNTRUSTED_ENV_ALLOWLIST",
	} {
		if v, ok := server.Env[key]; ok {
			childEnv[key] = v
		}
	}
	return mcpAddRequest{
		Name: string(mcpPresetComputer), Command: repl, Env: childEnv,
		StartupTimeoutSec: server.StartupTimeoutSec, EnabledTools: server.EnabledTools,
		OmitToolsFrom: server.OmitToolsFrom, JSOutputTokenLimit: server.Tools["js"].OutputTokenLimit,
	}, nil
}

func isOpenAIComputerUseMCP(item mcpServerItem) bool {
	return item.Name == string(mcpPresetComputer) && item.Client == "codex" &&
		strings.HasSuffix(item.Command, "/ChatGPT.app/Contents/Resources/cua_node/bin/node_repl")
}
