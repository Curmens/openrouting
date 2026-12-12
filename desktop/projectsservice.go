package main

import (
	"path/filepath"

	"openrouting/internal/ledger"
	"openrouting/internal/projects"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type ProjectInfo struct {
	ID, Name, Root string
	Runs           int
}

type ProjectsService struct{}

func (ProjectsService) List() []ProjectInfo {
	base := projects.Dir()
	list := projects.List()
	infos := make([]ProjectInfo, 0, len(list))
	for _, entry := range list {
		id := entry.Str("id")
		p := projects.Project{ID: id, Name: entry.Str("name"), Dir: filepath.Join(base, id)}
		if roots := entry.List("roots"); len(roots) > 0 {
			p.Root, _ = roots[0].(string)
		}
		infos = append(infos, projectInfo(&p))
	}
	return infos
}

func (ProjectsService) OpenFolder() (*ProjectInfo, error) {
	path, err := application.Get().Dialog.OpenFile().CanChooseDirectories(true).CanChooseFiles(false).
		SetTitle("Open a project folder").PromptForSingleSelection()
	if err != nil || path == "" {
		return nil, err
	}
	p, err := projects.Resolve(path, true)
	if err != nil {
		return nil, err
	}
	info := projectInfo(p)
	return &info, nil
}

func projectInfo(p *projects.Project) ProjectInfo {
	return ProjectInfo{ID: p.ID, Name: p.Name, Root: p.Root, Runs: len(ledger.Load([]string{p.RunsPath()}))}
}
