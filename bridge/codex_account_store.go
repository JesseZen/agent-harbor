package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/BurntSushi/toml"
)

const codexAccountFileLimit = 1 << 20
const codexBackendKey = "cli_auth_credentials_store"

func checkCodexBackend(source string, value any) error {
	if value == nil || value == "file" {
		return nil
	}
	if name, ok := value.(string); ok {
		return fmt.Errorf("%s sets %s=%q; account management requires file", source, codexBackendKey, name)
	}
	return fmt.Errorf("%s sets a non-string %s; account management requires file", source, codexBackendKey)
}

func checkCodexBackendTOML(source string, data []byte, projectMarkers *[]string) error {
	var config map[string]any
	if _, err := toml.Decode(string(data), &config); err != nil {
		return fmt.Errorf("%s: invalid Codex TOML", source)
	}
	if err := checkCodexBackend(source, config[codexBackendKey]); err != nil {
		return err
	}
	if config["config_server"] != nil || config["gateway"] != nil {
		return fmt.Errorf("%s configures a managed server or gateway whose policy cannot be verified offline", source)
	}
	if profile, present := config["profile"]; present && profile != "" {
		return fmt.Errorf("%s selects a Codex configuration profile whose credential backend cannot be verified offline", source)
	}
	if markers, present := config["project_root_markers"]; projectMarkers != nil && present {
		list, ok := markers.([]any)
		if !ok {
			return fmt.Errorf("%s specifies invalid project_root_markers", source)
		}
		names := make([]string, 0, len(list))
		for _, item := range list {
			name, ok := item.(string)
			if !ok || !filepath.IsLocal(name) || slices.Contains(strings.Split(name, "/"), "..") {
				return fmt.Errorf("%s specifies a project_root_markers entry that cannot be verified offline", source)
			}
			names = append(names, name)
		}
		*projectMarkers = names
	}
	return nil
}

