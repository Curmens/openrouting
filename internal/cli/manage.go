package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"

	"charm.land/bubbles/v2/key"
	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	"openrouting/internal/accounts"
	"openrouting/internal/config"
	"openrouting/internal/configedit"
	"openrouting/internal/ojson"
	"openrouting/internal/projects"
	"openrouting/internal/runner"
)

// tilde shortens a path under the home folder to ~/...
func tilde(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if rel, err := filepath.Rel(home, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.Join("~", rel)
	}
	return p
}

// openSet reads the global and project config layers for cwd. A write to the
// project layer registers the project first.
func openSet(cwd string, writeProject bool) (*configedit.Set, error) {
	p, err := projects.Resolve(cwd, writeProject)
	if err != nil {
		return nil, err
	}
	return configedit.Open(p.ConfigPath())
}

func exactArgs(n int, names string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) < n {
			return fmt.Errorf("the following arguments are required: %s", strings.Join(strings.Fields(names)[len(args):], ", "))
		}
		if len(args) > n {
			return fmt.Errorf("unrecognized arguments: %s", strings.Join(args[n:], " "))
		}
		return nil
	}
}

func layerName(project bool) string {
	if project {
		return "project"
	}
	return "global"
}

// ------------------------------------------------------------------ account

func (a *app) accountCommand() *cobra.Command {
	acct := &cobra.Command{
		Use:   "account",
		Short: "list, add, sign in, test and remove CLI accounts",
		Long: "An account is a backend that runs claude or codex with its own login folder\n" +
			"(CLAUDE_CONFIG_DIR or CODEX_HOME), so one machine can use several subscriptions.",
		Args: noArgs,
	}

	var noStatus, asJSON bool
	list := &cobra.Command{
		Use: "list", Aliases: []string{"ls"}, Short: "every backend with its CLI, login folder and sign-in status", Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.do(func() (int, error) { return cmdAccountList(a.cwd(), !noStatus, asJSON) })
		},
	}
	list.Flags().BoolVar(&noStatus, "no-status", false, "skip the sign-in checks")
	list.Flags().BoolVar(&asJSON, "json", false, "print JSON")

	var spec accounts.AddSpec
	var addProject, addGlobal bool
	add := &cobra.Command{
		Use:   "add CLI NAME",
		Short: "add an account: a backend with its own login folder",
		Long: "Add an account: a backend NAME that extends the built-in claude or codex backend\n" +
			"with its own login folder (default ~/.NAME), then sign in with `openroute account login NAME`.\n\n" +
			"In a terminal it asks whether to save the account in the global config (every project)\n" +
			"or in this project's config; --global or --project skip the question. Without a\n" +
			"terminal it goes to the global config.\n\n" +
			"Example: openroute account add claude claude-2 --kinds review,architect --model opus",
		Args: exactArgs(2, "CLI NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			spec.CLI, spec.Name = args[0], args[1]
			return a.do(func() (int, error) {
				project := addProject
				if !addProject && !addGlobal && isTerminal() {
					var err error
					if project, err = askScope(a.cwd(), spec.Name); errors.Is(err, huh.ErrUserAborted) {
						out("Cancelled; nothing saved.")
						return runner.ExitInterrupted, nil
					} else if err != nil {
						return 0, err
					}
				}
				return cmdAccountAdd(a.cwd(), spec, project)
			})
		},
	}
	add.Flags().StringVar(&spec.Dir, "dir", "", "login folder (default ~/.NAME)")
	add.Flags().StringSliceVar(&spec.Kinds, "kinds", nil, "add the account as the last step of these kinds' routes (or 'all')")
	add.Flags().StringVar(&spec.Model, "model", "", "model for those route steps")
	add.Flags().StringVar(&spec.Description, "description", "", "backend description")
	add.Flags().BoolVar(&addProject, "project", false, "put it in this project's config without asking")
	add.Flags().BoolVar(&addGlobal, "global", false, "put it in the global config (every project) without asking")
	add.MarkFlagsMutuallyExclusive("global", "project")

	login := &cobra.Command{
		Use: "login NAME", Short: "sign in to an account with its CLI", Args: exactArgs(1, "NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.do(func() (int, error) { return cmdAccountLogin(a.cwd(), args[0]) })
		},
	}

	var testModel string
	var testJSON bool
	test := &cobra.Command{
		Use: "test NAME", Short: "send a tiny read-only brief to a backend and report the result",
		Long: "Send a tiny read-only brief to backend NAME from an empty temp folder.\n" +
			"Exit codes as for run: 0 done, 3 no STATUS report, 4 unavailable, 124 time limit.",
		Args: exactArgs(1, "NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			var model *string
			if cmd.Flags().Changed("model") {
				model = &testModel
			}
			ttl, _ := cmd.Flags().GetInt("ttl")
			return a.do(func() (int, error) { return cmdAccountTest(a.cwd(), args[0], model, ttl, testJSON) })
		},
	}
	test.Flags().StringVar(&testModel, "model", "", "model to use (default: the CLI's default)")
	test.Flags().Int("ttl", 120, "time limit in seconds")
	test.Flags().BoolVar(&testJSON, "json", false, "print the result as JSON (the CLI's own output goes to stderr)")

	var rmProject bool
	remove := &cobra.Command{
		Use: "remove NAME", Aliases: []string{"rm"}, Short: "remove an account's backend and its route steps", Args: exactArgs(1, "NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.do(func() (int, error) { return cmdAccountRemove(a.cwd(), args[0], rmProject) })
		},
	}
	remove.Flags().BoolVar(&rmProject, "project", false, "remove it from this project's config")

	acct.AddCommand(list, add, login, test, remove)
	return acct
}

