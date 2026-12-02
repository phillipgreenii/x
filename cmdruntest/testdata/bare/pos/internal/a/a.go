package a

import (
	"context"
	"os/exec"

	"github.com/phillipgreenii/x/cmdrun"

	"example.com/lib"
)

const Tool = "jq"

type (
	Call  = cmdrun.Call
	Plain int
)

//cmdrun:bare rg fd
var searchers = []string{"rg", "fd"}

func Run() {
	_ = cmdrun.Call{Name: "literal-tool"}
	_ = Call{Name: Tool}
	_ = cmdrun.Call{Name: lib.Editor}
	_ = cmdrun.Call{Name: "/abs/ignored"}
	_ = cmdrun.Call{Name: searchers[0]} //cmdrun:bare rg fd
	//cmdrun:config registry the connector registry names the program
	_ = cmdrun.Call{Name: lookup()}
	//cmdrun:program supplied by a flag
	_ = exec.CommandContext(context.Background(), flagValue())
	_ = exec.Command(Tool)
	look := exec.LookPath //cmdrun:bare lookpath-name
	_ = look
}

func lookup() string    { return "" }
func flagValue() string { return "" }
