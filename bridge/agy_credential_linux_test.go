package main

import (
	"net"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestAGYImportLinuxSecretServiceStaysLocal(t *testing.T) {
	for _, address := range []string{
		"unix:path=/run/user/1000/bus",
		"unix:path=%2Frun%2Fuser%2F1000%2Fbus,guid=fixture;unix:abstract=/tmp/dbus-fixture",
	} {
		if address, err := agyLocalSecretServiceAddress(address, ""); err != nil || address == "" {
			t.Fatalf("local bus rejected: %v", err)
		}
	}
	for _, address := range []string{
		"tcp:host=example.test,port=1234",
		"unix:path=/run/user/1000/bus;nonce-tcp:host=example.test,port=1234",
		"unixexec:path=/usr/bin/ssh",
		"autolaunch:",
		"unix:path=relative",
		"unix:path=/run/user/1000/bus,abstract=another",
	} {
		if _, err := agyLocalSecretServiceAddress(address, ""); err == nil {
			t.Fatalf("nonlocal or ambiguous bus accepted: %s", address)
		}
	}
	root := t.TempDir()
	socket := filepath.Join(root, "bus")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	address, err := agyLocalSecretServiceAddress("", root)
	if err != nil {
		t.Fatal(err)
	}
	path, err := url.PathUnescape(strings.TrimPrefix(address, "unix:path="))
	if err != nil || path != socket {
		t.Fatalf("wrong default address: %q, %v", address, err)
	}
}
