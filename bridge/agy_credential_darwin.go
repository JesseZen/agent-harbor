package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/ebitengine/purego"
)

func writeAGYSystemCredential(ctx context.Context, _ []string, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Use the legacy file-backed Keychain APIs because agy's go-keyring lookup
	// searches those Keychains. A data-protection item is a different store.
	security, err := purego.Dlopen("/System/Library/Frameworks/Security.framework/Security", purego.RTLD_LOCAL|purego.RTLD_NOW)
	if err != nil {
		return errors.New("could not open macOS Security framework")
	}
	defer purego.Dlclose(security)
	core, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LOCAL|purego.RTLD_NOW)
	if err != nil {
		return errors.New("could not open macOS CoreFoundation framework")
	}
	defer purego.Dlclose(core)

	var findPassword func(uintptr, uint32, string, uint32, string, *uint32, *uintptr, *uintptr) int32
	var addPassword func(uintptr, uint32, string, uint32, string, uint32, *byte, *uintptr) int32
	var updatePassword func(uintptr, uintptr, uint32, *byte) int32
	var release func(uintptr)
	purego.RegisterLibFunc(&findPassword, security, "SecKeychainFindGenericPassword")
	purego.RegisterLibFunc(&addPassword, security, "SecKeychainAddGenericPassword")
	purego.RegisterLibFunc(&updatePassword, security, "SecKeychainItemModifyAttributesAndData")
	purego.RegisterLibFunc(&release, core, "CFRelease")

	const service, account = "gemini", "antigravity"
	const itemNotFound = -25300
	const duplicateItem = -25299
	encoded := []byte("go-keyring-base64:" + base64.StdEncoding.EncodeToString(payload))
	var item uintptr
	find := func() int32 {
		return findPassword(0, uint32(len(service)), service, uint32(len(account)), account, nil, nil, &item)
	}
	status := find()
	if status == itemNotFound {
		if err := ctx.Err(); err != nil {
			return err
		}
		status = addPassword(0, uint32(len(service)), service, uint32(len(account)), account, uint32(len(encoded)), &encoded[0], nil)
		if status != duplicateItem {
			return agyKeychainStatus(status)
		}
		status = find()
	}
	if status != 0 {
		return agyKeychainStatus(status)
	}
	if item == 0 {
		return errors.New("macOS Keychain did not return the Antigravity item")
	}
	defer release(item)
	if err := ctx.Err(); err != nil {
		return err
	}
	// Update only the data to preserve access permissions on an existing item.
	return agyKeychainStatus(updatePassword(item, 0, uint32(len(encoded)), &encoded[0]))
}

func agyKeychainStatus(status int32) error {
	if status == 0 {
		return nil
	}
	return fmt.Errorf("could not update the macOS Antigravity Keychain item (OSStatus %d)", status)
}
