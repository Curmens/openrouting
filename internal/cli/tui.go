package cli

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"openrouting/internal/tui"
)

// isTerminal reports whether stdin and stdout are both a terminal, so scripts
// and agents never get the interactive UI.
var isTerminal = func() bool {
	out, ok := Stdout.(*os.File)
	return ok && Stdin != nil && term.IsTerminal(int(Stdin.Fd())) && term.IsTerminal(int(out.Fd()))
}

func runTUI(cwd string) (int, error) {
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	exe, _ := os.Executable()
	return 0, tui.Run(tui.Options{Cwd: cwd, Exe: exe})
}

func (a *app) tuiCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "open the interactive UI (also `openroute` with no command, in a terminal)",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !isTerminal() {
				return errors.New("the interactive UI needs a terminal; use the account and route commands instead")
			}
			return a.do(func() (int, error) { return runTUI(a.cwd()) })
		},
	}
}
