package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func magpieAddress() (string, error) {
	// The selected instance decides where a new Magpie session goes. Invalid
	// or unreadable registry state must not silently change that destination,
	// so the failure is reported instead of falling back to the environment.
	registry, err := loadMagpieRegistry()
	if err != nil {
		return "", fmt.Errorf("the Magpie instance registry cannot be read, so the selected instance is unknown: %w", err)
	}
	if instance, ok := registry.defaultInstance(); ok && instance.Address != "" {
		return instance.Address, nil
	}
	env, err := userEnvironment()
	if err != nil {
		return "", err
	}
	values := map[string]string{}
	for _, pair := range env {
		key, value, ok := strings.Cut(pair, "=")
		if ok && (key == "HOME" || key == "XDG_CONFIG_HOME" || key == "MAGPIE_ADDR") {
			values[key] = value
		}
	}
	if address := values["MAGPIE_ADDR"]; address != "" {
		return "http://" + address, nil
	}
	root := values["XDG_CONFIG_HOME"]
	if root == "" {
		root = filepath.Join(values["HOME"], ".config")
	}
	port := 3425
	data, err := os.ReadFile(filepath.Join(root, "magpie", "settings.json"))
	if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("cannot read Magpie settings: %w", err)
	}
	if err == nil {
		var settings struct {
			Port int `json:"port"`
		}
		if json.Unmarshal(data, &settings) != nil {
			return "", errors.New("invalid Magpie settings; check settings.json")
		}
		if settings.Port != 0 {
			port = settings.Port
		}
	}
	if port < 1 || port > 65535 {
		return "", errors.New("invalid Magpie port in settings")
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port), nil
}

func checkMagpieModel(address, id string) error {
	if isBlockedAntigravityModelID(id) {
		return errors.New("Magpie Antigravity routes (antigravity, agy-cli, antigravity-plugin) are disabled in Harbor; choose another provider or run Antigravity CLI natively")
	}
	models, err := fetchCatalog(address)
	if err != nil {
		return err
	}
	for _, model := range models {
		if id != "" && model.ID == id {
			return nil
		}
	}
	return errors.New("the saved Magpie model or routing group is unavailable; check Magpie before continuing")
}
