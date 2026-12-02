//go:build integration

package a

import "os/exec"

func integrationOnly() { _ = exec.Command("integration-only") }