func requireCodexFileBackend(ctx context.Context, env profileClientEnvironment, action, projectDir string) error {
	if err := checkCodexFileBackend(ctx, env, projectDir); err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

func checkCodexBackendFile(path string, projectMarkers *[]string) error {
	data, _, err := readCodexAccountFile(path, false)
	if err != nil || data == nil {
		return err
	}
	return checkCodexBackendTOML(path, data, projectMarkers)
}

func checkCodexFileBackend(ctx context.Context, env profileClientEnvironment, projectDir string) error {
	var projectMarkers *[]string
	if projectDir != "" {
		projectMarkers = new([]string{".git"})
	}
	for _, path := range []string{"/etc/codex/config.toml", filepath.Join(env.Home, "config.toml")} {
		if err := checkCodexBackendFile(path, projectMarkers); err != nil {
			return err
		}
	}
	for dir := env.Home; ; dir = filepath.Dir(dir) {
		if err := checkCodexBackendFile(filepath.Join(dir, ".codex", "config.toml"), nil); err != nil {
			return err
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	args := profilePolicyArguments(env)
	for len(args) != 0 {
		if len(args) < 2 || (args[0] != "-c" && args[0] != "--config") {
			return errors.New("cannot verify the Codex credential backend with these Profile policy arguments")
		}
		if err := checkCodexBackendTOML("Profile policy argument", []byte(args[1]), projectMarkers); err != nil {
			return err
		}
		args = args[2:]
	}
	// Codex overlays managed configuration before discovering the project root.
	if err := checkCodexBackendFile("/etc/codex/managed_config.toml", projectMarkers); err != nil {
		return err
	}
	if err := checkCodexBackendFile("/etc/codex/requirements.toml", nil); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		current, err := user.Current()
		if err != nil {
			return fmt.Errorf("determine current user for Codex managed preferences: %w", err)
		}
		const managed = "/Library/Managed Preferences"
		if err := checkCodexManagedPreferences(ctx, []string{
			filepath.Join(managed, "com.openai.codex.plist"),
			filepath.Join(managed, current.Username, "com.openai.codex.plist"),
		}, projectMarkers); err != nil {
			return err
		}
	}
	if projectMarkers != nil {
		if err := checkCodexSessionProjectBackend(projectDir, *projectMarkers); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func checkCodexSessionProjectBackend(directory string, markers []string) error {
	if !filepath.IsAbs(directory) {
		return fmt.Errorf("cannot verify a relative Codex session project directory: %q", directory)
	}
	cwd, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return fmt.Errorf("cannot resolve the Codex session project directory: %w", err)
	}
	info, err := os.Stat(cwd)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s: expected a Codex session project directory", cwd)
	}
	root := cwd
search:
	for dir := cwd; len(markers) != 0; dir = filepath.Dir(dir) {
		for _, name := range markers {
			marker := filepath.Join(dir, name)
			info, err := os.Stat(marker)
			if err == nil && name == ".git" && info.IsDir() {
				_, err = os.Stat(filepath.Join(marker, "HEAD"))
			}
			if err == nil {
				root = dir
				break search
			}
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	// A project layer can be disabled by Codex trust. Require a safe backend
	// in each candidate layer without inferring trust from Harbor state.
	for dir := cwd; ; dir = filepath.Dir(dir) {
		if err := checkCodexBackendFile(filepath.Join(dir, ".codex", "config.toml"), nil); err != nil {
			return err
		}
		if dir == root {
			return nil
		}
	}
}

func checkCodexManagedPreferences(ctx context.Context, paths []string, projectMarkers *[]string) error {
	for _, path := range paths {
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > codexAccountFileLimit {
			return fmt.Errorf("%s: invalid Codex managed preferences file", path)
		}
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		data, err := exec.CommandContext(probe, "/usr/bin/plutil", "-convert", "json", "-o", "-", path).Output()
		cancel()
		var preferences map[string]json.RawMessage
		if err != nil || json.Unmarshal(data, &preferences) != nil || preferences == nil {
			return fmt.Errorf("%s: could not parse Codex managed preferences", path)
		}
		for _, key := range []string{"config_toml_base64", "requirements_toml_base64"} {
			raw, present := preferences[key]
			if !present {
				continue
			}
			var value *string
			source := path + " " + key
			if json.Unmarshal(raw, &value) != nil || value == nil {
				return fmt.Errorf("%s: expected base64 TOML", source)
			}
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(*value))
			if err != nil {
				return fmt.Errorf("%s: invalid base64 TOML", source)
			}
			var markers *[]string
			if key == "config_toml_base64" {
				markers = projectMarkers
			}
			if err := checkCodexBackendTOML(source, decoded, markers); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func checkCodexPrivateFile(path string, info os.FileInfo) error {
	if !info.Mode().IsRegular() || info.Mode() != 0600 || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return fmt.Errorf("%s: expected a single-link regular file with mode 0600", path)
	}
	return nil
}

func readCodexAccountFile(path string, private bool) ([]byte, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > codexAccountFileLimit {
		return nil, nil, fmt.Errorf("%s: expected a regular file of at most 1 MiB", path)
	}
	if private {
		if err := checkCodexPrivateFile(path, info); err != nil {
			return nil, nil, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, codexAccountFileLimit+1))
	if err == nil && len(data) > codexAccountFileLimit {
		err = errors.New("file exceeds 1 MiB")
	}
	if err != nil {
		return nil, nil, &os.PathError{Op: "read", Path: path, Err: err}
	}
	return data, info, nil
}

func checkCodexAccountDir(path string, create bool) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && create {
		if err := os.Mkdir(path, 0700); err != nil {
			return err
		}
		return syncCodexAccountDir(filepath.Dir(path))
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode() != os.ModeDir|0700 {
		return fmt.Errorf("%s: expected a directory with mode 0700", path)
	}
	return nil
}

func syncCodexAccountDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func writeCodexAccountFile(path string, data []byte) error {
	info, err := os.Lstat(path)
	switch {
	case err == nil:
		if err := checkCodexPrivateFile(path, info); err != nil {
			return err
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if len(data) > codexAccountFileLimit {
		return fmt.Errorf("%s: encoded file exceeds 1 MiB", path)
	}
	if err := writePrivate(path, data); err != nil {
		return err
	}
	return syncCodexAccountDir(filepath.Dir(path))
}

func lockCodexAuthCommit(ctx context.Context, home string) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var locks []*os.File
	release := func() {
		for i := len(locks) - 1; i >= 0; i-- {
			_ = locks[i].Close()
		}
	}
	for _, name := range []string{"auth.lock", "auth.json.lock"} {
		path := filepath.Join(home, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
		if err != nil {
			release()
			return nil, err
		}
		locks = append(locks, f)
		info, err := f.Stat()
		if err == nil {
			err = checkCodexPrivateFile(path, info)
			// Codex 0.174 creates the empty outer lock with the process umask.
			if name == "auth.lock" && info.Mode().IsRegular() && info.Size() == 0 &&
				info.Mode().Perm()&0600 == 0600 && info.Mode().Perm()&0022 == 0 && info.Sys().(*syscall.Stat_t).Nlink == 1 {
				err = nil
			}
		}
		if err == nil {
			err = waitProfileFlock(ctx, f, syscall.LOCK_EX)
		}
		if err == nil {
			var current os.FileInfo
			current, err = os.Lstat(path)
			if err == nil && !os.SameFile(info, current) {
				err = errors.New("lock inode changed")
			}
		}
		if err != nil {
			release()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
	}
	return release, nil
}

// Reject duplicate JSON members before decoding identity or registry fields.
func checkCodexJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var value func(int) error
	value = func(depth int) error {
		if depth > 100 {
			return errors.New("JSON nesting exceeds 100 levels")
		}
		token, err := d.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		seen := make(map[string]bool)
		for d.More() {
			if delim == '{' {
				key, err := d.Token()
				if err != nil {
					return err
				}
				name := strings.ToLower(key.(string))
				if seen[name] {
					return errors.New("duplicate JSON member")
				}
				seen[name] = true
			}
			if err := value(depth + 1); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	}
	if err := value(0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

type codexAuthFile struct {
	info                                             os.FileInfo
	data                                             []byte
	row                                              savedCodexAccount
	userID, accountID, accessToken, apiKeyHash, mode string
	snapshotKey                                      string
	accountFromSnapshot                              bool
}

func validSavedAccountKey(key string) bool {
	if base64.RawURLEncoding.EncodedLen(len(key))+len(".auth.json") > 255 || strings.HasPrefix(key, "-") || strings.ContainsRune(key, '@') ||
		strings.ContainsFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	parts := strings.Split(key, "::")
	if slices.Contains(parts, "") {
		return false
	}
	if len(parts) == 2 {
		return true
	}
	if len(parts) != 3 || parts[0] != "apikey" || len(parts[2]) != 64 {
		return false
	}
	_, err := hex.DecodeString(parts[2])
	return err == nil && parts[2] == strings.ToLower(parts[2])
}

func codexJWTClaims(token string, claims any) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return errors.New("invalid JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || checkCodexJSON(payload) != nil || len(bytes.TrimSpace(payload)) == 0 || bytes.TrimSpace(payload)[0] != '{' {
		return errors.New("invalid JWT claims")
	}
	return json.Unmarshal(payload, claims)
}

func codexClaimTimestamp(raw json.RawMessage) *int64 {
	var text string
	if json.Unmarshal(raw, &text) == nil && text != "" {
		if t, err := time.Parse(time.RFC3339, text); err == nil {
			return new(t.Unix())
		}
	} else {
		text = string(raw)
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		return &n
	}
	return nil
}

func codexStoredTimestamp(raw json.RawMessage) *int64 {
	text := string(raw)
	quoted := len(raw) > 0 && raw[0] == '"'
	if quoted && json.Unmarshal(raw, &text) != nil {
		return nil
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		return &n
	}
	if quoted {
		return nil
	}
	if n, err := strconv.ParseFloat(text, 64); err == nil && !math.IsNaN(n) && n >= math.MinInt64 && n < -float64(math.MinInt64) {
		return new(int64(n))
	}
	return nil
}

func readCodexAuthFile(path string) (codexAuthFile, error) {
	return readCodexSavedAuthFile(path, "")
}

func readCodexSavedAuthFile(path, snapshotKey string) (codexAuthFile, error) {
	data, info, err := readCodexAccountFile(path, true)
	if err != nil || info == nil {
		return codexAuthFile{}, err
	}
	auth := codexAuthFile{info: info, data: data, snapshotKey: snapshotKey}
	var doc struct {
		Mode                string          `json:"auth_mode"`
		APIKey              string          `json:"OPENAI_API_KEY"`
		AgentIdentity       json.RawMessage `json:"agent_identity"`
		PersonalAccessToken *string         `json:"personal_access_token"`
		BedrockAPIKey       json.RawMessage `json:"bedrock_api_key"`
		BedrockAccessKeys   json.RawMessage `json:"bedrock_access_keys"`
		Tokens              *struct {
			ID      string `json:"id_token"`
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token"`
			Account string `json:"account_id"`
		} `json:"tokens"`
	}
	if checkCodexJSON(data) != nil || json.Unmarshal(data, &doc) != nil || bytes.TrimSpace(data)[0] != '{' {
		return auth, fmt.Errorf("%s: invalid Codex credential JSON", path)
	}
	auth.mode = doc.Mode
	if key := strings.TrimSpace(doc.APIKey); key != "" && doc.Tokens == nil && (doc.Mode == "" || doc.Mode == "apikey") {
		hash := sha256.Sum256([]byte(key))
		auth.apiKeyHash, auth.mode = hex.EncodeToString(hash[:]), "apikey"
		if snapshotKey != "" && !auth.matches(snapshotKey) {
			return auth, fmt.Errorf("%s: saved credential does not match its registry identity", path)
		}
		return auth, nil
	}
	if doc.Tokens == nil && doc.Mode != "chatgpt" {
		if doc.Mode != "" || doc.PersonalAccessToken != nil {
			return auth, nil
		}
		for _, field := range []json.RawMessage{doc.AgentIdentity, doc.BedrockAPIKey, doc.BedrockAccessKeys} {
			if len(field) != 0 && string(field) != "null" {
				return auth, nil
			}
		}
	}
	if doc.Tokens == nil || doc.APIKey != "" || (doc.Mode != "" && doc.Mode != "chatgpt") ||
		strings.TrimSpace(doc.Tokens.Access) == "" || strings.TrimSpace(doc.Tokens.Refresh) == "" {
		return auth, fmt.Errorf("%s: incomplete or conflicting ChatGPT credentials", path)
	}
	var claims struct {
		Email string `json:"email"`
		Auth  struct {
			User          string          `json:"chatgpt_user_id"`
			LegacyUser    string          `json:"user_id"`
			Account       string          `json:"chatgpt_account_id"`
			Plan          string          `json:"chatgpt_plan_type"`
			PlanExpires   json.RawMessage `json:"chatgpt_subscription_active_until"`
			Organizations []struct {
				ID      string `json:"id"`
				Default bool   `json:"is_default"`
			} `json:"organizations"`
		} `json:"https://api.openai.com/auth"`
	}
	if codexJWTClaims(doc.Tokens.ID, &claims) != nil || cleanCodexDisplay(claims.Email) == "" {
		return auth, fmt.Errorf("%s: invalid ChatGPT ID token or missing email", path)
	}
	identity := claims.Auth
	auth.userID, auth.accountID = identity.User, identity.Account
	if auth.userID == "" {
		auth.userID = identity.LegacyUser
	}
	if auth.accountID == "" {
		for _, org := range identity.Organizations {
			if org.ID != "" && (org.Default || org.ID == doc.Tokens.Account || len(identity.Organizations) == 1) {
				if auth.accountID != "" && auth.accountID != org.ID {
					return auth, fmt.Errorf("%s: ambiguous ChatGPT workspace claims", path)
				}
				auth.accountID = org.ID
			}
		}
	}
	if auth.accountID == "" && len(identity.Organizations) == 0 {
		auth.accountID = doc.Tokens.Account
	}
	if auth.accountID == "" && doc.Tokens.Account == "" && len(identity.Organizations) > 1 {
		user, account, _ := strings.Cut(snapshotKey, "::")
		if user == auth.userID && account != "" {
			for _, org := range identity.Organizations {
				if org.ID == account {
					auth.accountID, auth.accountFromSnapshot = account, true
					break
				}
			}
		}
	}
	key := auth.userID + "::" + auth.accountID
	if !validSavedAccountKey(key) || strings.Count(key, "::") != 1 ||
		(identity.LegacyUser != "" && identity.LegacyUser != auth.userID) ||
		(doc.Tokens.Account != "" && doc.Tokens.Account != auth.accountID) ||
		(snapshotKey != "" && snapshotKey != key) {
		return auth, fmt.Errorf("%s: conflicting or missing ChatGPT identity claims", path)
	}
	auth.row = savedCodexAccount{Key: key, Email: cleanCodexDisplay(strings.ToLower(claims.Email)), Plan: normalizeCodexWirePlan(identity.Plan), PlanExpires: codexClaimTimestamp(identity.PlanExpires)}
	auth.accessToken, auth.mode = doc.Tokens.Access, "chatgpt"
	if strings.Count(auth.accessToken, ".") == 2 {
		var access struct {
			codexAccessIdentity
			Auth    codexAccessIdentity `json:"https://api.openai.com/auth"`
			Subject string              `json:"sub"`
			Exp     json.RawMessage     `json:"exp"`
		}
		if codexJWTClaims(auth.accessToken, &access) != nil {
			return auth, fmt.Errorf("%s: invalid ChatGPT access JWT", path)
		}
		if !access.codexAccessIdentity.agrees(auth) || !access.Auth.agrees(auth) ||
			(strings.HasPrefix(access.Subject, "user-") && access.Subject != auth.userID) {
			return auth, fmt.Errorf("%s: access JWT identifies a different ChatGPT user or workspace", path)
		}
		auth.row.Expires = codexClaimTimestamp(access.Exp)
	}
	return auth, nil
}

type codexAccessIdentity struct {
	User          *string `json:"chatgpt_user_id"`
	LegacyUser    *string `json:"user_id"`
	Account       *string `json:"chatgpt_account_id"`
	LegacyAccount *string `json:"account_id"`
}

func (claim codexAccessIdentity) agrees(auth codexAuthFile) bool {
	return (claim.User == nil || *claim.User == auth.userID) &&
		(claim.LegacyUser == nil || *claim.LegacyUser == auth.userID) &&
		(claim.Account == nil || *claim.Account == auth.accountID) &&
		(claim.LegacyAccount == nil || *claim.LegacyAccount == auth.accountID)
}

func (auth codexAuthFile) activationBytes() ([]byte, error) {
	if !auth.accountFromSnapshot {
		return auth.data, nil
	}
	// Persist the verified workspace explicitly so future reads of auth.json
	// can identify it without relying on a snapshot filename.
	var doc, tokens codexAccountFields
	if err := json.Unmarshal(auth.data, &doc); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(doc["tokens"], &tokens); err != nil {
		return nil, err
	}
	tokens.put("account_id", auth.accountID)
	doc.put("tokens", tokens)
	return json.Marshal(doc)
}

func (auth codexAuthFile) matches(key string) bool {
	if auth.row.Key != "" {
		return auth.row.Key == key
	}
	return auth.apiKeyHash != "" && strings.HasPrefix(key, "apikey::") && strings.HasSuffix(key, "::"+auth.apiKeyHash)
}

func (auth codexAuthFile) same(current codexAuthFile) bool {
	if auth.info == nil || current.info == nil {
		return auth.info == nil && current.info == nil
	}
	return os.SameFile(auth.info, current.info) && bytes.Equal(auth.data, current.data)
}

func (auth codexAuthFile) verify(path string) error {
	current, err := readCodexSavedAuthFile(path, auth.snapshotKey)
	if err != nil {
		return err
	}
	if !auth.same(current) {
		return fmt.Errorf("%s changed during the account action", path)
	}
	return nil
}

type codexAccountFields map[string]json.RawMessage

func (f codexAccountFields) put(key string, value any) {
	// Callers supply JSON values or validated RawMessage fields from disk.
	f[key], _ = json.Marshal(value)
}

type codexAccountRecord struct {
	savedCodexAccount
	Raw codexAccountFields
}

type codexAccountRegistry struct {
	Raw              codexAccountFields
	Active, Previous *string
	ActivatedAt      *int64
	Accounts         []codexAccountRecord
}

func cleanCodexDisplay(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text))
}

func codexSnapshotPath(home, key string) string {
	return filepath.Join(home, "accounts", base64.RawURLEncoding.EncodeToString([]byte(key))+".auth.json")
}

func readCodexAccountRegistry(home string) (codexAccountRegistry, error) {
	dir := filepath.Join(home, "accounts")
	reg := codexAccountRegistry{Raw: make(codexAccountFields)}
	if err := checkCodexAccountDir(dir, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return reg, nil
		}
		return reg, err
	}
	path := filepath.Join(dir, "registry.json")
	data, info, err := readCodexAccountFile(path, true)
	if err != nil || info == nil {
		return reg, err
	}
	invalid := func(reason string) (codexAccountRegistry, error) {
		return reg, fmt.Errorf("%s: %s", path, reason)
	}
	var envelope struct {
		Version       int                  `json:"schema_version"`
		LegacyVersion int                  `json:"version"`
		Active        *string              `json:"active_account_key"`
		Previous      *string              `json:"previous_active_account_key"`
		ActivatedAt   json.RawMessage      `json:"active_account_activated_at_ms"`
		Accounts      []codexAccountFields `json:"accounts"`
	}
	if checkCodexJSON(data) != nil || json.Unmarshal(data, &envelope) != nil || json.Unmarshal(data, &reg.Raw) != nil || envelope.Accounts == nil {
		return invalid("invalid registry JSON or missing accounts array")
	}
	version := envelope.Version
	if _, present := reg.Raw["schema_version"]; !present && envelope.LegacyVersion == 3 {
		version = 3
	}
	if (version != 3 && version != 4) || (envelope.LegacyVersion != 0 && envelope.LegacyVersion != version) {
		return invalid(fmt.Sprintf("unsupported registry schema %d", version))
	}
	for _, key := range []*string{envelope.Active, envelope.Previous} {
		if key != nil && !validSavedAccountKey(*key) {
			return invalid("invalid active or previous account key")
		}
	}
	reg.Active, reg.Previous, reg.ActivatedAt = envelope.Active, envelope.Previous, codexStoredTimestamp(envelope.ActivatedAt)
	seen := make(map[string]bool, len(envelope.Accounts))
	for i, raw := range envelope.Accounts {
		var view struct {
			savedCodexAccount
			Expires     json.RawMessage `json:"access_token_expires_at"`
			PlanExpires json.RawMessage `json:"plan_expires_at"`
			Usage       json.RawMessage `json:"usage"`
		}
		var user, account, email, alias *string
		record, _ := json.Marshal(raw)
		err := json.Unmarshal(record, &view)
		row := view.savedCodexAccount
		row.Expires, row.PlanExpires = codexStoredTimestamp(view.Expires), codexStoredTimestamp(view.PlanExpires)
		bad := err != nil ||
			json.Unmarshal(raw["chatgpt_user_id"], &user) != nil || user == nil ||
			json.Unmarshal(raw["chatgpt_account_id"], &account) != nil || account == nil ||
			json.Unmarshal(raw["email"], &email) != nil || email == nil || strings.TrimSpace(*email) == "" ||
			json.Unmarshal(raw["alias"], &alias) != nil || alias == nil ||
			!validSavedAccountKey(row.Key) || seen[row.Key]
		if !bad {
			if *account == "" {
				bad = !strings.HasPrefix(row.Key, "apikey::"+*user+"::")
			} else {
				bad = row.Key != *user+"::"+*account || strings.Count(row.Key, "::") != 1
			}
		}
		if bad {
			return invalid(fmt.Sprintf("invalid or duplicate identity in accounts[%d]", i))
		}
		seen[row.Key] = true
		row.Active, row.Usage = false, nil
		row.Email, row.Alias, row.Workspace, row.Plan = cleanCodexDisplay(row.Email), cleanCodexDisplay(row.Alias), cleanCodexDisplay(row.Workspace), cleanCodexDisplay(row.Plan)
		if version == 3 && row.Plan != "" {
			row.Plan = normalizeCodexWirePlan(row.Plan)
			raw.put("plan", row.Plan)
		}
		if usage := raw["last_usage"]; len(usage) > 0 && string(usage) != "null" {
			native, err := readCodexUsageCache(usage, raw["last_usage_at"])
			if err != nil {
				return invalid(fmt.Sprintf("invalid quota cache in accounts[%d]", i))
			}
			row.Usage = native
			if version == 3 {
				var fields codexAccountFields
				_ = json.Unmarshal(usage, &fields)
				var plan string
				if json.Unmarshal(fields["plan_type"], &plan) == nil && plan != "" {
					fields.put("plan_type", normalizeCodexWirePlan(plan))
					raw.put("last_usage", fields)
				}
			}
		}
		reg.Accounts = append(reg.Accounts, codexAccountRecord{savedCodexAccount: row, Raw: raw})
	}
	return reg, nil
}

type codexCachedWindow struct {
	savedUsageWindow
	Reset json.RawMessage `json:"resets_at"`
}

func (w *codexCachedWindow) window() *savedUsageWindow {
	if w == nil || w.UsedPercent == nil {
		return nil
	}
	if at := codexStoredTimestamp(w.Reset); at != nil {
		w.ResetsAt = *at
	}
	return &w.savedUsageWindow
}

func readCodexUsageCache(data, updatedAt json.RawMessage) (*savedAccountUsage, error) {
	var cache struct {
		savedAccountUsage
		Primary   *codexCachedWindow `json:"primary"`
		Secondary *codexCachedWindow `json:"secondary"`
		UpdatedAt json.RawMessage    `json:"updated_at"`
	}
	if err := json.Unmarshal(data, &cache); err != nil {
		return nil, err
	}
	usage := &cache.savedAccountUsage
	usage.Source = "cache"
	usage.Primary, usage.Secondary = cache.Primary.window(), cache.Secondary.window()
	if at := codexStoredTimestamp(updatedAt); at != nil {
		usage.UpdatedAt = *at
	} else if at := codexStoredTimestamp(cache.UpdatedAt); at != nil {
		usage.UpdatedAt = *at
	}
	return usage, nil
}

func normalizeCodexWirePlan(plan string) string {
	switch plan := strings.ToLower(cleanCodexDisplay(plan)); plan {
	case "", "free", "go", "plus", "prolite", "pro":
		return plan
	case "team", "self_serve_business_usage_based":
		return "business"
	case "business", "enterprise_cbp_usage_based", "enterprise", "hc":
		return "enterprise"
	case "education", "edu":
		return "edu"
	default:
		return "unknown"
	}
}

func (reg *codexAccountRegistry) index(key string) int {
	return slices.IndexFunc(reg.Accounts, func(row codexAccountRecord) bool { return row.Key == key })
}

func (reg *codexAccountRegistry) setActive(key string) {
	if reg.index(key) < 0 {
		key = ""
	}
	if previous := reg.Active; previous != nil && *previous != key && reg.index(*previous) >= 0 {
		reg.Previous = previous
	}
	if reg.Previous != nil && (*reg.Previous == key || reg.index(*reg.Previous) < 0) {
		reg.Previous = nil
	}
	switch {
	case key == "":
		reg.Active, reg.ActivatedAt = nil, nil
		reg.Raw.put("active_account_activated_at_ms", nil)
	case reg.Active == nil || *reg.Active != key || reg.ActivatedAt == nil:
		reg.Active, reg.ActivatedAt = &key, new(time.Now().UnixMilli())
		reg.Raw.put("active_account_activated_at_ms", reg.ActivatedAt)
		reg.Accounts[reg.index(key)].Raw.put("last_used_at", time.Now().Unix())
	}
}

func (reg *codexAccountRegistry) save(home string) error {
	dir := filepath.Join(home, "accounts")
	if err := checkCodexAccountDir(dir, true); err != nil {
		return err
	}
	reg.Raw.put("schema_version", 4)
	delete(reg.Raw, "version")
	reg.Raw.put("active_account_key", reg.Active)
	reg.Raw.put("previous_active_account_key", reg.Previous)
	if _, ok := reg.Raw["active_account_activated_at_ms"]; !ok {
		reg.Raw.put("active_account_activated_at_ms", nil)
	}
	if _, ok := reg.Raw["interval_seconds"]; !ok {
		reg.Raw.put("interval_seconds", 60)
	}
	rows := make([]codexAccountFields, 0, len(reg.Accounts))
	for _, record := range reg.Accounts {
		rows = append(rows, record.Raw)
	}
	reg.Raw.put("accounts", rows)
	data, err := json.Marshal(reg.Raw)
	if err != nil {
		return err
	}
	return writeCodexAccountFile(filepath.Join(dir, "registry.json"), data)
}

func (reg *codexAccountRegistry) sync(home string, auth codexAuthFile) error {
	if auth.row.Key == "" {
		return errors.New("the current file does not contain a confirmed ChatGPT login")
	}
	dir := filepath.Join(home, "accounts")
	if err := checkCodexAccountDir(dir, true); err != nil {
		return err
	}
	path := codexSnapshotPath(home, auth.row.Key)
	snapshot, err := readCodexSavedAuthFile(path, auth.row.Key)
	if err != nil {
		return err
	}
	if snapshot.info != nil && !snapshot.matches(auth.row.Key) {
		return fmt.Errorf("%s: saved credential has a different identity", path)
	}
	if !bytes.Equal(snapshot.data, auth.data) {
		if err := writeCodexAccountFile(path, auth.data); err != nil {
			return err
		}
	}
	i := reg.index(auth.row.Key)
	if i < 0 {
		raw := make(codexAccountFields)
		raw.put("account_key", auth.row.Key)
		raw.put("chatgpt_user_id", auth.userID)
		raw.put("chatgpt_account_id", auth.accountID)
		raw.put("alias", "")
		raw.put("created_at", time.Now().Unix())
		reg.Accounts = append(reg.Accounts, codexAccountRecord{savedCodexAccount: auth.row, Raw: raw})
		i = len(reg.Accounts) - 1
	}
	raw := reg.Accounts[i].Raw
	raw.put("auth_mode", auth.mode)
	raw.put("email", auth.row.Email)
	if auth.row.Plan != "" {
		raw.put("plan", auth.row.Plan)
	}
	raw.put("access_token_expires_at", auth.row.Expires)
	raw.put("plan_expires_at", auth.row.PlanExpires)
	return nil
}

func (reg codexAccountRegistry) project(auth codexAuthFile, result *profileAccountResult) {
	result.Accounts = make([]savedCodexAccount, 0, len(reg.Accounts)+1)
	result.State, result.Selected = "unconfirmed", ""
	for _, record := range reg.Accounts {
		row := record.savedCodexAccount
		row.Active = auth.row.Key == row.Key
		if row.Active {
			row.Expires = auth.row.Expires
			if auth.row.Plan != "" {
				row.Plan = auth.row.Plan
			}
		}
		result.Accounts = append(result.Accounts, row)
	}
	switch {
	case auth.info == nil:
		result.State = "signed-out"
	case auth.row.Key != "":
		if reg.index(auth.row.Key) < 0 {
			auth.row.Active = true
			result.Accounts = append(result.Accounts, auth.row)
		}
		result.selectSavedAccount(auth.row.Key)
	default:
		result.Detail = "Codex uses another authentication method. Review it before choosing Magpie."
	}
}

type codexAccountRemoval struct {
	InRegistry             *bool   `json:"in_registry"`
	SnapshotPresent        *bool   `json:"snapshot_present"`
	NewActive              *string `json:"new_active_account_key"`
	RegistryActiveVerified bool    `json:"registry_active_verified"`
	ErrorCode              string  `json:"error_code,omitempty"`
}

func removeCodexSavedLogin(ctx context.Context, home string, req codexAccountRequest, reg codexAccountRegistry, auth codexAuthFile, result *profileAccountResult) error {
	key := req.Selected
	status := &codexAccountRemoval{}
	result.Removal = status
	snapshot := codexSnapshotPath(home, key)
	snapshotPresent := func() error {
		_, err := os.Lstat(snapshot)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			status.SnapshotPresent = new(err == nil)
			return nil
		}
		status.SnapshotPresent = nil
		return err
	}
	index := reg.index(key)
	status.InRegistry = new(index >= 0)
	status.NewActive = reg.Active
	if err := snapshotPresent(); err != nil {
		return err
	}
	if auth.matches(key) {
		return errors.New("this login is current; log out locally or switch before removing it")
	}
	if index < 0 && !*status.SnapshotPresent {
		backups, err := readCodexAccountBackups(home, key)
		if err != nil {
			return err
		}
		if len(backups) == 0 {
			return errors.New("the complete account_key is no longer saved in this Profile")
		}
	}
	if index >= 0 {
		reg.Accounts = slices.Delete(reg.Accounts, index, index+1)
	}
	reg.setActive(auth.row.Key)
	authPath := filepath.Join(home, "auth.json")
	if err := auth.verify(authPath); err != nil {
		return err
	}
	if err := req.beginCommit(ctx); err != nil {
		return err
	}
	commitErr := reg.save(home)
	status.InRegistry, status.NewActive = nil, nil
	after, readErr := readCodexAccountRegistry(home)
	if readErr == nil {
		status.InRegistry = new(after.index(key) >= 0)
		status.NewActive = after.Active
		status.RegistryActiveVerified = equalCodexAccountKeys(after.Active, reg.Active) &&
			equalCodexAccountKeys(after.Previous, reg.Previous) &&
			(after.ActivatedAt == nil && reg.ActivatedAt == nil ||
				after.ActivatedAt != nil && reg.ActivatedAt != nil && *after.ActivatedAt == *reg.ActivatedAt)
		if *status.InRegistry || !status.RegistryActiveVerified {
			readErr = errors.New("registry readback did not confirm the removal and active markers")
		}
	}
	var cleanupErr error
	if commitErr == nil && readErr == nil {
		cleanupErr = unlinkCodexAccountFiles(home, key, snapshot)
	}
	presenceErr := snapshotPresent()
	if presenceErr == nil && *status.SnapshotPresent && cleanupErr == nil && commitErr == nil && readErr == nil {
		presenceErr = fmt.Errorf("%s still exists after snapshot cleanup", snapshot)
	}
	current, authErr := readCodexAuthFile(authPath)
	if status.InRegistry != nil {
		after.project(current, result)
	}
	if status.InRegistry == nil || authErr != nil {
		result.State, result.Selected = "unconfirmed", ""
	}
	if authErr != nil {
		status.RegistryActiveVerified = false
	} else if !auth.same(current) {
		status.RegistryActiveVerified = false
		authErr = errors.New("the current Codex credential changed during removal")
	}
	if err := errors.Join(commitErr, readErr, cleanupErr, presenceErr, authErr); err != nil {
		status.ErrorCode = "state_uncertain"
		return fmt.Errorf("saved-login removal state is uncertain: %w", err)
	}
	return nil
}

func equalCodexAccountKeys(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func unlinkCodexAccountFile(path string) error {
	if err := syscall.Unlink(path); err != nil {
		return &os.PathError{Op: "unlink", Path: path, Err: err}
	}
	return syncCodexAccountDir(filepath.Dir(path))
}

func readCodexAccountBackups(home, key string) (map[string]codexAuthFile, error) {
	dir := filepath.Join(home, "accounts", "backups")
	if err := checkCodexAccountDir(dir, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var backupErr error
	backups := make(map[string]codexAuthFile)
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "auth.json.bak.") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		auth, err := readCodexAuthFile(path)
		if err == nil && auth.matches(key) {
			backups[path] = auth
		}
		backupErr = errors.Join(backupErr, err)
	}
	return backups, backupErr
}

func unlinkCodexAccountFiles(home, key, snapshot string) error {
	// Keep the orphan snapshot available for an exact retry if backup cleanup fails.
	backups, backupErr := readCodexAccountBackups(home, key)
	for path, auth := range backups {
		err := auth.verify(path)
		if err == nil {
			err = unlinkCodexAccountFile(path)
		}
		backupErr = errors.Join(backupErr, err)
	}
	if backupErr != nil {
		return backupErr
	}

	info, err := os.Lstat(snapshot)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
	case info.IsDir():
		return unlinkCodexAccountFile(snapshot)
	}
	auth, err := readCodexSavedAuthFile(snapshot, key)
	if err != nil {
		return err
	}
	if !auth.matches(key) {
		return fmt.Errorf("%s: snapshot identity does not match the requested account", snapshot)
	}
	if err := auth.verify(snapshot); err != nil {
		return err
	}
	return unlinkCodexAccountFile(snapshot)
}

func mergeCodexCachedWindow(usage codexAccountFields, name string, window *savedUsageWindow) {
	var fields codexAccountFields
	_ = json.Unmarshal(usage[name], &fields)
	if window != nil {
		if fields == nil {
			fields = make(codexAccountFields)
		}
		fields.put("used_percent", window.UsedPercent)
		fields.put("window_minutes", window.Minutes)
		fields.put("resets_at", window.ResetsAt)
	} else {
		delete(fields, "used_percent")
		delete(fields, "window_minutes")
		delete(fields, "resets_at")
	}
	if len(fields) == 0 {
		fields = nil
	}
	usage.put(name, fields)
}

func cacheCodexUsage(ctx context.Context, home string, inputs []codexUsageInput, rows []savedCodexAccount) error {
	unlock, err := lockCodexAuthCommit(ctx, home)
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := readCodexAccountRegistry(home)
	if err != nil {
		return err
	}
	changed := false
	for i, row := range rows {
		j := reg.index(row.Key)
		if j < 0 || inputs[i].path == "" || inputs[i].err != nil || inputs[i].auth.verify(inputs[i].path) != nil {
			continue
		}
		raw := reg.Accounts[j].Raw
		if row.Usage.current() {
			if reg.Accounts[j].Usage != nil && reg.Accounts[j].Usage.UpdatedAt > row.Usage.UpdatedAt {
				continue
			}
			var fields codexAccountFields
			_ = json.Unmarshal(raw["last_usage"], &fields)
			if fields == nil {
				fields = make(codexAccountFields)
			}
			mergeCodexCachedWindow(fields, "primary", row.Usage.Primary)
			mergeCodexCachedWindow(fields, "secondary", row.Usage.Secondary)
			fields.put("reset_credits", row.Usage.ResetCount)
			if row.Usage.ResetError == "" {
				fields.put("reset_credit", row.Usage.ResetCredits)
			}
			if row.Usage.Credits != nil {
				fields.put("credits", row.Usage.Credits)
			}
			fields.put("plan_type", row.Plan)
			raw.put("last_usage", fields)
			raw.put("last_usage_at", row.Usage.UpdatedAt)
			changed = true
		}
		if row.Workspace != "" && reg.Accounts[j].Workspace == "" {
			raw.put("account_name", row.Workspace)
			changed = true
		}
	}
	if changed {
		return reg.save(home)
	}
	return nil
}

func commitCodexLocalLogout(ctx context.Context, env profileClientEnvironment, req codexAccountRequest, result *profileAccountResult, mask func(), projectDir string) (cleared, unchanged bool, err error) {
	path := filepath.Join(env.Home, "auth.json")
	unlock, err := lockCodexAuthCommit(ctx, env.Home)
	if err != nil {
		return cleared, unchanged, err
	}
	defer unlock()
	if err := requireCodexFileBackend(ctx, env, req.Action, projectDir); err != nil {
		return cleared, unchanged, err
	}
	reg, err := readCodexAccountRegistry(env.Home)
	if err != nil {
		return cleared, unchanged, err
	}
	auth, err := readCodexAuthFile(path)
	if err != nil {
		return cleared, unchanged, err
	}
	reg.project(auth, result)
	if auth.row.Key != req.Selected {
		return cleared, unchanged, errors.New("the current Codex login changed; review Log out locally again")
	}
	if err := auth.verify(path); err != nil {
		return cleared, unchanged, err
	}
	if err := req.beginCommit(ctx); err != nil {
		return cleared, unchanged, err
	}
	if err := reg.sync(env.Home, auth); err != nil {
		return cleared, unchanged, err
	}
	reg.setActive(auth.row.Key)
	if err := reg.save(env.Home); err != nil {
		return cleared, unchanged, err
	}
	if err := auth.verify(path); err != nil {
		return cleared, unchanged, err
	}
	mask()
	if err := syscall.Unlink(path); err != nil {
		unchanged = auth.verify(path) == nil
		return cleared, unchanged, &os.PathError{Op: "unlink", Path: path, Err: err}
	}
	cleared = true
	reg.setActive("")
	if err := errors.Join(syncCodexAccountDir(env.Home), reg.save(env.Home)); err != nil {
		return cleared, unchanged, fmt.Errorf("auth.json was cleared but local sign-out persistence could not be confirmed: %w", err)
	}
	read, err := readCodexAccountRegistry(env.Home)
	if err != nil {
		return cleared, unchanged, fmt.Errorf("auth.json was cleared but the saved roster could not be verified: %w", err)
	}
	if read.Active != nil || read.ActivatedAt != nil || read.index(req.Selected) < 0 {
		return cleared, unchanged, errors.New("auth.json was cleared but the signed-out registry was not confirmed")
	}
	return cleared, unchanged, nil
}

func commitCodexAccountSwitch(ctx context.Context, env profileClientEnvironment, req codexAccountRequest, selected string, mask func(), projectDir string) (unchanged bool, err error) {
	path := filepath.Join(env.Home, "auth.json")
	unlock, err := lockCodexAuthCommit(ctx, env.Home)
	if err != nil {
		return unchanged, err
	}
	defer unlock()
	if err := requireCodexFileBackend(ctx, env, req.Action, projectDir); err != nil {
		return unchanged, err
	}
	reg, err := readCodexAccountRegistry(env.Home)
	if err != nil {
		return unchanged, err
	}
	current, err := readCodexAuthFile(path)
	if err != nil {
		return unchanged, err
	}
	if current.info != nil && current.row.Key == "" {
		return unchanged, errors.New("the current credential has no confirmed ChatGPT login to preserve")
	}
	var target codexAuthFile
	switch {
	case req.login != nil:
		target, err = readCodexAuthFile(filepath.Join(req.login.home, "auth.json"))
	case current.row.Key == selected:
		target = current
	case reg.index(selected) >= 0:
		target, err = readCodexSavedAuthFile(codexSnapshotPath(env.Home, selected), selected)
	default:
		return unchanged, errors.New("the saved login is no longer in this Profile")
	}
	if err != nil {
		return unchanged, err
	}
	if target.row.Key != selected {
		return unchanged, errors.New("the selected snapshot does not contain the requested ChatGPT login")
	}
	if err := current.verify(path); err != nil {
		return unchanged, err
	}
	if err := req.beginCommit(ctx); err != nil {
		return unchanged, err
	}
	if current.row.Key != "" && current.row.Key != target.row.Key {
		if err := reg.sync(env.Home, current); err != nil {
			return unchanged, err
		}
	}
	if err := reg.sync(env.Home, target); err != nil {
		return unchanged, err
	}
	reg.setActive(current.row.Key)
	if err := reg.save(env.Home); err != nil {
		return unchanged, err
	}
	if err := current.verify(path); err != nil {
		return unchanged, err
	}
	if !current.same(target) {
		data, err := target.activationBytes()
		if err != nil {
			return unchanged, err
		}
		mask()
		if err := writeCodexAccountFile(path, data); err != nil {
			unchanged = current.verify(path) == nil
			return unchanged, err
		}
	}
	newAuth, err := readCodexAuthFile(path)
	if err != nil {
		return unchanged, err
	}
	if newAuth.row.Key != selected {
		return unchanged, errors.New("Codex did not confirm the selected login")
	}
	reg.setActive(selected)
	if err := reg.save(env.Home); err != nil {
		return unchanged, fmt.Errorf("auth.json selected the requested login but registry commit failed: %w", err)
	}
	after, err := readCodexAccountRegistry(env.Home)
	if err != nil {
		return unchanged, fmt.Errorf("auth.json selected the requested login but registry readback failed: %w", err)
	}
	if !equalCodexAccountKeys(after.Active, &selected) {
		return unchanged, errors.New("auth.json selected the requested login but registry active readback disagrees")
	}
	return unchanged, nil
}
