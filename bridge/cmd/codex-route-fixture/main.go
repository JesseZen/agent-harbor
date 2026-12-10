package main

// Lab-only helper allowing actual Codex fixture data requests to use exactly
// the same Go admission and byte-pinning functions as the Claude relay. Not a
// public CLI; no auth value is printed or put in argv.
import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/JesseZen/agent-harbor/bridge/internal/routeguard"
)

type input struct {
	Frozen  routeguard.Selection
	Current routeguard.Selection
	Receipt string
	Body    []byte
}
type output struct {
	Hint string
	Body []byte
}

func run() error {
	dec := json.NewDecoder(io.LimitReader(os.Stdin, 2*routeguard.MaxBody))
	dec.DisallowUnknownFields()
	var x input
	if err := dec.Decode(&x); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return routeguard.ErrUnqualified
	}
	grant, err := routeguard.Authorize(x.Frozen, x.Current, x.Receipt)
	if err != nil {
		return err
	}
	body, hint, err := routeguard.PinModel(x.Body, grant.Route, "previous_response_id")
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(output{Hint: hint, Body: body})
}
func main() {
	if run() != nil {
		fmt.Fprintln(os.Stderr, "shared reviewed-route decision refused")
		os.Exit(3)
	}
}
