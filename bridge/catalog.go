package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

type catalogModel struct {
	MagpieLabel           string            `json:"magpie_label,omitempty"`
	OwnedBy               string            `json:"owned_by,omitempty"`
	ID                    string            `json:"id"`
	DisplayName           string            `json:"display_name,omitempty"`
	Description           string            `json:"description,omitempty"`
	SupportsResponsesLite bool              `json:"magpie_codex_responses_lite,omitempty"`
	DefaultEffort         string            `json:"default_reasoning_level,omitempty"`
	SupportedEfforts      []string          `json:"supported_reasoning_efforts,omitempty"`
	EffortDescriptions    map[string]string `json:"supported_reasoning_descriptions,omitempty"`
}

type agyModelJSONItem struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name,omitempty"`
}

type agyModelsOutput struct {
	Client string             `json:"client"`
	Models []agyModelJSONItem `json:"models"`
	Notice string             `json:"notice,omitempty"`
	Stale  bool               `json:"stale,omitempty"`
}

func showModels(args []string) error {
	flags := flag.NewFlagSet("models", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	client := flags.String("client", "codex", "client kind (codex, agy or claude)")
	address := flags.String("url", "", "local Magpie address (codex or claude)")
	instance := flags.String("instance", "", "Magpie instance ID (codex or claude)")
	profileID := flags.String("profile", "", "explicit Profile ID")
	dir := flags.String("dir", "", "project directory (agy only)")
	flags.StringVar(dir, "directory", "", "project directory (agy only)")
	refresh := flags.Bool("refresh", false, "bypass cached AGY model list (agy only)")
	jsonOutput := flags.Bool("json", false, "JSON output")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: models [--client codex|agy|claude] [--instance ID | --url http://127.0.0.1:PORT] [--profile ID] [--dir PATH] [--refresh] [--json]")
	}
	clientVal := strings.TrimSpace(*client)
	if clientVal == "" {
		clientVal = "codex"
	}
	if clientVal == agyIntegrationTarget {
		return errors.New("use canonical client kind \"agy\" instead of \"antigravity_cli\"")
	}
	if clientVal == agyClient {
		if strings.TrimSpace(*address) != "" || strings.TrimSpace(*instance) != "" {
			return errors.New("--url and --instance are only supported for --client codex or claude")
		}
		projectDir := strings.TrimSpace(*dir)
		if projectDir != "" {
			checked, err := checkDirectory(projectDir)
			if err != nil {
				return err
			}
			projectDir = checked
		} else if cwd, err := os.Getwd(); err == nil {
			projectDir = cwd
		}
		var binding profileBinding
		if strings.TrimSpace(*profileID) != "" {
			b, err := findProfileBinding(strings.TrimSpace(*profileID), agyClient)
			if err != nil {
				return err
			}
			binding = b
		} else {
			p, err := (harborService{}).ensureAGYProfile()
			if err != nil {
				return err
			}
			b, err := bindingOf(p, agyClient)
			if err != nil {
				return err
			}
			binding = b
		}
		var choices agyModelChoices
		var err error
		if *refresh {
			choices, err = (harborService{}).RefreshAGYModelChoices(binding, projectDir)
		} else {
			choices, err = (harborService{}).AGYModelChoices(binding, projectDir)
			if err == nil && choices.Stale {
				if refreshed, rErr := (harborService{}).RefreshAGYModelChoices(binding, projectDir); rErr == nil && len(refreshed.Models) > 0 {
					choices = refreshed
				} else if choices.Notice == "" {
					choices.Notice = "Showing cached AGY models (refresh unavailable); pass --refresh to retry."
				}
			}
		}
		if err != nil {
			return err
		}
		items := make([]agyModelJSONItem, 0, len(choices.Models))
		for _, m := range choices.Models {
			items = append(items, agyModelJSONItem{ID: m.ID, DisplayName: m.DisplayName})
		}
		if *jsonOutput {
			return json.NewEncoder(os.Stdout).Encode(agyModelsOutput{
				Client: agyClient,
				Models: items,
				Notice: choices.Notice,
				Stale:  choices.Stale,
			})
		}
		fmt.Println("Antigravity CLI models")
		for _, m := range choices.Models {
			fmt.Printf("\n  ID     %q\n  Name   %q\n", m.ID, m.DisplayName)
		}
		if choices.Notice != "" {
			fmt.Printf("\nNotice: %s\n", choices.Notice)
		}
		return nil
	}
	if clientVal != "codex" && clientVal != claudeClient {
		return fmt.Errorf("models supports --client codex, agy or claude; %q has no Harbor model catalog", clientVal)
	}
	if strings.TrimSpace(*dir) != "" {
		return errors.New("--dir is only supported for --client agy")
	}
	if *refresh {
		return errors.New("--refresh is only supported for --client agy")
	}
	addrVal := strings.TrimSpace(*address)
	instVal := strings.TrimSpace(*instance)
	profVal := strings.TrimSpace(*profileID)
	if clientVal == claudeClient {
		if addrVal != "" {
			if instVal != "" {
				return errors.New("--url cannot be combined with --instance")
			}
			base, err := parseGatewayAddress(addrVal)
			if err != nil {
				return err
			}
			instVal = base
		}
		var binding *profileBinding
		if profVal != "" {
			b, err := findProfileBinding(profVal, claudeClient)
			if err != nil {
				return err
			}
			binding = &b
		} else if addrVal == "" && instVal == "" {
			b, err := appService.EnsureClaudeProfileBinding()
			if err != nil {
				return err
			}
			binding = &b
		}
		models, err := (harborService{}).ClaudeMagpieCatalog(context.Background(), binding, instVal)
		if err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(os.Stdout).Encode(models)
		}
		fmt.Println("Claude Magpie models")
		for _, model := range models {
			fmt.Printf("\n  ID     %q\n  Name   %q\n", model.ID, model.DisplayName)
		}
		return nil
	}
	if addrVal != "" && (instVal != "" || profVal != "") {
		return errors.New("--url cannot be combined with --instance or --profile")
	}

	var models []catalogModel
	var err error
	if addrVal != "" {
		models, err = appService.Catalog(addrVal)
	} else {
		var binding *profileBinding
		if profVal != "" {
			b, bindErr := findProfileBinding(profVal, "codex")
			if bindErr != nil {
				return bindErr
			}
			binding = &b
		} else if p, pErr := appService.EnsureProfiles(); pErr == nil {
			if b, bErr := bindingOf(p, "codex"); bErr == nil {
				binding = &b
			} else if codexProf, ensureErr := (harborService{}).ensureCodexProfile(false); ensureErr == nil {
				if b, bErr := bindingOf(codexProf, "codex"); bErr == nil {
					binding = &b
				}
			}
		}
		if instVal == "" {
			resolved, resErr := resolveDefaultMagpieInstance(binding, clientVal)
			if resErr != nil {
				return resErr
			}
			instVal = resolved
		}
		if binding != nil {
			models, err = (harborService{}).ProfileMagpieCatalog(context.Background(), profileClientRequest{Binding: *binding}, instVal)
		} else {
			models, err = appService.Catalog(instVal)
		}
	}
	if err != nil {
		return err
	}
	if *jsonOutput {
		return json.NewEncoder(os.Stdout).Encode(models)
	}
	fmt.Println("Magpie catalog")
	for _, model := range models {
		fmt.Printf("\n  ID     %q\n  Name   %q\n", model.ID, model.DisplayName)
	}
	fmt.Println("\nRouting groups may change or switch providers in Magpie.")
	return nil
}

