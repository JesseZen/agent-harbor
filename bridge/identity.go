package main

import (
	"context"
	"errors"
	"time"
)

var errPaneAssociation = errors.New("Herdr pane association changed")

type herdrIdentity struct {
	Source string `json:"source"`
	Agent  string `json:"agent"`
	Kind   string `json:"kind"`
	Value  string `json:"value"`
}

// paneIdentity reads the same upstream pane.get result as the CLI command.
// An empty agent_session on the requested pane is valid. A different pane or
// socket instance cannot establish a clean baseline for this run.
func paneIdentity(ctx context.Context, socket, pane, identity string) (*herdrIdentity, error) {
	root, err := bridgeHome()
	if err != nil {
		return nil, err
	}
	if current := socketIdentity(socket); current != "" && current != identity {
		return nil, errPaneAssociation
	}
	if !managedSocket(root, socket) {
		return nil, errors.New(agentDiscoveryWarning)
	}
	request, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var response struct {
		Pane struct {
			ID       string         `json:"pane_id"`
			Identity *herdrIdentity `json:"agent_session"`
		} `json:"pane"`
	}
	err = callHerdrRPC(request, socket, "pane.get", map[string]any{"pane_id": pane}, &response, true)
	switch current := socketIdentity(socket); {
	case current == "":
		return nil, errors.New(agentDiscoveryWarning)
	case current != identity:
		return nil, errPaneAssociation
	case err != nil:
		return nil, err
	case response.Pane.ID == "":
		return nil, errors.New(agentDiscoveryWarning)
	case response.Pane.ID != pane:
		return nil, errPaneAssociation
	default:
		return response.Pane.Identity, nil
	}
}
