package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const agyImportUsage = `usage: accounts import-agy --file FILE [--oauth-client FILE] [--email EMAIL] --yes [--json]
       accounts import-agy --prompt

Import and activate one Antigravity account in the current system user's shared login.
Close Antigravity clients before import. Open a new Native agy session afterward.
  --file FILE          JSON array containing email and refresh_token
  --oauth-client FILE  override the OAuth client read from the installed agy
  --email EMAIL        select an account when the file has more than one entry
  --yes                authorize replacing the shared native Antigravity login
  --json               print the result as JSON`

func runAGYImportCommand(args []string, stdout io.Writer, activate func(context.Context, agyOAuthClient, agyImportAccount) error) error {
	flags := flag.NewFlagSet("import-agy", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	accountPath := flags.String("file", "", "")
	clientPath := flags.String("oauth-client", "", "")
	email := flags.String("email", "", "")
	yes := flags.Bool("yes", false, "")
	jsonOutput := flags.Bool("json", false, "")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, agyImportUsage)
			return nil
		}
		return errors.New(agyImportUsage)
	}
	if flags.NArg() != 0 || *accountPath == "" {
		return errors.New(agyImportUsage)
	}
	if !*yes {
		return errors.New("import replaces the shared Antigravity login; close Antigravity clients and pass --yes to proceed")
	}
	account, err := readAGYImportAccount(*accountPath, strings.TrimSpace(*email))
	if err != nil {
		return err
	}
	var oauth agyOAuthClient
	if *clientPath != "" {
		oauth, err = readAGYImportOAuthClient(*clientPath)
		if err != nil {
			return err
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx, timeout := context.WithTimeout(ctx, time.Minute)
	defer timeout()
	if err := activate(ctx, oauth, account); err != nil {
		return err
	}
	if *jsonOutput {
		return json.NewEncoder(stdout).Encode(struct {
			Email string `json:"email"`
			State string `json:"state"`
		}{Email: account.Email, State: "credentials_applied"})
	}
	_, err = fmt.Fprintf(stdout, "Antigravity credentials applied for %s. Open a new Native agy session.\n", account.Email)
	return err
}

func promptAGYImport(in io.Reader, out io.Writer) ([]string, error) {
	input := bufio.NewScanner(in)
	ask := func(label string) string {
		fmt.Fprint(out, label)
		if input.Scan() {
			return strings.TrimSpace(input.Text())
		}
		return ""
	}
	fmt.Fprintln(out, "Import Antigravity account. Press Enter at a file prompt to cancel.")
	accountPath := ask("Account JSON path: ")
	if accountPath == "" {
		return nil, errors.New("Antigravity import canceled")
	}
	var accounts []agyImportAccount
	if err := readAGYImportJSON(accountPath, "Antigravity account file", &accounts); err != nil {
		return nil, err
	}
	var email string
	if len(accounts) > 1 {
		email = ask("Account email: ")
		if email == "" {
			return nil, errors.New("Antigravity import canceled")
		}
	}
	account, err := selectAGYImportAccount(accounts, email)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(out, "This replaces the shared Antigravity login with %s. Close existing Antigravity clients first.\n", account.Email)
	if !strings.EqualFold(ask("Apply this login? [y/N] "), "y") {
		return nil, errors.New("Antigravity import canceled")
	}
	return []string{"--file", accountPath, "--email", account.Email, "--yes"}, nil
}

func activateAGYImport(ctx context.Context, oauth agyOAuthClient, account agyImportAccount) error {
	program, err := nativeAGYPath()
	if err != nil {
		return err
	}
	if oauth.ID == "" {
		oauth, err = readAGYNativeOAuthClient(program)
		if err != nil {
			return err
		}
	}
	h := harborService{}
	profile, err := h.ensureAGYProfile()
	if err != nil {
		return err
	}
	binding, err := bindingOf(profile, agyClient)
	if err != nil {
		return err
	}
	release, err := acquireProfileClient(ctx, binding)
	if err != nil {
		return err
	}
	defer release()
	environment, err := h.ResolveProfileClient(profileClientRequest{Binding: binding})
	if err != nil {
		return err
	}
	home := environmentValue(environment.Environment, "HOME")
	cwd, err := checkDirectory(home)
	if err != nil {
		return err
	}
	if err := checkAGYDirectConnection(cwd, environment.Environment); err != nil {
		return err
	}
	if err := checkAGYImportSessions(); err != nil {
		return err
	}
	geminiDir := filepath.Join(home, ".gemini")
	if err := ensureAGYCredentialDirectory(geminiDir); err != nil {
		return err
	}
	// Imports in different Harbor workspaces still target the same login.
	lock, err := openRestoreLock(filepath.Join(geminiDir, ".agent-harbor-import.lock"), true)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := waitProfileFlock(ctx, lock, syscall.LOCK_EX); err != nil {
		return err
	}
	client := newAGYImportHTTPClient()
	defer client.CloseIdleConnections()
	return applyAGYImport(ctx, client, oauth, account, geminiDir, func(ctx context.Context, payload []byte) error {
		return writeAGYSystemCredential(ctx, environment.Environment, payload)
	})
}

func checkAGYImportSessions() error {
	return withSessions(func(sessions []session) ([]session, error) {
		for _, s := range sessions {
			if s.CLI == agyClient && (sessionLaunchPending(s) || processGroupActive(s.ProcessGroup)) {
				return nil, errors.New("close running or starting Harbor Antigravity sessions before importing a shared login")
			}
		}
		return nil, nil
	})
}

func applyAGYImport(ctx context.Context, client *http.Client, oauth agyOAuthClient, account agyImportAccount, geminiDir string, writeSystem func(context.Context, []byte) error) error {
	credential, err := exchangeAGYImportCredential(ctx, client, oauth, account)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(credential)
	if err != nil {
		return errors.New("could not encode the native Antigravity credential")
	}
	cliDirectory := filepath.Join(geminiDir, "antigravity-cli")
	if err := ensureAGYCredentialDirectory(cliDirectory); err != nil {
		return err
	}
	paths := []string{
		filepath.Join(geminiDir, "jetski-standalone-oauth-token"),
		filepath.Join(cliDirectory, "antigravity-oauth-token"),
	}
	// Prepare both files before changing the system credential. No previous
	// credential needs to be read or copied.
	temps := make([]string, 0, len(paths))
	for _, path := range paths {
		temp, err := stageAGYCredential(path, payload)
		if err != nil {
			return err
		}
		defer os.Remove(temp)
		temps = append(temps, temp)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := writeSystem(ctx, payload); err != nil {
		return err
	}
	var publishErr error
	for index, path := range paths {
		if err := os.Rename(temps[index], path); err != nil {
			publishErr = errors.Join(publishErr, fmt.Errorf("could not update %s", filepath.Base(path)))
			continue
		}
		if err := syncAGYCredentialDirectory(filepath.Dir(path)); err != nil {
			publishErr = errors.Join(publishErr, fmt.Errorf("could not confirm %s was saved to disk", filepath.Base(path)))
		}
	}
	if publishErr != nil {
		return fmt.Errorf("system credential was updated but fallback synchronization failed; check the shared login, then re-import with a valid grant or restore it in agy: %w", publishErr)
	}
	return nil
}

func ensureAGYCredentialDirectory(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return fmt.Errorf("could not prepare Antigravity directory %s", filepath.Base(path))
	}
	f, stat, info, err := openVerifiedDirectory(path, false)
	if err != nil {
		return fmt.Errorf("Antigravity directory %s must be a real directory", filepath.Base(path))
	}
	defer f.Close()
	if stat.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0022 != 0 {
		return fmt.Errorf("Antigravity directory %s must be owned and writable only by the current user", filepath.Base(path))
	}
	return nil
}

func stageAGYCredential(path string, payload []byte) (string, error) {
	info, err := os.Lstat(path)
	if !os.IsNotExist(err) {
		if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
			return "", fmt.Errorf("Antigravity credential %s must be a regular file owned by the current user", filepath.Base(path))
		}
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".harbor-agy-credential-*")
	if err != nil {
		return "", fmt.Errorf("could not stage Antigravity credential %s", filepath.Base(path))
	}
	if _, err = f.Write(payload); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("could not stage Antigravity credential %s", filepath.Base(path))
	}
	return f.Name(), nil
}

func syncAGYCredentialDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
