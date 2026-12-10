// Package configedit changes openroute's config files in place: the global
// ~/.openrouting/config.json and a project's config.json. Key order and "$"
// comment keys survive; a save is refused when the result would not load.
package configedit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"openrouting/internal/config"
	"openrouting/internal/ojson"
)

// KeepBackups is how many <file>.bak-<stamp> copies a save keeps.
const KeepBackups = 5

// Layer is one config file.
type Layer struct {
	Name string // "global" or "project"
	Path string
	Obj  *ojson.Object
}

// Set is the global layer and the project's layer, as one project sees them.
type Set struct {
	Global  *Layer
	Project *Layer // nil when there is no project
}

// Open reads the global config and, when projectConfig is not "", the project's.
// A missing file is an empty layer.
func Open(projectConfig string) (*Set, error) {
	g, err := config.ReadJSON(config.GlobalPath())
	if err != nil {
		return nil, err
	}
	s := &Set{Global: &Layer{Name: "global", Path: config.GlobalPath(), Obj: g}}
	if projectConfig != "" {
		p, err := config.ReadJSON(projectConfig)
		if err != nil {
			return nil, err
		}
		s.Project = &Layer{Name: "project", Path: projectConfig, Obj: p}
	}
	return s, nil
}

// Layer is the project layer when project is true, else the global layer.
func (s *Set) Layer(project bool) (*Layer, error) {
	if !project {
		return s.Global, nil
	}
	if s.Project == nil {
		return nil, &config.Error{Msg: "there is no project here to hold a project config"}
	}
	return s.Project, nil
}

// upTo is the layer objects from the global one up to and including l.
func (s *Set) upTo(l *Layer) []*ojson.Object {
	out := []*ojson.Object{s.Global.Obj}
	if s.Project != nil && l != s.Global {
		out = append(out, s.Project.Obj)
	}
	return out
}

// Effective is the merged, resolved and validated config the project gets.
func (s *Set) Effective() (*ojson.Object, error) {
	var top *Layer = s.Global
	if s.Project != nil {
		top = s.Project
	}
	return config.Build(s.upTo(top)...)
}

// Merged is the project's config merged, with "extends" resolved where it can
// be, but not validated: what an edit looks at when the config does not load
// yet (the edit may be what repairs it; Save still checks the result).
func (s *Set) Merged() *ojson.Object {
	var top *Layer = s.Global
	if s.Project != nil {
		top = s.Project
	}
	cfg := config.Defaults()
	for _, l := range s.upTo(top) {
		cfg = config.DeepMerge(cfg, l)
	}
	if b := cfg.Obj("backends"); b != nil {
		if resolved, err := config.ResolveExtends(b); err == nil {
			cfg.Set("backends", resolved)
		}
	}
	return cfg
}

// Check validates the global layer on its own (what projects without their own
// config get) and, when there is a project, the project's full config.
func (s *Set) Check() error {
	if _, err := config.Build(s.Global.Obj); err != nil {
		return &config.Error{Msg: "global config: " + err.Error()}
	}
	if s.Project != nil {
		if _, err := config.Build(s.Global.Obj, s.Project.Obj); err != nil {
			return &config.Error{Msg: "project config: " + err.Error()}
		}
	}
	return nil
}

