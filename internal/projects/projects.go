// Package projects keeps per-project knowledge centrally so projects never share memory.
//
// Layout under ~/.openrouting/projects/<project-id>/:
//
//	project.json   id, name, remote, known roots
//	knowledge.md   curated facts: stack, conventions, commands, pitfalls (edit freely)
//	memory.md      dated notes added with `openroute remember`
//	config.json    optional per-project config overrides
//	runs.jsonl     one line per routed run (backend, kind, status, tokens)
//
// The project id comes from the git remote (so clones and worktrees of one repo
// share knowledge), else from the repo or directory path.
package projects

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"openrouting/internal/config"
	"openrouting/internal/ojson"
	"openrouting/internal/py"
	"openrouting/internal/sh"
)

// KnowledgeTemplate is written to knowledge.md for a new project; {name} is filled in.
const KnowledgeTemplate = "# {name}\n" +
	"\n" +
	"<!-- Project knowledge for routed tasks. Keep it short: it is added to every\n" +
	"brief for this project, capped at limits.knowledge_bytes. Lines inside HTML\n" +
	"comments are not sent. -->\n" +
	"\n" +
	"## Stack\n" +
	"\n" +
	"## Commands\n" +
	"<!-- build / test / lint commands, e.g. `go test ./...` -->\n" +
	"\n" +
	"## Conventions\n" +
	"\n" +
	"## Pitfalls\n"

// Project is one known project.
type Project struct {
	ID     string
	Name   string
	Root   string
	Remote string // "" when there is none
	Dir    string
}

func (p *Project) KnowledgePath() string { return filepath.Join(p.Dir, "knowledge.md") }
func (p *Project) MemoryPath() string    { return filepath.Join(p.Dir, "memory.md") }
func (p *Project) ConfigPath() string    { return filepath.Join(p.Dir, "config.json") }
func (p *Project) RunsPath() string      { return filepath.Join(p.Dir, "runs.jsonl") }

// Dir is the folder that holds all projects.
func Dir() string { return filepath.Join(config.Home(), "projects") }

// ReadText reads a UTF-8 file with universal newlines, like Path.read_text.
func ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n"), nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func git(args []string, cwd string) string {
	res, err := sh.Run(append([]string{"git"}, args...), cwd, nil, 10*time.Second)
	if err != nil || res.RC != 0 {
		return ""
	}
	return py.Strip(res.Stdout)
}

var (
	gitSuffixRE = regexp.MustCompile(`\.git/?$`)
	scpRE       = regexp.MustCompile(`^[\pL\pN_.-]+@([^:/]+):(.+)$`)
	schemeRE    = regexp.MustCompile(`(?i)^[a-z+]+://`)
	userRE      = regexp.MustCompile(`^[^@/]+@`)
	portRE      = regexp.MustCompile(`:\d+/`)
	nonAlnumRE  = regexp.MustCompile(`[^A-Za-z0-9]+`)
)

// NormalizeRemote turns git@github.com:me/app.git or https://github.com/me/app into github.com/me/app.
func NormalizeRemote(url string) string {
	url = py.Strip(url)
	url = gitSuffixRE.ReplaceAllLiteralString(url, "")
	if m := scpRE.FindStringSubmatch(url); m != nil {
		return strings.ToLower(m[1] + "/" + m[2])
	}
	url = schemeRE.ReplaceAllLiteralString(url, "")
	url = userRE.ReplaceAllLiteralString(url, "")
	if loc := portRE.FindStringIndex(url); loc != nil {
		url = url[:loc[0]] + "/" + url[loc[1]:]
	}
	return strings.ToLower(strings.Trim(url, "/"))
}

// Slugify makes a filesystem-safe id of at most limit characters.
func Slugify(text string, limit int) string {
	slug := strings.ToLower(strings.Trim(nonAlnumRE.ReplaceAllLiteralString(text, "-"), "-"))
	if len(slug) > limit {
		slug = slug[:limit]
	}
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return "project"
	}
	return slug
}

func resolvePath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

func baseName(p string) string {
	if filepath.Dir(p) == p { // a volume or filesystem root
		return ""
	}
	return filepath.Base(p)
}

