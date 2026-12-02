package main

import (
	"os/exec"

	"example.com/lib"
	"example.com/pos/internal/a"
)

func main() {
	a.Run()
	lib.Run()
	_ = exec.Command("git", "status")
	_ = exec.Command("/usr/bin/true") // a path is never bare
}