// Save checks the set and writes l: first a copy of the old file to
// <path>.bak-<stamp> (the newest KeepBackups are kept), then the new file
// through a temp file and a rename, mode 0600. It returns the backup path, if any.
func (s *Set) Save(l *Layer) (string, error) {
	if err := s.Check(); err != nil {
		return "", &config.Error{Msg: "not saved: " + err.Error()}
	}
	dir := filepath.Dir(l.Path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	backup, err := Backup(l.Path)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	_, werr := tmp.WriteString(ojson.MarshalIndent(l.Obj) + "\n")
	if werr == nil {
		werr = tmp.Chmod(0o600)
	}
	if werr == nil {
		werr = tmp.Sync()
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(name, l.Path)
	}
	if werr != nil {
		os.Remove(name)
		return "", werr
	}
	return backup, nil
}

// Backup copies the file at path to <path>.bak-<time>, keeping the newest
// KeepBackups copies, and returns the copy's path ("" when there is no file).
func Backup(path string) (string, error) {
	old, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	backup := path + ".bak-" + time.Now().Format("20060102-150405.000")
	if err := os.WriteFile(backup, old, 0o600); err != nil {
		return "", err
	}
	prune(path)
	return backup, nil
}

func prune(path string) {
	old, _ := filepath.Glob(path + ".bak-*")
	sort.Strings(old)
	for len(old) > KeepBackups {
		os.Remove(old[0])
		old = old[1:]
	}
}

// ------------------------------------------------------------------ backends

func section(o *ojson.Object, key string) *ojson.Object {
	if v := o.Obj(key); v != nil {
		return v
	}
	v := ojson.NewObject()
	o.Set(key, v)
	return v
}

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidName reports whether name can be a backend name.
func ValidName(name string) bool { return nameRE.MatchString(name) }

// HasBackend reports whether the layer itself defines backend name.
func (l *Layer) HasBackend(name string) bool { return l.Obj.Obj("backends").Has(name) }

// SetBackend adds or replaces backend name in the layer.
func (l *Layer) SetBackend(name string, b *ojson.Object) { section(l.Obj, "backends").Set(name, b) }

// RemoveBackend removes backend name from the layer, and every step of the
// layer's own routes that uses it. It returns the kinds whose route changed.
// It refuses when a route would be left empty.
func (l *Layer) RemoveBackend(name string) ([]string, error) {
	if !l.HasBackend(name) {
		return nil, &config.Error{Msg: fmt.Sprintf("backend '%s' is not in %s", name, l.Path)}
	}
	var changed []string
	kinds := l.Obj.Obj("kinds")
	for _, k := range kinds.Keys() {
		kind := kinds.Obj(k)
		if kind == nil || !kind.Has("route") {
			continue
		}
		steps := Steps(kind.Val("route"))
		kept := Without(steps, name)
		if len(kept) == len(steps) {
			continue
		}
		if len(kept) == 0 {
			return nil, &config.Error{Msg: fmt.Sprintf(
				"backend '%s' is the only step of kind '%s' in %s; give that kind another backend first", name, k, l.Path)}
		}
		changed = append(changed, k)
	}
	for _, k := range changed {
		kind := kinds.Obj(k)
		kind.Set("route", toList(Without(Steps(kind.Val("route")), name)))
	}
	l.Obj.Obj("backends").Delete(name)
	return changed, nil
}

// ------------------------------------------------------------------ routes

// Steps is a route value as step objects (other entries are dropped).
func Steps(route any) []*ojson.Object {
	list, _ := route.([]any)
	out := make([]*ojson.Object, 0, len(list))
	for _, s := range list {
		if o, ok := s.(*ojson.Object); ok {
			out = append(out, o)
		}
	}
	return out
}

func toList(steps []*ojson.Object) []any {
	out := make([]any, len(steps))
	for i, s := range steps {
		out[i] = s
	}
	return out
}

// Without is steps minus every step that uses backend.
func Without(steps []*ojson.Object, backend string) []*ojson.Object {
	var out []*ojson.Object
	for _, s := range steps {
		if ojson.Str(s.Val("backend")) != backend {
			out = append(out, s)
		}
	}
	return out
}

// Index is the position of the first step that uses backend, or -1.
func Index(steps []*ojson.Object, backend string) int {
	for i, s := range steps {
		if ojson.Str(s.Val("backend")) == backend {
			return i
		}
	}
	return -1
}

// ParseStep turns "backend" or "backend:model" into a route step.
func ParseStep(spec string) (*ojson.Object, error) {
	name, model, hasModel := strings.Cut(strings.TrimSpace(spec), ":")
	if !ValidName(name) || (hasModel && model == "") {
		return nil, &config.Error{Msg: fmt.Sprintf("bad route step '%s': use BACKEND or BACKEND:MODEL", spec)}
	}
	step := ojson.NewObject()
	step.Set("backend", name)
	if hasModel {
		step.Set("model", model)
	}
	return step, nil
}

// StepString is "backend" or "backend:model", the form ParseStep reads.
func StepString(step *ojson.Object) string {
	s := ojson.Str(step.Val("backend"))
	if ojson.Truthy(step.Val("model")) {
		s += ":" + ojson.Str(step.Val("model"))
	}
	return s
}

// SetsRoute reports whether layer l sets the route of kind.
func (l *Layer) SetsRoute(kind string) bool {
	k := l.Obj.Obj("kinds").Obj(kind)
	return k != nil && k.Has("route")
}

// Route is the route of kind as layer l would leave it: the layer's own route
// when it sets one, else the route it inherits. The steps are copies.
func (s *Set) Route(l *Layer, kind string) ([]*ojson.Object, error) {
	var src any
	if l.SetsRoute(kind) {
		src = l.Obj.Obj("kinds").Obj(kind).Val("route")
	} else {
		below := []*ojson.Object{}
		if l != s.Global {
			below = append(below, s.Global.Obj)
		}
		cfg := config.Defaults()
		for _, b := range below {
			cfg = config.DeepMerge(cfg, b)
		}
		k := cfg.Obj("kinds").Obj(kind)
		if k == nil {
			return nil, unknownKind(kind)
		}
		src = k.Val("route")
	}
	out := Steps(ojson.Clone(src))
	return out, nil
}

// SetRoute makes layer l set the route of kind to steps. The kind must exist.
func (s *Set) SetRoute(l *Layer, kind string, steps []*ojson.Object) error {
	if !s.HasKind(kind) {
		return unknownKind(kind)
	}
	if len(steps) == 0 {
		return &config.Error{Msg: fmt.Sprintf("kind '%s' needs at least one route step", kind)}
	}
	section(section(l.Obj, "kinds"), kind).Set("route", toList(steps))
	return nil
}

// ClearRoute removes layer l's own route for kind, so it inherits the one below.
func (l *Layer) ClearRoute(kind string) bool {
	k := l.Obj.Obj("kinds").Obj(kind)
	if k == nil || !k.Delete("route") {
		return false
	}
	if k.Len() == 0 {
		l.Obj.Obj("kinds").Delete(kind)
	}
	return true
}

// HasKind reports whether any layer or the defaults define kind.
func (s *Set) HasKind(kind string) bool {
	cfg := config.DeepMerge(config.Defaults(), s.Global.Obj)
	if s.Project != nil {
		cfg = config.DeepMerge(cfg, s.Project.Obj)
	}
	return cfg.Obj("kinds").Obj(kind) != nil
}

// RouteSource names where the route of kind comes from: "project", "global" or "built-in".
func (s *Set) RouteSource(kind string) string {
	if s.Project != nil && s.Project.SetsRoute(kind) {
		return "project"
	}
	if s.Global.SetsRoute(kind) {
		return "global"
	}
	return "built-in"
}

// BackendSource names where backend name is defined: "project", "global", "built-in" or "".
func (s *Set) BackendSource(name string) string {
	switch {
	case s.Project != nil && s.Project.HasBackend(name):
		return "project"
	case s.Global.HasBackend(name):
		return "global"
	case config.Defaults().Obj("backends").Has(name):
		return "built-in"
	}
	return ""
}

func unknownKind(kind string) error {
	return &config.Error{Msg: fmt.Sprintf("unknown kind '%s' (see `openroute kinds`)", kind)}
}

// Move moves the step at from to position to (both 0-based) and returns the new slice.
func Move(steps []*ojson.Object, from, to int) []*ojson.Object {
	if from < 0 || from >= len(steps) || to < 0 || to >= len(steps) || from == to {
		return steps
	}
	out := append([]*ojson.Object(nil), steps...)
	s := out[from]
	out = append(out[:from], out[from+1:]...)
	out = append(out[:to], append([]*ojson.Object{s}, out[to:]...)...)
	return out
}

// Insert puts step at position at (0-based; past the end appends).
func Insert(steps []*ojson.Object, step *ojson.Object, at int) []*ojson.Object {
	if at < 0 || at > len(steps) {
		at = len(steps)
	}
	out := append([]*ojson.Object(nil), steps[:at]...)
	out = append(out, step)
	return append(out, steps[at:]...)
}
