package main

import (
	"fmt"

	"openrouting/internal/config"
	"openrouting/internal/configedit"
	"openrouting/internal/ojson"
)

type RouteStep struct {
	Backend, Model, Agent, Text string
	Env                         bool
}

type RouteKind struct {
	Name, Mode, Description, Source string
	Steps                           []RouteStep
	GlobalSets, ProjectSets         bool
}

type RoutesView struct {
	Kinds    []RouteKind
	Backends []string
	Project  string
}

type StepEdit struct {
	From           int
	Backend, Model string
}

type RoutesService struct{}

func (svc *RoutesService) List(root string) (RoutesView, error) {
	s, projectName, err := openSet(root, false)
	if err != nil {
		return RoutesView{}, err
	}
	return routesView(s, projectName)
}

func routesView(s *configedit.Set, projectName string) (RoutesView, error) {
	cfg, err := s.Effective()
	if err != nil {
		return RoutesView{}, err
	}
	kinds := cfg.Obj("kinds")
	view := RoutesView{
		Kinds:    make([]RouteKind, 0, kinds.Len()),
		Backends: append([]string{}, cfg.Obj("backends").Keys()...),
		Project:  projectName,
	}
	for _, name := range kinds.Keys() {
		k := kinds.Obj(name)
		view.Kinds = append(view.Kinds, RouteKind{
			Name:        name,
			Mode:        k.Str("mode"),
			Description: k.Str("description"),
			Source:      s.RouteSource(name),
			Steps:       routeSteps(configedit.Steps(k.Val("route"))),
			GlobalSets:  s.Global.SetsRoute(name),
			ProjectSets: s.Project != nil && s.Project.SetsRoute(name),
		})
	}
	return view, nil
}

func routeSteps(steps []*ojson.Object) []RouteStep {
	out := make([]RouteStep, 0, len(steps))
	for _, step := range steps {
		out = append(out, RouteStep{
			Backend: step.Str("backend"),
			Model:   step.Str("model"),
			Agent:   step.Str("agent"),
			Text:    configedit.StepString(step),
			Env:     step.Obj("env").Len() > 0,
		})
	}
	return out
}

func (svc *RoutesService) LayerRoute(root, kind string, project bool) ([]RouteStep, error) {
	s, _, err := openSet(root, false)
	if err != nil {
		return nil, err
	}
	l, err := s.Layer(project)
	if err != nil {
		return nil, err
	}
	steps, err := s.Route(l, kind)
	if err != nil {
		return nil, err
	}
	return routeSteps(steps), nil
}

func (svc *RoutesService) Save(root, kind string, project bool, steps []StepEdit) (RoutesView, error) {
	s, projectName, err := openSet(root, project)
	if err != nil {
		return RoutesView{}, err
	}
	l, err := s.Layer(project)
	if err != nil {
		return RoutesView{}, err
	}
	current, err := s.Route(l, kind)
	if err != nil {
		return RoutesView{}, err
	}
	edited := make([]*ojson.Object, 0, len(steps))
	for i, edit := range steps {
		if !configedit.ValidName(edit.Backend) {
			return RoutesView{}, &config.Error{Msg: fmt.Sprintf("bad step %d: invalid backend name '%s'", i+1, edit.Backend)}
		}
		if edit.From < -1 || edit.From >= len(current) {
			return RoutesView{}, &config.Error{Msg: fmt.Sprintf("bad step %d: step index %d out of range", i+1, edit.From)}
		}
		var step *ojson.Object
		if edit.From == -1 {
			step = ojson.NewObject()
		} else {
			step = ojson.Clone(current[edit.From]).(*ojson.Object)
		}
		step.Set("backend", edit.Backend)
		if edit.Model == "" {
			step.Delete("model")
		} else {
			step.Set("model", edit.Model)
		}
		edited = append(edited, step)
	}
	if err := s.SetRoute(l, kind, edited); err != nil {
		return RoutesView{}, err
	}
	if _, err := s.Save(l); err != nil {
		return RoutesView{}, err
	}
	return routesView(s, projectName)
}

func (svc *RoutesService) Reset(root, kind string, project bool) (RoutesView, error) {
	s, projectName, err := openSet(root, project)
	if err != nil {
		return RoutesView{}, err
	}
	l, err := s.Layer(project)
	if err != nil {
		return RoutesView{}, err
	}
	if !l.ClearRoute(kind) {
		return RoutesView{}, &config.Error{Msg: fmt.Sprintf("the %s config does not set a route for '%s'", l.Name, kind)}
	}
	if _, err := s.Save(l); err != nil {
		return RoutesView{}, err
	}
	return routesView(s, projectName)
}