func cmdAccountList(cwd string, status, asJSON bool) (int, error) {
	s, err := openSet(cwd, false)
	if err != nil {
		return 0, err
	}
	cfg, err := s.Effective()
	if err != nil {
		return 0, err
	}
	accts := accounts.List(cfg)
	var st map[string]accounts.Status
	if status {
		st = accounts.CheckAll(context.Background(), cfg, accts)
	}
	if asJSON {
		var rows []map[string]any
		for _, ac := range accts {
			row := map[string]any{"name": ac.Name, "cli": nil, "login": ac.Location(), "in": s.BackendSource(ac.Name),
				"kinds": append([]string{}, ac.Kinds...)}
			if ac.CLI != nil {
				row["cli"] = ac.CLI.Name
			}
			if status {
				row["status"], row["signed_in"], row["detail"] = st[ac.Name].State, st[ac.Name].SignedIn, st[ac.Name].Detail
			}
			rows = append(rows, row)
		}
		data, _ := json.MarshalIndent(rows, "", "  ")
		fmt.Fprintln(Stdout, string(data))
		return 0, nil
	}
	w := tabwriter.NewWriter(Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tCLI\tLOGIN\tIN\tSTATUS\tKINDS")
	for _, ac := range accts {
		cli := "-"
		if ac.CLI != nil {
			cli = ac.CLI.Name
		}
		state := "-"
		if status {
			state = st[ac.Name].String()
		}
		kinds := strings.Join(ac.Kinds, ",")
		if kinds == "" {
			kinds = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", ac.Name, cli, ac.Location(), s.BackendSource(ac.Name), state, kinds)
	}
	return 0, w.Flush()
}

// askScope asks in the terminal whether account name goes in the global config
// or this project's config. Tests replace it.
var askScope = func(cwd, name string) (project bool, err error) {
	p, err := projects.Resolve(cwd, false)
	if err != nil {
		return false, err
	}
	choice := "global"
	keys := huh.NewDefaultKeyMap()
	keys.Quit = key.NewBinding(key.WithKeys("ctrl+c", "esc"))
	err = huh.NewForm(huh.NewGroup(huh.NewSelect[string]().
		Title(fmt.Sprintf("Where should %s be saved?", name)).
		Description("esc cancels").
		Options(
			huh.NewOption("global config: every project", "global"),
			huh.NewOption(fmt.Sprintf("project config: only %s (%s)", p.Name, tilde(p.Root)), "project")).
		Value(&choice))).WithKeyMap(keys).Run()
	return choice == "project", err
}

func cmdAccountAdd(cwd string, spec accounts.AddSpec, project bool) (int, error) {
	s, err := openSet(cwd, project)
	if err != nil {
		return 0, err
	}
	l, err := s.Layer(project)
	if err != nil {
		return 0, err
	}
	ac, err := accounts.Add(s, l, spec)
	if err != nil {
		return 0, err
	}
	if _, err := s.Save(l); err != nil {
		return 0, err
	}
	if err := accounts.Prepare(ac); err != nil {
		return 0, fmt.Errorf("saved, but could not prepare %s: %w", ac.Dir, err)
	}
	out("Added account '%s' (%s, login folder %s) to %s.", ac.Name, ac.CLI.Name, ac.Dir, tilde(l.Path))
	for _, k := range ac.Kinds {
		steps, _ := s.Route(l, k)
		out("  %s: %s", k, routeSpec(steps))
	}
	out("Sign in with: openroute account login %s", ac.Name)
	return 0, nil
}

func findAccount(cwd, name string) (*ojson.Object, accounts.Account, error) {
	s, err := openSet(cwd, false)
	if err != nil {
		return nil, accounts.Account{}, err
	}
	cfg, err := s.Effective()
	if err != nil {
		return nil, accounts.Account{}, err
	}
	ac, ok := accounts.Find(accounts.List(cfg), name)
	if !ok {
		return nil, ac, &config.Error{Msg: fmt.Sprintf("unknown backend '%s' (see `openroute account list`)", name)}
	}
	return cfg, ac, nil
}

func cmdAccountLogin(cwd, name string) (int, error) {
	cfg, ac, err := findAccount(cwd, name)
	if err != nil {
		return 0, err
	}
	backend := cfg.Obj("backends").Obj(name)
	cmd, err := accounts.LoginCommand(ac, backend)
	if err != nil {
		return 0, &config.Error{Msg: err.Error()}
	}
	out("Signing in to %s (%s, login folder %s): %s", name, ac.CLI.Name, ac.Location(), strings.Join(ac.CLI.Login, " "))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = Stdin, Stdout, Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return 0, err
		}
		errf("%s exited with code %d", ac.CLI.Exe, ee.ExitCode())
	}
	st := accounts.Check(context.Background(), ac, backend)
	out("%s: %s", name, st)
	if !st.SignedIn {
		return 1, nil
	}
	return 0, nil
}