// Identify returns (id, name, root, remote) for the project containing cwd.
func Identify(cwd string) (id, name, root, remote string) {
	forced := os.Getenv("OPENROUTING_PROJECT")
	cwd = resolvePath(cwd)
	top := git([]string{"rev-parse", "--show-toplevel"}, cwd)
	root = cwd
	if top != "" {
		root = resolvePath(top)
	}
	if forced != "" {
		return Slugify(forced, 60), forced, root, ""
	}
	if top != "" {
		remote = git([]string{"config", "--get", "remote.origin.url"}, root)
	}
	if remote != "" {
		norm := NormalizeRemote(remote)
		name = norm[strings.LastIndex(norm, "/")+1:]
		return Slugify(norm, 60), name, root, norm
	}
	key := strings.ToLower(strings.ReplaceAll(root, `\`, "/"))
	sum := sha1.Sum([]byte(key))
	digest := hex.EncodeToString(sum[:])[:8]
	name = baseName(root)
	return Slugify(name, 40) + "-" + digest, name, root, ""
}

// Resolve finds the project for cwd; with create it records it on disk.
func Resolve(cwd string, create bool) (*Project, error) {
	pid, name, root, remote := Identify(cwd)
	pdir := filepath.Join(Dir(), pid)
	metaPath := filepath.Join(pdir, "project.json")
	meta := ojson.NewObject()
	if data, err := os.ReadFile(metaPath); err == nil {
		if v, err := ojson.Decode(data); err == nil {
			if obj, ok := v.(*ojson.Object); ok {
				meta = obj
			}
		}
	}
	pname := name
	if ojson.Truthy(meta.Val("name")) {
		pname = ojson.Str(meta.Val("name"))
	}
	project := &Project{ID: pid, Name: pname, Root: root, Remote: remote, Dir: pdir}
	if !create {
		return project, nil
	}
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		return nil, err
	}
	roots, ok := meta.Val("roots").([]any)
	if !ok {
		roots = []any{}
	}
	found := false
	for _, r := range roots {
		if r == root {
			found = true
			break
		}
	}
	if !found {
		roots = append(roots, root)
	}
	meta.Set("id", pid)
	meta.Set("name", project.Name)
	if remote != "" {
		meta.Set("remote", remote)
	} else {
		meta.Set("remote", nil)
	}
	meta.Set("roots", roots)
	meta.SetDefault("created", time.Now().Format("2006-01-02T15:04:05"))
	if err := os.WriteFile(metaPath, []byte(ojson.MarshalIndent(meta)+"\n"), 0o644); err != nil {
		return nil, err
	}
	if !exists(project.KnowledgePath()) {
		text := strings.ReplaceAll(KnowledgeTemplate, "{name}", project.Name)
		if err := os.WriteFile(project.KnowledgePath(), []byte(text), 0o644); err != nil {
			return nil, err
		}
	}
	return project, nil
}

// List returns the project.json of every known project, sorted by path.
func List() []*ojson.Object {
	paths, _ := filepath.Glob(filepath.Join(Dir(), "*", "project.json"))
	sort.Strings(paths)
	var out []*ojson.Object
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		v, err := ojson.Decode(data)
		if err != nil {
			continue
		}
		if obj, ok := v.(*ojson.Object); ok {
			out = append(out, obj)
		}
	}
	return out
}

// Remember appends a dated note to memory.md and returns the line written.
func Remember(p *Project, note string) (string, error) {
	note = strings.Join(py.Fields(note), " ")
	if note == "" {
		return "", errors.New("empty note")
	}
	line := "- " + time.Now().Format("2006-01-02") + ": " + note + "\n"
	f, err := os.OpenFile(p.MemoryPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(line); err != nil {
		return "", err
	}
	return py.Strip(line), nil
}

var (
	commentRE = regexp.MustCompile(`(?s)<!--.*?-->`)
	headingRE = regexp.MustCompile("^(#{1,6})[" + py.SpaceClass + "]")
	blanksRE  = regexp.MustCompile(`\n{3,}`)
)

func level(line string) int {
	if m := headingRE.FindStringSubmatch(line); m != nil {
		return len(m[1])
	}
	return 0
}

// StripComments removes HTML comments, the H1 title and headings with nothing under them.
func StripComments(text string) string {
	text = commentRE.ReplaceAllLiteralString(text, "")
	lines := py.SplitLines(text)
	for i, ln := range lines {
		lines[i] = py.RStrip(ln)
	}
	var kept []string
	for i, ln := range lines {
		lvl := level(ln)
		if lvl == 1 {
			continue
		}
		if lvl > 0 {
			nxt := ""
			for _, l := range lines[i+1:] {
				if py.Strip(l) != "" {
					nxt = l
					break
				}
			}
			if nxt == "" || (level(nxt) > 0 && level(nxt) <= lvl) {
				continue
			}
		}
		kept = append(kept, ln)
	}
	return py.Strip(blanksRE.ReplaceAllLiteralString(strings.Join(kept, "\n"), "\n\n"))
}

// KnowledgeBlock is the knowledge plus recent memory notes, trimmed to maxBytes; "" if there is none.
func KnowledgeBlock(p *Project, maxBytes int64, notes int) string {
	body := ""
	if text, err := ReadText(p.KnowledgePath()); err == nil {
		body = StripComments(text)
	}
	var recent []string
	if notes > 0 {
		if text, err := ReadText(p.MemoryPath()); err == nil {
			for _, l := range py.SplitLines(text) {
				if py.Strip(l) != "" {
					recent = append(recent, l)
				}
			}
			if len(recent) > notes {
				recent = recent[len(recent)-notes:]
			}
		}
	}
	if body == "" && len(recent) == 0 {
		return ""
	}
	text := "## Project knowledge: " + p.Name + "\n\n"
	if body != "" {
		text += body + "\n"
	}
	if len(recent) > 0 {
		text += "\n### Recent notes\n" + strings.Join(recent, "\n") + "\n"
	}
	if int64(len(text)) > maxBytes {
		n := maxBytes - 60
		if n < 0 {
			n = 0
		}
		cut := py.DecodeIgnore([]byte(text[:n]))
		if i := strings.LastIndex(cut, "\n"); i >= 0 {
			cut = cut[:i]
		}
		text = cut + "\n[... project knowledge trimmed to limits.knowledge_bytes ...]\n"
	}
	return text
}
