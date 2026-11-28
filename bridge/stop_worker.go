package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func (harborService) StopAndRemove(approval sessionApproval) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	input, err := json.Marshal(approval)
	if err != nil {
		return err
	}
	worker := exec.Command(executable, "_stop-and-remove")
	worker.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	worker.Stdin = bytes.NewReader(input)
	var detail bytes.Buffer
	worker.Stderr = &detail
	if err := worker.Run(); err != nil {
		if message := strings.TrimSpace(detail.String()); message != "" {
			return errors.New(message)
		}
		return fmt.Errorf("stop and remove worker: %w", err)
	}
	return nil
}
