package main

import (
	_ "embed"
	"fmt"
)

//go:embed agent_harbor_skill.md
var harborAgentSkill string

func printAgentSkill() error {
	_, err := fmt.Print(harborAgentSkill)
	return err
}
