package main

import "strings"

// harborStatus renders the compact Herdr tab_bar_right badge using only local
// shortcut preferences, keeping the tab bar concise without network probes.
func harborStatus() string {
	p := defaultShortcuts()
	if root, err := bridgeHome(); err == nil {
		loaded, readErr := readShortcuts(root)
		if readErr != nil {
			return "⚓"
		}
		p = loaded
	}
	key := preferredHarborStatusKey(p)
	if key == "" {
		return "⚓"
	}
	return "⚓ " + key
}

func preferredHarborStatusKey(p shortcutPreferences) string {
	bindings := p.bindings(shortcutHarbor)
	if len(bindings) == 0 {
		return ""
	}
	for _, b := range bindings {
		if !strings.HasPrefix(b, "prefix+") {
			return statusKey(b)
		}
	}
	prefix := statusKey(p.prefixes()[0])
	return strings.Replace(bindings[0], "prefix+", prefix+" ", 1)
}

func statusKey(key string) string {
	if letter, ok := strings.CutPrefix(key, "ctrl+alt+"); ok && len(letter) == 1 {
		return "^Alt+" + strings.ToUpper(letter)
	}
	if letter, ok := strings.CutPrefix(key, "ctrl+"); ok && len(letter) == 1 {
		return "^" + strings.ToUpper(letter)
	}
	if letter, ok := strings.CutPrefix(key, "alt+"); ok && len(letter) == 1 {
		return "Alt+" + strings.ToUpper(letter)
	}
	if strings.HasPrefix(key, "f") && len(key) >= 2 && len(key) <= 3 {
		allDigits := true
		for i := 1; i < len(key); i++ {
			if key[i] < '0' || key[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return strings.ToUpper(key)
		}
	}
	return key
}
