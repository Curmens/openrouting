// Package config holds the built-in defaults, the global config file and
// per-project overrides.
//
// Precedence (later wins): defaults < ~/.openrouting/config.json
// < ~/.openrouting/projects/<id>/config.json. Objects merge key by key;
// lists and scalars replace.
package config

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"openrouting/internal/ojson"
)

//go:embed defaults.json
var defaultsJSON []byte

//go:embed starter.json
var starterJSON []byte

// Error is a configuration problem the user must fix.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func mustObject(data []byte) *ojson.Object {
	v, err := ojson.Decode(data)
	if err != nil {
		panic(err)
	}
	return v.(*ojson.Object)
}

// Defaults returns a fresh copy of the built-in config.
func Defaults() *ojson.Object { return mustObject(defaultsJSON) }

// Starter returns the starter global config written by `openroute init`.
func Starter() *ojson.Object { return mustObject(starterJSON) }

// Home is OPENROUTING_HOME or ~/.openrouting.
func Home() string {
	if h := os.Getenv("OPENROUTING_HOME"); h != "" {
		return filepath.Clean(h)
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, ".openrouting")
}

// GlobalPath is the global config file.
func GlobalPath() string { return filepath.Join(Home(), "config.json") }

// DeepMerge returns base with override merged in; keys starting with "$" are skipped.
func DeepMerge(base, override *ojson.Object) *ojson.Object {
	out := ojson.Clone(base).(*ojson.Object)
	for _, key := range override.Keys() {
		if strings.HasPrefix(key, "$") {
			continue
		}
		value := override.Val(key)
		vo, vIsObj := value.(*ojson.Object)
		bo, bIsObj := out.Val(key).(*ojson.Object)
		if vIsObj && bIsObj {
			out.Set(key, DeepMerge(bo, vo))
		} else {
			out.Set(key, ojson.Clone(value))
		}
	}
	return out
}

// ReadJSON reads a JSON object; a missing file is an empty object.
func ReadJSON(path string) (*ojson.Object, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ojson.NewObject(), nil
		}
		return nil, err
	}
	v, err := ojson.Decode(data)
	if err != nil {
		return nil, &Error{fmt.Sprintf("%s is not valid JSON: %v", path, err)}
	}
	obj, ok := v.(*ojson.Object)
	if !ok {
		return nil, &Error{fmt.Sprintf("%s must hold a JSON object", path)}
	}
	return obj, nil
}

// Load merges defaults, the global config and an optional project config, then validates.
func Load(projectConfig string) (*ojson.Object, error) {
	g, err := ReadJSON(GlobalPath())
	if err != nil {
		return nil, err
	}
	layers := []*ojson.Object{g}
	if projectConfig != "" {
		p, err := ReadJSON(projectConfig)
		if err != nil {
			return nil, err
		}
		layers = append(layers, p)
	}
	return Build(layers...)
}

