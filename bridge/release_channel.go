package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

const harborReleaseChannelBase = "https://raw.githubusercontent.com/JesseZen/agent-harbor/release-channel"
const developmentReleasePrefix = "v0.1.0-dev."

func developmentReleaseNumber(tag string) (int, bool) {
	number, ok := strings.CutPrefix(tag, developmentReleasePrefix)
	if !ok || number == "" || len(number) > 9 {
		return 0, false
	}
	value, err := strconv.Atoi(number)
	return value, err == nil && value >= 0 && strconv.Itoa(value) == number
}

func latestHarborRelease(ctx context.Context) (string, error) {
	data, err := httpGetBounded(ctx, harborChannelURL(), 4096)
	if err != nil {
		return "", fmt.Errorf("could not read the Harbor release channel: %w", err)
	}
	tag := strings.TrimSpace(string(data))
	if err := validateReleaseTag(tag); err != nil {
		return "", fmt.Errorf("invalid Harbor release channel: %w", err)
	}
	return tag, nil
}

type harborReleaseNotice struct {
	Level     string `json:"level"`
	Message   string `json:"message"`
	UpgradeTo string `json:"upgrade_to"`
}

type harborReleaseNotices struct {
	Schema  int                            `json:"schema"`
	Notices map[string]harborReleaseNotice `json:"notices"`
}

func publishedHarborNotice(ctx context.Context, current string) (*harborReleaseNotice, error) {
	url := strings.TrimSpace(os.Getenv("AGENT_HARBOR_NOTICES_URL"))
	if url == "" {
		url = harborReleaseChannelBase + "/notices.json"
	}
	data, err := httpGetBounded(ctx, url, remoteMaxMetadataBytes)
	if err != nil {
		return nil, fmt.Errorf("could not read Harbor version notices: %w", err)
	}
	var feed harborReleaseNotices
	if err := json.Unmarshal(data, &feed); err != nil {
		return nil, fmt.Errorf("invalid Harbor version notices: %w", err)
	}
	if feed.Schema != 1 || feed.Notices == nil {
		return nil, errors.New("unsupported Harbor version notices format")
	}
	notice, ok := feed.Notices[current]
	if !ok {
		return nil, nil
	}
	notice.Message = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, notice.Message))
	if notice.Message == "" || (notice.Level != "advisory" && notice.Level != "required") {
		return nil, fmt.Errorf("invalid Harbor version notice for %s", current)
	}
	old, oldOK := developmentReleaseNumber(current)
	next, nextOK := developmentReleaseNumber(notice.UpgradeTo)
	if (notice.UpgradeTo != "" || notice.Level == "required") && (!oldOK || !nextOK || next <= old) {
		return nil, fmt.Errorf("invalid upgrade target in Harbor version notice for %s", current)
	}
	return &notice, nil
}

func (n harborReleaseNotice) title() string {
	if n.Level == "required" {
		return "Upgrade required"
	}
	return "Version notice"
}

func (n harborReleaseNotice) details(current string) string {
	message := fmt.Sprintf("%s for %s. %s", n.title(), current, n.Message)
	if n.UpgradeTo != "" {
		message += "\nUpgrade to " + n.UpgradeTo + " or newer with ah update."
	}
	return message
}

func harborVersionCommand(args []string) error {
	switch {
	case len(args) == 0:
		fmt.Println("agent-harbor-bridge " + version)
		return nil
	case len(args) == 1 && args[0] == "--check":
	default:
		return errors.New("usage: version [--check]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	fmt.Println("agent-harbor-bridge " + version)
	notice, err := publishedHarborNotice(ctx, version)
	if err != nil {
		return err
	}
	if notice != nil {
		fmt.Println(notice.details(version))
	}
	latest, err := latestHarborRelease(ctx)
	if err != nil {
		return err
	}
	fmt.Println("Latest verified release " + latest)
	currentNumber, versionOK := developmentReleaseNumber(version)
	latestNumber, latestOK := developmentReleaseNumber(latest)
	if notice == nil && versionOK && latestOK && currentNumber < latestNumber {
		fmt.Println("Update available. Run ah update.")
	}
	return nil
}

type appReleaseNotice struct{ notice *harborReleaseNotice }

func checkPopupReleaseNotice(parent context.Context, current string) tea.Cmd {
	if _, ok := developmentReleaseNumber(current); !ok {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 3*time.Second)
		defer cancel()
		notice, err := publishedHarborNotice(ctx, current)
		if err != nil || notice == nil {
			return nil
		}
		return appReleaseNotice{notice: notice}
	}
}
