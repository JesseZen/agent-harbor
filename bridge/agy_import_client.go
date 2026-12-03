package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
)

// These fingerprints identify the installed-app OAuth pair used by agy 1.5.22
// and the Cockpit Tools v1.5.1 Antigravity importer. They let us select the
// known client from agy without bundling its values or accepting an unrelated
// Google OAuth client also present in the executable.
var agyNativeOAuthPair = [2]agyEmbeddedOAuthValue{
	{[]byte(".apps.googleusercontent.com"), 46, 73, "bf00c418024ba6bf606ccdc37120976e41bc429dd1d46ecf16a729aa532626ea"},
	{[]byte("GOCSPX-"), 0, 35, "1d2f041093fd95aa8995a038c711d50a7960da09a505381c09a745d6ad0ecc60"},
}

type agyEmbeddedOAuthValue struct {
	marker []byte
	offset int
	length int
	digest string
}

func readAGYNativeOAuthClient(program string) (agyOAuthClient, error) {
	file, err := os.Open(program)
	if err != nil {
		return agyOAuthClient{}, errors.New("could not read the installed agy OAuth client")
	}
	defer file.Close()
	const maxExecutableSize = 1 << 30
	return findAGYEmbeddedOAuthClient(io.LimitReader(file, maxExecutableSize), agyNativeOAuthPair)
}

func findAGYEmbeddedOAuthClient(program io.Reader, pair [2]agyEmbeddedOAuthValue) (agyOAuthClient, error) {
	// Keep candidate strings intact across read boundaries without loading the
	// entire executable into memory.
	overlap := max(pair[0].length, pair[1].length) - 1
	buffer := make([]byte, 1<<20+overlap)
	var id, secret string
	retained := 0
	for {
		n, err := io.ReadFull(program, buffer[retained:])
		window := buffer[:retained+n]
		if id == "" {
			id = pair[0].find(window)
		}
		if secret == "" {
			secret = pair[1].find(window)
		}
		if id != "" && secret != "" {
			return agyOAuthClient{ID: id, Secret: secret}, nil
		}
		if err != nil {
			break
		}
		retained = copy(buffer, window[len(window)-overlap:])
	}
	return agyOAuthClient{}, errors.New("the installed agy OAuth client was not recognized; use a compatible agy version or pass a matching --oauth-client file")
}

func (value agyEmbeddedOAuthValue) find(data []byte) string {
	for after := 0; ; {
		index := bytes.Index(data[after:], value.marker)
		if index == -1 {
			return ""
		}
		marker := after + index
		start := marker - value.offset
		after = marker + len(value.marker)
		if start < 0 || start+value.length > len(data) {
			continue
		}
		candidate := data[start : start+value.length]
		digest := sha256.Sum256(candidate)
		if hex.EncodeToString(digest[:]) == value.digest {
			return string(candidate)
		}
	}
}
