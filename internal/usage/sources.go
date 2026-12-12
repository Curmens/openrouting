package usage

import (
	"io/fs"
	"path/filepath"
	"sort"

	"openrouting/internal/accounts"
	"openrouting/internal/config"
	"openrouting/internal/projects"
	"openrouting/internal/runner"
)

// Source is one account's log folder.
type Source struct{ Account, Tool, Dir string }

// Sources lists the log folders of every Claude and Codex account, including the defaults.
func Sources() []Source {
	var sources []Source
	seen := make(map[[2]string]bool)
	add := func(account, tool, dir string) {
		dir, err := filepath.Abs(runner.ExpandHome(dir))
		if err != nil {
			return
		}
		key := [2]string{tool, dir}
		if !seen[key] {
			seen[key] = true
			sources = append(sources, Source{Account: account, Tool: tool, Dir: dir})
		}
	}
	paths, _ := filepath.Glob(filepath.Join(projects.Dir(), "*", "config.json"))
	sort.Strings(paths)
	for _, path := range append([]string{""}, paths...) {
		cfg, err := config.Load(path)
		if err != nil {
			continue
		}
		for _, a := range accounts.List(cfg) {
			if a.CLI == nil || (a.CLI.Name != "claude" && a.CLI.Name != "codex") {
				continue
			}
			dir := a.Dir
			if dir == "" {
				dir = a.CLI.DefaultDir
			}
			add(a.Name, a.CLI.Name, dir)
		}
	}
	add("claude", "claude", "~/.claude")
	add("codex", "codex", "~/.codex")
	return sources
}

// Files lists the source's session log files in sorted path order.
func (s Source) Files() []string {
	var folders []string
	switch s.Tool {
	case "claude":
		folders = []string{"projects"}
	case "codex":
		folders = []string{"sessions", "archived_sessions"}
	}
	var files []string
	for _, folder := range folders {
		_ = filepath.WalkDir(filepath.Join(s.Dir, folder), func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && filepath.Ext(path) == ".jsonl" {
				files = append(files, path)
			}
			return nil
		})
	}
	sort.Strings(files)
	return files
}
