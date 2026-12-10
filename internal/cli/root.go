package cli

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"openrouting/internal/config"
	"openrouting/internal/runner"
)

// EnvPrefix is the prefix of the environment variables that set flag defaults,
// e.g. OPENROUTE_CWD and OPENROUTE_TTL. A flag on the command line wins over them.
const EnvPrefix = "OPENROUTE"

// runError is a failure inside a command, as opposed to a command-line mistake.
type runError struct{ err error }

func (e *runError) Error() string { return e.err.Error() }
func (e *runError) Unwrap() error { return e.err }

// app holds one invocation's settings: viper resolves each flag from the
// command line, then OPENROUTE_* env vars, then the flag's default.
type app struct {
	v    *viper.Viper
	code int
}

// cwd is the project directory: -C/--cwd, OPENROUTE_CWD, or the current directory.
func (a *app) cwd() string {
	if d := a.v.GetString("cwd"); d != "" {
		return d
	}
	d, _ := os.Getwd()
	return d
}

// do runs a command body and keeps its exit code; its error is a runError.
func (a *app) do(f func() (int, error)) error {
	code, err := f()
	a.code = code
	if err != nil {
		return &runError{err}
	}
	return nil
}

// bind lets viper resolve name from the flag, then OPENROUTE_<NAME>.
func (a *app) bind(name string, f *pflag.Flag) {
	_ = a.v.BindPFlag(name, f)
	_ = a.v.BindEnv(name, EnvPrefix+"_"+strings.ToUpper(strings.ReplaceAll(name, "-", "_")))
}

func (a *app) root() *cobra.Command {
	root := &cobra.Command{
		Use:   "openroute",
		Short: "Route coding tasks to the agent CLIs you subscribe to (claude, codex, opencode, ...)",
		Long: "openroute: route coding tasks to the agent CLIs you subscribe to (claude, codex, opencode, ...).\n\n" +
			"In a terminal, `openroute` with no command opens the interactive UI (also `openroute tui`).\n" +
			"Flags can also be set with environment variables: OPENROUTE_CWD for --cwd, OPENROUTE_TTL for run --ttl.",
		Version:       Version,
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unknown command %q for \"openroute\"", args[0])
			}
			if isTerminal() {
				return a.do(func() (int, error) { return runTUI(a.cwd()) })
			}
			return errors.New("a command is required (in a terminal, `openroute` alone opens the interactive UI)")
		},
	}
	root.SetVersionTemplate("openroute {{.Version}}\n")
	root.PersistentFlags().StringP("cwd", "C", "", "project directory (default: current)")
	a.bind("cwd", root.PersistentFlags().Lookup("cwd"))
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error { return err })
	root.AddCommand(a.commands()...)
	return root
}

// Main runs openroute with args (without the program name) and returns the exit code.
func Main(args []string) int {
	a := &app{v: viper.New()}
	root := a.root()
	root.SetArgs(args)
	root.SetOut(Stdout)
	root.SetErr(Stderr)
	root.SetIn(Stdin)
	cmd, err := root.ExecuteC()
	if err == nil {
		return a.code
	}
	var ce *config.Error
	var re *runError
	switch {
	case errors.As(err, &ce):
		errf("%s", ce.Msg)
		return runner.ExitUsage
	case errors.As(err, &re):
		errf("%v", re.err)
		if a.code == 0 {
			return 1
		}
		return a.code
	}
	// Anything else is a command-line mistake: exit 2, as before.
	errf("error: %v", err)
	name := "openroute"
	if cmd != nil {
		name = cmd.CommandPath()
	}
	fmt.Fprintf(Stderr, "Run '%s --help' for usage.\n", name)
	return runner.ExitUsage
}

// envInt reads an int flag that viper may have filled from the environment;
// a value that is not a number is a usage error rather than a silent 0.
func (a *app) envInt(cmd *cobra.Command, name string) (int, error) {
	if cmd.Flags().Changed(name) {
		return a.v.GetInt(name), nil
	}
	env := EnvPrefix + "_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
	raw, ok := os.LookupEnv(env)
	if !ok || strings.TrimSpace(raw) == "" {
		return a.v.GetInt(name), nil
	}
	n, err := strconv.Atoi(strings.ReplaceAll(strings.TrimSpace(raw), "_", ""))
	if err != nil {
		return 0, fmt.Errorf("%s: invalid int value: %q", env, raw)
	}
	return n, nil
}
