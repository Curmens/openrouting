package accounts

import (
	"fmt"
	"path/filepath"
	"strings"

	"openrouting/internal/config"
	"openrouting/internal/configedit"
	"openrouting/internal/ojson"
	"openrouting/internal/runner"
)

// AddSpec describes a new account.
type AddSpec struct {
	CLI         string   // claude or codex
	Name        string   // new backend name
	Dir         string   // login folder; "" = ~/.<name>
	Description string   // "" = a generated one
	Kinds       []string // kinds whose route gets the account as a last step ("all" = every kind)
	Model       string   // model for those steps ("" = the CLI's default)
}

func usage(format string, a ...any) error { return &config.Error{Msg: fmt.Sprintf(format, a...)} }

// MultiCLIs is the names of the CLIs that can hold several accounts.
func MultiCLIs() []string {
	var out []string
	for _, c := range CLIs {
		if c.Multi() {
			out = append(out, c.Name)
		}
	}
	return out
}

// Add puts a backend for a new account in layer l, extending the CLI's
// built-in backend with its own login folder, and appends it to the routes of
// spec.Kinds in l. It does not save; call Prepare after a successful save.
func Add(s *configedit.Set, l *configedit.Layer, spec AddSpec) (Account, error) {
	cli := CLIByName(spec.CLI)
	if cli == nil {
		return Account{}, usage("unknown CLI '%s' (choose from %s)", spec.CLI, strings.Join(MultiCLIs(), ", "))
	}
	if !cli.Multi() {
		return Account{}, usage("%s: %s", cli.Name, cli.Note)
	}
	if !configedit.ValidName(spec.Name) {
		return Account{}, usage("bad account name '%s': use letters, digits, '.', '_' and '-'", spec.Name)
	}
	// Merged, not Effective: adding the account may be what makes a broken
	// config load again (a route naming it); Save checks the result.
	cfg := s.Merged()
	if cfg.Obj("backends").Has(spec.Name) {
		return Account{}, usage("backend '%s' already exists (%s)", spec.Name, s.BackendSource(spec.Name))
	}
	dir := spec.Dir
	if dir == "" {
		dir = "~/." + spec.Name
	}
	a := Account{Name: spec.Name, CLI: cli, Dir: dir, Extends: cli.Base}
	if same(dir, cli.DefaultDir) {
		return Account{}, usage("%s is %s's default login; pick another folder", dir, cli.Name)
	}
	for _, other := range List(cfg) {
		if other.Key() == a.Key() {
			return Account{}, usage("%s is already the login folder of backend '%s'", dir, other.Name)
		}
	}
	kinds := spec.Kinds
	if len(kinds) == 1 && kinds[0] == "all" {
		kinds = cfg.Obj("kinds").Keys()
	}
	for _, k := range kinds {
		if !s.HasKind(k) {
			return Account{}, usage("unknown kind '%s' (see `openroute kinds`)", k)
		}
	}
	a.Description = spec.Description
	if a.Description == "" {
		a.Description = fmt.Sprintf("%s account, login in %s", cli.Name, dir)
	}
	b := ojson.NewObject()
	b.Set("description", a.Description)
	b.Set("extends", cli.Base)
	env := ojson.NewObject()
	env.Set(cli.DirEnv, dir)
	b.Set("env", env)
	l.SetBackend(spec.Name, b)
	for _, k := range kinds {
		steps, err := s.Route(l, k)
		if err != nil {
			return Account{}, err
		}
		step := ojson.NewObject()
		step.Set("backend", spec.Name)
		if spec.Model != "" {
			step.Set("model", spec.Model)
		}
		if err := s.SetRoute(l, k, append(steps, step)); err != nil {
			return Account{}, err
		}
		a.Kinds = append(a.Kinds, k)
	}
	return a, nil
}

func same(a, b string) bool {
	return filepath.Clean(runner.ExpandHome(a)) == filepath.Clean(runner.ExpandHome(b))
}
