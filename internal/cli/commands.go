package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// noArgs refuses positional arguments.
func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unrecognized arguments: %s", strings.Join(args, " "))
	}
	return nil
}

// commands builds the subcommands; each calls the cmdX function that does the work.
func (a *app) commands() []*cobra.Command {
	simple := func(use, short string, f func(cwd string) (int, error)) *cobra.Command {
		return &cobra.Command{
			Use: use, Short: short, Args: noArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				return a.do(func() (int, error) { return f(a.cwd()) })
			},
		}
	}

	var force bool
	initCmd := &cobra.Command{
		Use: "init", Short: "write a starter global config and register this project", Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.do(func() (int, error) { return cmdInit(a.cwd(), force) })
		},
	}
	initCmd.Flags().BoolVar(&force, "force", false, "overwrite an existing global config")

	var defaults bool
	configCmd := &cobra.Command{
		Use: "config", Short: "print the effective config for this project", Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.do(func() (int, error) { return cmdConfig(a.cwd(), defaults) })
		},
	}
	configCmd.Flags().BoolVar(&defaults, "defaults", false, "print the built-in defaults instead")

	var all bool
	statsCmd := &cobra.Command{
		Use: "stats", Short: "runs, outcomes and tokens per backend", Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.do(func() (int, error) { return cmdStats(a.cwd(), all) })
		},
	}
	statsCmd.Flags().BoolVar(&all, "all", false, "all projects")

	projectCmd := &cobra.Command{
		Use: "project [show|path|list]", Short: "show this project's id and knowledge folder",
		ValidArgs: []string{"show", "path", "list"},
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return fmt.Errorf("unrecognized arguments: %s", strings.Join(args[1:], " "))
			}
			if len(args) == 1 && !contains([]string{"show", "path", "list"}, args[0]) {
				return fmt.Errorf("invalid action %q (choose from show, path, list)", args[0])
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			action := "show"
			if len(args) == 1 {
				action = args[0]
			}
			return a.do(func() (int, error) { return cmdProject(a.cwd(), action) })
		},
	}

	rememberCmd := &cobra.Command{
		Use: "remember text...", Short: "add a dated note to this project's memory",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return fmt.Errorf("the following arguments are required: text")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.do(func() (int, error) { return cmdRemember(a.cwd(), args) })
		},
	}

	var backend, model string
	var dryRun, noKnow, noGraph bool
	runCmd := &cobra.Command{
		Use:   "run [flags] kind [brief]",
		Short: "route a brief to a backend",
		Long: "Route a brief to the first available backend in the kind's route.\n\n" +
			"The brief is the BRIEF argument (text, or a file path), or stdin when it is missing or \"-\".\n" +
			"Exit codes: 0 done, 2 bad brief or usage, 3 no STATUS report, 4 no backend available,\n" +
			"124 time limit, 130 interrupted.",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return fmt.Errorf("the following arguments are required: kind")
			}
			if len(args) > 2 {
				return fmt.Errorf("unrecognized arguments: %s", strings.Join(args[2:], " "))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			ra := runArgs{kind: args[0], dryRun: dryRun, noKnow: noKnow, noGraph: noGraph}
			if len(args) == 2 {
				ra.brief, ra.briefGiven = args[1], true
			}
			if cmd.Flags().Changed("backend") {
				b := backend
				ra.backend = &b
			}
			if cmd.Flags().Changed("model") {
				m := model
				ra.model = &m
			}
			ttl, err := a.envInt(cmd, "ttl")
			if err != nil {
				return err
			}
			ra.ttl = ttl
			return a.do(func() (int, error) { return cmdRun(a.cwd(), ra) })
		},
	}
	f := runCmd.Flags()
	f.StringVar(&backend, "backend", "", "use only this backend")
	f.StringVar(&model, "model", "", "model for --backend (default: the route's model for it)")
	f.Int("ttl", 0, "time limit per attempt in seconds (default: limits.ttl_seconds; env OPENROUTE_TTL)")
	f.BoolVar(&dryRun, "dry-run", false, "print the assembled prompt and route without running")
	f.BoolVar(&noKnow, "no-knowledge", false, "leave out the project knowledge block")
	f.BoolVar(&noGraph, "no-graph", false, "leave out graphify context")
	a.bind("ttl", f.Lookup("ttl"))

	return []*cobra.Command{
		initCmd,
		simple("doctor", "check config, backends and graphify", cmdDoctor),
		simple("kinds", "list task kinds and their routes", cmdKinds),
		configCmd,
		runCmd,
		statsCmd,
		projectCmd,
		rememberCmd,
		simple("knowledge", "print the knowledge block sent with briefs", cmdKnowledge),
		simple("instructions", "print routing instructions for CLAUDE.md / AGENTS.md", cmdInstructions),
		a.accountCommand(),
		a.routeCommand(),
		a.tuiCommand(),
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
