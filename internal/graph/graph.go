// Package graph gets code-graph context from graphify, run locally (no model, no network).
//
// On first use it builds graphify-out/ at the repo root and keeps it out of git
// through .git/info/exclude; later runs refresh it. A graph the repo commits is
// queried as it is and never rewritten. Any failure returns "" with a reason, so
// the brief simply goes without graph context.
package graph

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"openrouting/internal/projects"
	"openrouting/internal/py"
	"openrouting/internal/sh"
)

// Header starts the graph section of the prompt.
const Header = "## Code graph (partial; verify in the files)"

const longTimeout = 300 * time.Second

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Context returns (section, problem); section is "" when there is no graph context.
func Context(question, cwd string, budget int64) (string, string) {
	if py.Strip(question) == "" {
		return "", "no question for the graph query"
	}
	exe, err := exec.LookPath("graphify")
	if err != nil {
		return "", "graphify is not installed (pip install graphifyy)"
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return "", "git is not installed"
	}
	top, err := sh.Run([]string{git, "rev-parse", "--show-toplevel"}, cwd, nil, 30*time.Second)
	if err != nil || top.RC != 0 || py.Strip(top.Stdout) == "" {
		return "", "not inside a Git repo"
	}
	root := filepath.FromSlash(py.Strip(top.Stdout))
	env := append(os.Environ(), "GRAPHIFY_BACKEND=none") // never call an LLM

	section, problem, err := query(exe, git, root, env, question, budget)
	if err != nil {
		if errors.Is(err, sh.ErrTimeout) {
			return "", "graphify timed out"
		}
		return "", fmt.Sprintf("graphify could not run: %v", err)
	}
	return section, problem
}

func query(exe, git, root string, env []string, question string, budget int64) (string, string, error) {
	tracked, err := sh.Run([]string{git, "ls-files", "--error-unmatch", "graphify-out/graph.json"}, root, env, 30*time.Second)
	if err != nil {
		return "", "", err
	}
	if tracked.RC != 0 {
		exRes, err := sh.Run([]string{git, "rev-parse", "--git-path", "info/exclude"}, root, env, 30*time.Second)
		if err != nil {
			return "", "", err
		}
		if ex := py.Strip(exRes.Stdout); ex != "" {
			exPath := filepath.FromSlash(ex)
			if !filepath.IsAbs(exPath) {
				exPath = filepath.Join(root, exPath)
			}
			if err := os.MkdirAll(filepath.Dir(exPath), 0o755); err != nil {
				return "", "", err
			}
			var lines []string
			if text, err := projects.ReadText(exPath); err == nil {
				lines = py.SplitLines(text)
			}
			present := false
			for _, l := range lines {
				if l == "graphify-out/" {
					present = true
					break
				}
			}
			if !present {
				prefix := ""
				if len(lines) > 0 && lines[len(lines)-1] != "" {
					prefix = "\n"
				}
				f, err := os.OpenFile(exPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
				if err != nil {
					return "", "", err
				}
				_, err = f.WriteString(prefix + "graphify-out/\n")
				f.Close()
				if err != nil {
					return "", "", err
				}
			}
		}
		if exists(filepath.Join(root, "graphify-out", "graph.json")) {
			if _, err := sh.Run([]string{exe, "update", "."}, root, env, longTimeout); err != nil {
				return "", "", err // a stale graph is still usable, but a failed run is not
			}
		} else {
			built, err := sh.Run([]string{exe, "extract", ".", "--code-only"}, root, env, longTimeout)
			if err != nil {
				return "", "", err
			}
			if built.RC != 0 {
				return "", "graph build failed", nil
			}
		}
	}
	q, err := sh.Run([]string{exe, "query", question, "--budget", strconv.FormatInt(budget, 10)}, root, env, 120*time.Second)
	if err != nil {
		return "", "", err
	}
	if q.RC != 0 {
		return "", "graphify query failed", nil
	}
	out := py.Strip(q.Stdout)
	if out == "" {
		return "", "graphify query returned nothing", nil
	}
	return Header + "\n\n" + out + "\n", "", nil
}

// QuestionFromBrief is the text of the brief's Task: line.
func QuestionFromBrief(brief string) string {
	for _, line := range py.SplitLines(brief) {
		if strings.HasPrefix(strings.ToLower(py.Strip(line)), "task:") {
			_, after, _ := strings.Cut(line, ":")
			return py.Strip(after)
		}
	}
	return ""
}