func cmdAccountTest(cwd, name string, model *string, ttl int, asJSON bool) (int, error) {
	cfg, _, err := findAccount(cwd, name)
	if err != nil {
		return 0, err
	}
	if asJSON {
		runner.EchoStdoutTo = Stderr
		defer func() { runner.EchoStdoutTo = nil }()
	}
	at, err := accounts.Test(cfg, name, model, ttl)
	if err != nil {
		return 0, err
	}
	code := accounts.ExitCode(at)
	if asJSON {
		row := map[string]any{"backend": at.Backend, "model": at.Model, "outcome": at.Outcome, "status": at.Status,
			"seconds": at.Seconds, "reason": at.Reason, "exit_code": code}
		if at.Tokens.Len() > 0 {
			row["tokens"] = json.RawMessage(ojson.Marshal(at.Tokens))
		}
		data, _ := json.Marshal(row)
		fmt.Fprintln(Stdout, string(data))
		return code, nil
	}
	if at.Outcome == "done" {
		out("%s: %s in %.1fs%s", name, at.Status, at.Seconds, tokenNote(at.Tokens))
	} else {
		out("%s: %s: %s", name, at.Outcome, at.Reason)
	}
	return code, nil
}

func tokenNote(t *ojson.Object) string {
	if t.Len() == 0 {
		return ""
	}
	var parts []string
	for _, k := range t.Keys() {
		parts = append(parts, fmt.Sprintf("%s %s", k, ojson.Str(t.Val(k))))
	}
	return " (tokens: " + strings.Join(parts, ", ") + ")"
}