func fetchCatalog(address string) ([]catalogModel, error) {
	return fetchCatalogWithOfficial(address, cachedCodexModels)
}

func parseCatalogGatewayAddress(address string) (string, error) {
	endpoint, err := url.Parse(address)
	if err != nil || endpoint.Scheme != "http" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Path != "" && endpoint.Path != "/" && endpoint.Path != "/v1" && endpoint.Path != "/v1/") {
		return "", errors.New("use a local Magpie HTTP address without credentials or query parameters")
	}
	ip := net.ParseIP(endpoint.Hostname())
	if ip == nil || !ip.IsLoopback() || endpoint.Port() == "" {
		return "", errors.New("Magpie catalog address must use a loopback IP and port")
	}
	return "http://" + net.JoinHostPort(ip.String(), endpoint.Port()), nil
}

func fetchCatalogWithOfficial(address string, official func() []catalogModel) ([]catalogModel, error) {
	return fetchCatalogContext(context.Background(), address, official)
}

func fetchCatalogContext(ctx context.Context, address string, official func() []catalogModel) ([]catalogModel, error) {
	return fetchGatewayCatalog(ctx, address, official, "")
}

func fetchGatewayCatalog(ctx context.Context, address string, official func() []catalogModel, token string) ([]catalogModel, error) {
	base, err := parseCatalogGatewayAddress(address)
	if err != nil {
		return nil, err
	}
	endpoint, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 5 * time.Second, Transport: transport, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	endpoint.Path = "/api/hello"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	hello, err := client.Do(req)
	if err != nil {
		return nil, errors.New("cannot reach Magpie; check its address and make sure Magpie is running")
	}
	var identity struct {
		Name          string `json:"name"`
		CallerOnly    bool   `json:"codex_caller_only"`
		ResponsesLite bool   `json:"codex_responses_lite"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(hello.Body, 4096)).Decode(&identity)
	hello.Body.Close()
	if hello.StatusCode != http.StatusOK || decodeErr != nil || identity.Name != "magpie" {
		return nil, errors.New("the local service did not identify itself as Magpie; check the gateway address")
	}
	endpoint.Path = "/v1/models"
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("cannot reach the local Magpie catalog; check its address and make sure Magpie is running")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Magpie catalog request failed\n  HTTP status: %d\n  Error code: catalog_http_error\n  Recovery: check Magpie's local gateway", resp.StatusCode)
	}
	var data struct {
		Models []struct {
			catalogModel
			ReasoningLevels json.RawMessage `json:"reasoning_levels"`
		} `json:"data"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(body) > 2<<20 || !utf8.Valid(body) || json.NewDecoder(bytes.NewReader(body)).Decode(&data) != nil || data.Models == nil {
		return nil, errors.New("Magpie returned an invalid model catalog")
	}
	filtered := make([]catalogModel, 0, len(data.Models))
	for _, entry := range data.Models {
		model := entry.catalogModel
		model.SupportsResponsesLite = identity.ResponsesLite && model.SupportsResponsesLite
		if model.ID == "" {
			return nil, errors.New("Magpie returned a model without an ID")
		}
		if isBlockedAntigravityCatalogModel(model) {
			continue
		}
		var efforts []string
		if len(model.SupportedEfforts) == 0 && json.Unmarshal(entry.ReasoningLevels, &efforts) == nil {
			for _, effort := range efforts {
				model.SupportedEfforts = appendCodexEffort(model.SupportedEfforts, effort)
			}
		}
		filtered = append(filtered, model)
	}
	if identity.CallerOnly && official != nil {
		filtered = append(official(), filtered...)
	}
	return filtered, nil
}

func fetchCatalogEnvironment(address string, env []string) ([]catalogModel, error) {
	return fetchCatalogWithOfficial(address, func() []catalogModel { return cachedCodexModelsEnvironment(env) })
}