// Build merges the defaults and the given layers (global first, then project),
// resolves "extends" and validates: the effective config, as Load makes it.
func Build(layers ...*ojson.Object) (*ojson.Object, error) {
	cfg := Defaults()
	for _, l := range layers {
		cfg = DeepMerge(cfg, l)
	}
	if backends := cfg.Obj("backends"); backends != nil {
		resolved, err := ResolveExtends(backends)
		if err != nil {
			return nil, err
		}
		cfg.Set("backends", resolved)
	}
	if err := Validate(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// ResolveExtends builds each backend that has "extends": NAME from a copy of
// backend NAME with its own keys merged over it. Runs after all config layers are merged.
func ResolveExtends(backends *ojson.Object) (*ojson.Object, error) {
	done := map[string]any{}
	var resolve func(name string, chain []string) (any, error)
	resolve = func(name string, chain []string) (any, error) {
		if v, ok := done[name]; ok {
			return v, nil
		}
		for _, c := range chain {
			if c == name {
				loop := append(append([]string(nil), chain...), name)
				return nil, &Error{fmt.Sprintf("backend '%s': extends loop (%s)", chain[0], strings.Join(loop, " -> "))}
			}
		}
		v := backends.Val(name)
		b, isObj := v.(*ojson.Object)
		var base any
		if isObj {
			base = b.Val("extends")
		}
		if base == nil {
			done[name] = v
			return v, nil
		}
		baseName, isStr := base.(string)
		if !isStr {
			return nil, &Error{fmt.Sprintf("backend '%s': extends must be a backend name", name)}
		}
		if backends.Obj(baseName) == nil {
			return nil, &Error{fmt.Sprintf("backend '%s': extends unknown backend '%s'", name, baseName)}
		}
		parent, err := resolve(baseName, append(append([]string(nil), chain...), name))
		if err != nil {
			return nil, err
		}
		merged := DeepMerge(parent.(*ojson.Object), b)
		done[name] = merged
		return merged, nil
	}
	out := ojson.NewObject()
	for _, name := range backends.Keys() {
		v, err := resolve(name, nil)
		if err != nil {
			return nil, err
		}
		out.Set(name, v)
	}
	return out, nil
}

// Validate checks kinds and backends.
func Validate(cfg *ojson.Object) error {
	if prompt := cfg.Obj("prompt"); prompt != nil {
		if context, has := prompt.Get("context"); has && context != "small" && context != "large" {
			return &Error{"prompt.context must be small or large"}
		}
	}
	backends := cfg.Obj("backends")
	kinds := cfg.Obj("kinds")
	for _, name := range kinds.Keys() {
		kind := kinds.Obj(name)
		mode := kind.Val("mode")
		if mode != "read" && mode != "write" {
			return &Error{fmt.Sprintf("kind '%s': mode must be 'read' or 'write'", name)}
		}
		route := kind.Val("route")
		if !ojson.Truthy(route) {
			return &Error{fmt.Sprintf("kind '%s': route is empty", name)}
		}
		steps, _ := route.([]any)
		for _, s := range steps {
			step, _ := s.(*ojson.Object)
			b := step.Val("backend")
			bs, ok := b.(string)
			if !ok || !backends.Has(bs) {
				return &Error{fmt.Sprintf("kind '%s': unknown backend '%s'", name, ojson.Str(b))}
			}
			if agent, has := step.Get("agent"); has {
				if s, isStr := agent.(string); !isStr || s == "" {
					return &Error{fmt.Sprintf("kind '%s': a route step's agent must be a non-empty string", name)}
				}
				if !ojson.Truthy(backends.Obj(bs).Val("agent_args")) {
					return &Error{fmt.Sprintf("kind '%s': backend '%s' has no agent_args, so its route step cannot set agent", name, bs)}
				}
			}
			if env, has := step.Get("env"); has {
				if _, isObj := env.(*ojson.Object); !isObj {
					return &Error{fmt.Sprintf("kind '%s': a route step's env must be an object", name)}
				}
			}
		}
	}
	for _, name := range backends.Keys() {
		b := backends.Obj(name)
		if !ojson.Truthy(b.Val("command")) {
			return &Error{fmt.Sprintf("backend '%s': command is empty", name)}
		}
		via, has := b.Get("prompt_via")
		if !has {
			via = "stdin"
		}
		if via != "stdin" && via != "arg" {
			return &Error{fmt.Sprintf("backend '%s': prompt_via must be 'stdin' or 'arg'", name)}
		}
		if via == "arg" && !containsPrompt(b.Val("command")) {
			return &Error{fmt.Sprintf("backend '%s': prompt_via 'arg' needs a {prompt} entry in command", name)}
		}
	}
	return nil
}

func containsPrompt(cmd any) bool {
	switch c := cmd.(type) {
	case []any:
		for _, p := range c {
			if p == "{prompt}" {
				return true
			}
		}
	case string:
		return strings.Contains(c, "{prompt}")
	}
	return false
}