func cmdAccountRemove(cwd, name string, project bool) (int, error) {
	s, err := openSet(cwd, false)
	if err != nil {
		return 0, err
	}
	l, err := s.Layer(project)
	if err != nil {
		return 0, err
	}
	if !l.HasBackend(name) {
		switch src := s.BackendSource(name); {
		case src == "built-in":
			return 0, &config.Error{Msg: fmt.Sprintf("backend '%s' is built in and cannot be removed", name)}
		case src == "project" && !project:
			return 0, &config.Error{Msg: fmt.Sprintf("backend '%s' is in the project config; add --project", name)}
		case src == "global" && project:
			return 0, &config.Error{Msg: fmt.Sprintf("backend '%s' is in the global config; drop --project", name)}
		case src == "":
			return 0, &config.Error{Msg: fmt.Sprintf("unknown backend '%s'", name)}
		}
	}
	cfg, _ := s.Effective()
	ac, _ := accounts.Find(accounts.List(cfg), name)
	changed, err := l.RemoveBackend(name)
	if err != nil {
		return 0, err
	}
	if _, err := s.Save(l); err != nil {
		return 0, err
	}
	out("Removed backend '%s' from %s.", name, tilde(l.Path))
	for _, k := range changed {
		steps, _ := s.Route(l, k)
		out("  %s: %s", k, routeSpec(steps))
	}
	if ac.Dir != "" {
		out("Its login folder %s was left as it is.", ac.Dir)
	}
	return 0, nil
}

// ------------------------------------------------------------------ route

// routeSpec is a route in the form `route set` reads: "a:model -> b".
func routeSpec(steps []*ojson.Object) string {
	parts := make([]string, 0, len(steps))
	for _, st := range steps {
		p := configedit.StepString(st)
		if ojson.Truthy(st.Val("agent")) {
			p += " [agent " + ojson.Str(st.Val("agent")) + "]"
		}
		if st.Obj("env").Len() > 0 {
			p += " [env]"
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, " -> ")
}

func (a *app) routeCommand() *cobra.Command {
	route := &cobra.Command{
		Use:   "route",
		Short: "show and change which backends each kind of task tries, in order",
		Long: "Show and change kinds' routes. A step is BACKEND or BACKEND:MODEL.\n" +
			"Changes go to the global config, or with --project to this project's config\n" +
			"(which then replaces the global route for that kind). Every save is validated first.",
		Args: noArgs,
	}
	var project bool
	edit := func(use, short string, n int, names string, f func(s *configedit.Set, l *configedit.Layer, args []string) error) *cobra.Command {
		c := &cobra.Command{
			Use: use, Short: short, Args: exactArgs(n, names),
			RunE: func(cmd *cobra.Command, args []string) error {
				return a.do(func() (int, error) {
					return cmdRouteEdit(a.cwd(), project, args[0], func(s *configedit.Set, l *configedit.Layer) error { return f(s, l, args) })
				})
			},
		}
		c.Flags().BoolVar(&project, "project", false, "change this project's config instead of the global one")
		return c
	}

	show := &cobra.Command{
		Use: "show [KIND]", Short: "each kind's route and where it is set", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.do(func() (int, error) { return cmdRouteShow(a.cwd(), args) })
		},
	}

	set := &cobra.Command{
		Use: "set KIND STEP...", Short: "replace a kind's route",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 {
				return fmt.Errorf("the following arguments are required: %s", strings.Join([]string{"KIND", "STEP"}[len(args):], ", "))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.do(func() (int, error) {
				return cmdRouteEdit(a.cwd(), project, args[0], func(s *configedit.Set, l *configedit.Layer) error {
					var steps []*ojson.Object
					for _, spec := range args[1:] {
						st, err := configedit.ParseStep(spec)
						if err != nil {
							return err
						}
						steps = append(steps, st)
					}
					return s.SetRoute(l, args[0], steps)
				})
			})
		},
	}
	set.Flags().BoolVar(&project, "project", false, "change this project's config instead of the global one")

	var at int
	add := edit("add KIND STEP", "add a step to a kind's route (last, or at --at)", 2, "KIND STEP", func(s *configedit.Set, l *configedit.Layer, args []string) error {
		st, err := configedit.ParseStep(args[1])
		if err != nil {
			return err
		}
		steps, err := s.Route(l, args[0])
		if err != nil {
			return err
		}
		return s.SetRoute(l, args[0], configedit.Insert(steps, st, at-1))
	})
	add.Flags().IntVar(&at, "at", 0, "position, 1 = first (default: last)")

	remove := edit("remove KIND BACKEND", "remove a backend's steps from a kind's route", 2, "KIND BACKEND", func(s *configedit.Set, l *configedit.Layer, args []string) error {
		steps, err := s.Route(l, args[0])
		if err != nil {
			return err
		}
		if configedit.Index(steps, args[1]) < 0 {
			return &config.Error{Msg: fmt.Sprintf("kind '%s' has no step for backend '%s'", args[0], args[1])}
		}
		return s.SetRoute(l, args[0], configedit.Without(steps, args[1]))
	})
	remove.Aliases = []string{"rm"}

	move := edit("move KIND BACKEND POSITION", "move a backend's step to a position (1 = first)", 3, "KIND BACKEND POSITION", func(s *configedit.Set, l *configedit.Layer, args []string) error {
		steps, err := s.Route(l, args[0])
		if err != nil {
			return err
		}
		from := configedit.Index(steps, args[1])
		if from < 0 {
			return &config.Error{Msg: fmt.Sprintf("kind '%s' has no step for backend '%s'", args[0], args[1])}
		}
		to, err := strconv.Atoi(args[2])
		if err != nil || to < 1 || to > len(steps) {
			return &config.Error{Msg: fmt.Sprintf("position must be a number from 1 to %d", len(steps))}
		}
		return s.SetRoute(l, args[0], configedit.Move(steps, from, to-1))
	})

	reset := edit("reset KIND", "drop the layer's own route for a kind, so it inherits the one below", 1, "KIND", func(s *configedit.Set, l *configedit.Layer, args []string) error {
		if !l.ClearRoute(args[0]) {
			return &config.Error{Msg: fmt.Sprintf("the %s config does not set a route for '%s'", l.Name, args[0])}
		}
		return nil
	})

	route.AddCommand(show, set, add, remove, move, reset)
	return route
}

