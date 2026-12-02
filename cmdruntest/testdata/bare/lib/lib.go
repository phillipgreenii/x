package lib

import "os/exec"

const Editor = "vi"

func Run() { _ = exec.Command("lib-tool") }
