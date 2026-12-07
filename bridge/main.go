package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/JesseZen/agent-harbor/bridge/ociplugin"
)

var version = "dev-development-candidate"

func main() { os.Exit(main1(os.Args[1:])) }

func main1(args []string) int {
	normalizeHerdrBinPath()
	if len(args) > 0 && args[0] == "_backup-plugin-oci" {
		return ociplugin.RunCLI(args[1:], os.Stdin, os.Stdout, os.Stderr)
	}
	if len(args) == 1 && args[0] == "_stop-and-remove" {
		var approval sessionApproval
		if err := json.NewDecoder(os.Stdin).Decode(&approval); err != nil {
			fmt.Fprintln(os.Stderr, "invalid stop and remove request")
			return 1
		}
		if err := (harborService{}).finishStopAndRemove(approval); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	if len(args) == 1 && args[0] == "_reconfigure-session" {
		var req sessionReconfigureRequest
		if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
			fmt.Fprintln(os.Stderr, "invalid reconfigure request")
			return 1
		}
		res, err := (harborService{}).finishReconfigureSession(req)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := json.NewEncoder(os.Stdout).Encode(res); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	if err := run(args); err != nil {
		var remoteExit remoteExitError
		if errors.As(err, &remoteExit) {
			return remoteExit.code
		}
		fmt.Fprintf(os.Stderr, "\nError\n  %v\n\nRecovery\n  %s\n\n", err, errorRecoveryHint(err))
		return 1
	}
	return 0
}

type recoveryHintError interface {
	error
	RecoveryHint() string
}

const defaultRecoveryHint = "Check the session details and try again."

func errorRecoveryHint(err error) string {
	var hinted recoveryHintError
	if errors.As(err, &hinted) {
		return hinted.RecoveryHint()
	}
	return defaultRecoveryHint
}

func run(args []string) error {
	if len(args) == 0 {
		return openHerdr()
	}
	if isMachineFlag(args[0]) {
		return remoteCLI(args)
	}
	switch args[0] {
	case "update", "uninstall":
		return distributionCommand(args)
	case "profiles":
		return profileCommand(args[1:])
	case "cli":
		return cliCommand(args[1:])
	case "remote":
		return remoteCommand(args[1:])
	case "_remote-herdr":
		return remoteHerdr(args[1:])
	case "version", "--version":
		return harborVersionCommand(args[1:])
	case "skill", "--skill":
		return runSkillCommand(args[1:])
	case "ext", "extensions":
		return runExtensionsCommand(args[1:])
	case "_herdr-config-check":
		if len(args) != 3 {
			return errors.New("invalid managed Herdr context check")
		}
		if err := ensureHome(args[1]); err != nil {
			return err
		}
		config, err := managedConfigContext(args[1])
		if err != nil {
			return err
		}
		if config != args[2] {
			return errors.New("managed Herdr config context changed; reopen workspace")
		}
		return nil
	case "_focus":
		return focusAfterPopup(args[1:])
	case "_picker", "_app":
		return runHarborApp(false)
	case "_new":
		return runHarborApp(true)
	case "settings", "_settings":
		if len(args) != 1 {
			return errors.New("usage: settings")
		}
		return runSettingsApp()
	case "settings-recover":
		if len(args) != 1 {
			return errors.New("usage: settings-recover")
		}
		return recoverShortcuts()
	case "_status":
		fmt.Println(harborStatus())
		return nil
	case "_magpie":
		return runMagpieApp()
	case "_pane":
		return interactiveResult(herdrPane())
	case "open":
		if len(args) != 1 {
			return errors.New("usage: open")
		}
		return openHerdr()
	case "stop":
		if len(args) != 1 {
			return errors.New("usage: stop")
		}
		return stopHerdr()
	case "_refresh-session-names":
		if len(args) != 1 {
			return errors.New("usage: _refresh-session-names")
		}
		return refreshAutomaticSessionNames()
	case "_sidebar-observer":
		return runSidebarObserverCommand(args[1:])
	case "_agy-statusline":
		return agyStatusLineCommand(args[1:])
	case "_codex-statusline":
		return codexStatusLineCommand(args[1:])
	case "_context-notice":
		return contextNoticeCommand(args[1:])
	case "_race-web":
		return runRaceWebDaemon(args[1:])
	case "_backup-daemon":
		return runBackupDaemonWorker(args[1:])
	case "_backup-replace-worker":
		return runBackupReplaceWorker(args[1:])
	case "workspace":
		return workspaceCommand(args[1:], os.Stdout)
	case "_workspace-service":
		return runWorkspaceService(args[1:])
	case "_fresh-restore-worker":
		return runFreshRestoreWorker(args[1:])
	case "backup":
		return backupCommand(args[1:])
	case "restore":
		return restoreCommand(args[1:])
	case "race":
		return raceCommand(args[1:])
	case "magpie":
		return magpieCommand(args[1:])
	case "models":
		return showModels(args[1:])
	case "delete-history":
		return errors.New(historyRemovalExplanation)
	case "rename", "remove":
		return recordCommand(args)
	case "create", "new":
		return newSessionCommand(args[0], args[1:])
	case "sessions":
		return sessionsCommand(args[1:])
	case "show":
		return showCommand(args[1:])
	case "accounts":
		return accountsCommand(args[1:])
	case "context":
		return contextCommand(args[1:])
	case "reassociate":
		return reassociateCommand(args[1:])
	case "bind":
		if len(args) != 3 {
			return errors.New("usage: bind SESSION_ID CODEX_SESSION_ID; first verify the Codex ID and working directory")
		}
		if err := appService.Bind(args[1], args[2]); err != nil {
			return err
		}
		fmt.Println("Codex session ID recorded. Verify the working directory before recovery.")
		return nil
	case "resume":
		return resumeCommand(args[1:])
	case "edit":
		return editSessionCommand(args[1:])
	case "stop-session":
		return stopSessionCommand(args[1:])
	case "focus":
		if len(args) != 2 {
			return errors.New("usage: focus SESSION_ID")
		}
		return appService.Focus(args[1])
	case "route":
		if len(args) != 2 {
			return errors.New("usage: route SESSION_ID")
		}
		route, err := appService.ObservedRoute(args[1])
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(route)
	case "verify":
		return verifyCommand(args[1:])
	case "start":
		if len(args) != 2 {
			return errors.New("usage: start SESSION_ID")
		}
		view, err := appService.Get(args[1])
		s := view.session
		if err != nil {
			return err
		}
		if s.Started {
			return errors.New("session was already started; use explicit recovery")
		}
		return appService.Start(sessionApproval{Session: s, Observation: &view.Runtime, Confirmed: true})
	case "help", "--help", "-h":
		fmt.Println("  update [--skip-backup] | uninstall  manage a script installation (ah is an alias)")
		fmt.Println("  version [--check]  show the installed version and optionally check online notices")
		fmt.Println("  --machine <NAME_OR_ID> COMMAND  run a supported CLI command on one saved remote machine")
		fmt.Println("agent-harbor-bridge: open, stop, settings, settings-recover, create, start, sessions, show, context, edit, bind, verify, reassociate, resume, stop-session, rename, remove, focus, route, new, models, race, magpie, profiles, accounts, cli, backup, restore, ext, skill")
		fmt.Println("  sessions [--running] [--health ...] [--client ...] [--dir ...] [--parent ...] [--query TEXT] [--limit N] [--all] [--json [--full]]")
		fmt.Println("  show [--json] SESSION_ID  inspect one session's live, saved, and conflict identity")
		fmt.Println("  accounts list|switch|remove  inspect or manage scoped Codex Profile accounts")
		fmt.Println("  accounts import-agy   import and activate one native Antigravity account")
		fmt.Println("  context [--json] [SESSION_ID]  inspect context usage and compaction headroom")
		fmt.Println("  backup init|status|config|now|snapshots|prune|daemon  encrypted workspace snapshots")
		fmt.Println("  restore [--snapshot ID] [--dry-run] [--yes]  rollback or rebind from a snapshot")
		fmt.Println("  workspace restore-status|backup-status [OPERATION_ID]  inspect a workspace task")
		fmt.Println("  magpie status|bind|start|stop|manage|web|use  verified Magpie instances")
		fmt.Println("  race [status|stop] [--target ID | --instance ID] [--model ID] [--port N] [--no-open]")
		fmt.Println("  profiles list|new|existing|select|rename|default|review  client environments")
		fmt.Println("  cli status|probe|check|install|update|set-path|clear-path  manage AI CLI clients")
		fmt.Println("  ext status|list <skills|hooks|mcp|plugins> [--env ...] [--json]  inspect Extensions")
		fmt.Println("  skill [sync [--dir PATH] [--project PATH] [--json]]  print or sync the Agent Harbor skill")
		fmt.Println(`
First use:
  Install Codex on PATH, then run agent-harbor with no arguments.
  Dependency checks open the workspace directly when ready.
  Choose native configuration or Magpie separately for each new session.
  In Connections, start a managed Magpie or bind an external gateway when needed.
  Managed Magpie has its own configuration and keeps running until stopped.
  External processes remain under your control.

Inside the workspace (default shortcuts):
  Ctrl+B a opens Harbor; p manages Profiles; n creates a named session.
  New sessions capture the selected Profile; existing sessions keep their own.
  Ctrl+B , opens Harbor settings (also agent-harbor settings).
  Ctrl+B s opens Herdr settings. Harbor Settings configures the prefix and shortcuts.
  Ctrl+B m opens Magpie management for the current pane's connection.
  Ctrl+B ? lists workspace shortcuts; ? inside Harbor shows screen help.
  Enter focuses a running session or reviews recovery with explicit confirmation.
  s stops a session. x reviews record removal and offers Stop and remove for a running session.
  Manage conversation history with the client’s own tools.
  Details distinguish selected connection from observed main/auxiliary routes.
  Magpie may send conversation snippets to other providers for auxiliary tasks.

Recovery:
  Reopen agent-harbor after a restart, select a session and review Resume.
  Harbor retains the conversation UUID and connection; uncertainty is refused
  with a recovery message. c reviews an old restored shell before closing it.
  Native sessions share settings/login only within their bound Profile.
  Old unbound records require review of their original existing environment.`)
		return nil
	default:
		return usage()
	}
}

func usage() error {
	return errors.New("usage: agent-harbor-bridge {open|stop|settings|settings-recover|create|start|sessions|show|context|edit|bind|verify|reassociate|resume|stop-session|rename|remove|focus|route|new|models|race|magpie|profiles|accounts|cli|backup|restore|workspace|remote|ext|skill}")
}

func checkDirectory(path string) (string, error) {
	if path == "" {
		return "", errors.New("a working directory is required")
	}
	if !utf8.ValidString(path) {
		return "", errors.New("working directory must be valid UTF-8")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("working directory is unavailable: %w", err)
	}
	if !utf8.ValidString(abs) {
		return "", errors.New("resolved working directory must be valid UTF-8")
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("working directory is unavailable: %w", err)
	}
	if !info.IsDir() {
		return "", errors.New("working directory is not a directory")
	}
	return abs, nil
}
