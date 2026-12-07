package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func distributionCommand(args []string) error {
	usage := errors.New("usage: update [--skip-backup] | uninstall")
	if len(args) == 0 {
		return usage
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(executable)))
	marker, err := os.ReadFile(filepath.Join(root, ".agent-harbor-distribution"))
	if err != nil || string(marker) != "agent-harbor-distribution-v1\n" {
		return errors.New("this command requires an installation managed by the official Agent Harbor script")
	}
	command := []string{filepath.Join(root, "manage.sh"), args[0]}
	skipBackup := false
	switch args[0] {
	case "update":
		for args = args[1:]; len(args) > 0; args = args[1:] {
			switch args[0] {
			case "--skip-backup":
				if skipBackup {
					return usage
				}
				skipBackup = true
			case "--version":
				return errors.New("version selection is unavailable; ah update uses the current verified release")
			default:
				return usage
			}
		}
	case "uninstall":
		if len(args) != 1 {
			return usage
		}
	default:
		return usage
	}
	command = append(command, "--prefix", root)
	cmd := exec.Command("sh", command...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if command[1] == "update" && !skipBackup {
		if err := maybeRunPreUpdateBackup(); err != nil {
			return fmt.Errorf("update blocked by pre-update backup: %w; fix the backup or retry with --skip-backup", err)
		}
	}
	return cmd.Run()
}

// Resolve command links so bundled dependencies and popup entry points stay in
// the versioned package, including on macOS where os.Executable can retain a link.
func resolvedExecutable() (string, error) {
	if development := os.Getenv("AGENT_HARBOR_DEV_IDENTITY_EXECUTABLE"); development != "" {
		return filepath.EvalSymlinks(development)
	}
	return runningExecutable()
}

func runningExecutable() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(executable)
}