func cmdRouteShow(cwd string, args []string) (int, error) {
	s, err := openSet(cwd, false)
	if err != nil {
		return 0, err
	}
	cfg, err := s.Effective()
	if err != nil {
		return 0, err
	}
	kinds := cfg.Obj("kinds")
	names := kinds.Keys()
	if len(args) == 1 {
		if kinds.Obj(args[0]) == nil {
			return 0, &config.Error{Msg: fmt.Sprintf("unknown kind '%s' (see `openroute kinds`)", args[0])}
		}
		names = args
	}
	w := tabwriter.NewWriter(Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "KIND\tMODE\tFROM\tROUTE")
	for _, n := range names {
		k := kinds.Obj(n)
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", n, k.Str("mode"), s.RouteSource(n), routeSpec(configedit.Steps(k.Val("route"))))
	}
	return 0, w.Flush()
}

func cmdRouteEdit(cwd string, project bool, kind string, f func(s *configedit.Set, l *configedit.Layer) error) (int, error) {
	s, err := openSet(cwd, project)
	if err != nil {
		return 0, err
	}
	l, err := s.Layer(project)
	if err != nil {
		return 0, err
	}
	if err := f(s, l); err != nil {
		return 0, err
	}
	if _, err := s.Save(l); err != nil {
		return 0, err
	}
	cfg, err := s.Effective()
	if err != nil {
		return 0, err
	}
	out("Saved %s.", tilde(l.Path))
	out("%s (%s): %s", kind, s.RouteSource(kind), routeSpec(configedit.Steps(cfg.Obj("kinds").Obj(kind).Val("route"))))
	if !project && s.RouteSource(kind) == "project" {
		out("Note: this project's config sets its own route for %s, so the global change does not apply here.", kind)
	}
	return 0, nil
}
