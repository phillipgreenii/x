package a

import "os/exec"

func platform() { _ = exec.Command("linux-only") }
