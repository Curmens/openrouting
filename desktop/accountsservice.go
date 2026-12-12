package main

import (
	"context"
	"fmt"
	"time"

	"openrouting/internal/accounts"
	"openrouting/internal/config"
	"openrouting/internal/configedit"
	"openrouting/internal/ojson"
	"openrouting/internal/projects"
)

type AccountRow struct {
	Name, CLI, Login, Source, Description, Extends string
	Kinds                                          []string
	CanSignIn, Removable                           bool
}

type CLIChoice struct{ Name, DefaultDir string }

type AccountsView struct {
	Accounts                         []AccountRow
	CLIs                             []CLIChoice
	Kinds                            []string
	Project, GlobalPath, ProjectPath string
}

type AccountStatus struct {
	State, Detail string
	SignedIn      bool
}

type AddRequest struct {
	CLI, Name, Dir, Description, Model string
	Kinds                              []string
	Project                            bool
}

type TestResult struct {
	Backend, Model, Outcome, Status, Reason string
	Seconds                                 float64
	Tokens                                  int64
	Code                                    int
}

type AccountsService struct{}

func openSet(root string, writeProject bool) (*configedit.Set, string, error) {
	if root == "" {
		s, err := configedit.Open("")
		return s, "", err
	}
	p, err := projects.Resolve(root, writeProject)
	if err != nil {
		return nil, "", err
	}
	s, err := configedit.Open(p.ConfigPath())
	return s, p.Name, err
}

func (svc *AccountsService) List(root string) (AccountsView, error) {
	s, projectName, err := openSet(root, false)
	if err != nil {
		return AccountsView{}, err
	}
	return accountsView(s, projectName)
}

func accountsView(s *configedit.Set, projectName string) (AccountsView, error) {
	cfg, err := s.Effective()
	if err != nil {
		return AccountsView{}, err
	}
	accts := accounts.List(cfg)
	clis := accounts.MultiCLIs()
	view := AccountsView{
		Accounts:   make([]AccountRow, 0, len(accts)),
		CLIs:       make([]CLIChoice, 0, len(clis)),
		Kinds:      append([]string{}, cfg.Obj("kinds").Keys()...),
		Project:    projectName,
		GlobalPath: s.Global.Path,
	}
	if s.Project != nil {
		view.ProjectPath = s.Project.Path
	}
	for _, ac := range accts {
		source := s.BackendSource(ac.Name)
		row := AccountRow{
			Name: ac.Name, Login: ac.Location(), Source: source,
			Description: ac.Description, Extends: ac.Extends,
			Kinds: append([]string{}, ac.Kinds...), Removable: source == "global" || source == "project",
		}
		if ac.CLI != nil {
			row.CLI = ac.CLI.Name
			row.CanSignIn = len(ac.CLI.Login) > 0
		}
		view.Accounts = append(view.Accounts, row)
	}
	for _, name := range clis {
		view.CLIs = append(view.CLIs, CLIChoice{Name: name, DefaultDir: accounts.CLIByName(name).DefaultDir})
	}
	return view, nil
}

func (svc *AccountsService) Statuses(root string) (map[string]AccountStatus, error) {
	s, _, err := openSet(root, false)
	if err != nil {
		return nil, err
	}
	cfg, err := s.Effective()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	statuses := accounts.CheckAll(ctx, cfg, accounts.List(cfg))
	result := make(map[string]AccountStatus, len(statuses))
	for name, st := range statuses {
		result[name] = AccountStatus{State: st.State, Detail: st.Detail, SignedIn: st.SignedIn}
	}
	return result, nil
}

func (svc *AccountsService) Add(root string, req AddRequest) (AccountsView, error) {
	s, projectName, err := openSet(root, req.Project)
	if err != nil {
		return AccountsView{}, err
	}
	l, err := s.Layer(req.Project)
	if err != nil {
		return AccountsView{}, err
	}
	ac, err := accounts.Add(s, l, accounts.AddSpec{
		CLI: req.CLI, Name: req.Name, Dir: req.Dir, Description: req.Description,
		Kinds: req.Kinds, Model: req.Model,
	})
	if err != nil {
		return AccountsView{}, err
	}
	if _, err := s.Save(l); err != nil {
		return AccountsView{}, err
	}
	if err := accounts.Prepare(ac); err != nil {
		return AccountsView{}, fmt.Errorf("saved, but could not prepare %s: %w", ac.Dir, err)
	}
	return accountsView(s, projectName)
}

func (svc *AccountsService) Remove(root, name string, project bool) (AccountsView, error) {
	s, projectName, err := openSet(root, false)
	if err != nil {
		return AccountsView{}, err
	}
	l, err := s.Layer(project)
	if err != nil {
		return AccountsView{}, err
	}
	if !l.HasBackend(name) {
		switch src := s.BackendSource(name); {
		case src == "built-in":
			return AccountsView{}, &config.Error{Msg: fmt.Sprintf("backend '%s' is built in and cannot be removed", name)}
		case src == "project" && !project:
			return AccountsView{}, &config.Error{Msg: fmt.Sprintf("backend '%s' is in the project config; remove it from there", name)}
		case src == "global" && project:
			return AccountsView{}, &config.Error{Msg: fmt.Sprintf("backend '%s' is in the global config; remove it from there", name)}
		case src == "":
			return AccountsView{}, &config.Error{Msg: fmt.Sprintf("unknown backend '%s'", name)}
		}
	}
	if _, err := l.RemoveBackend(name); err != nil {
		return AccountsView{}, err
	}
	if _, err := s.Save(l); err != nil {
		return AccountsView{}, err
	}
	return accountsView(s, projectName)
}

func (svc *AccountsService) Test(root, name, model string) (TestResult, error) {
	s, _, err := openSet(root, false)
	if err != nil {
		return TestResult{}, err
	}
	cfg, err := s.Effective()
	if err != nil {
		return TestResult{}, err
	}
	if _, ok := accounts.Find(accounts.List(cfg), name); !ok {
		return TestResult{}, &config.Error{Msg: fmt.Sprintf("unknown backend '%s'", name)}
	}
	var override *string
	if model != "" {
		override = &model
	}
	at, err := accounts.Test(cfg, name, override, 120)
	if err != nil {
		return TestResult{}, err
	}
	tokens, _ := ojson.Int(at.Tokens.Val("total"))
	result := TestResult{
		Backend: at.Backend, Outcome: at.Outcome, Status: at.Status,
		Reason: at.Reason, Seconds: at.Seconds, Tokens: tokens, Code: accounts.ExitCode(at),
	}
	if at.Model != nil {
		result.Model = *at.Model
	}
	return result, nil
}
