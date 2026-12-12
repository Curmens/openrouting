// Package runner runs a brief on the backends in a kind's route, falling back
// when one is unavailable.
package runner

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"openrouting/internal/brief"
	"openrouting/internal/ojson"
	"openrouting/internal/py"
)

// DepthEnv carries the nesting depth into routed runs.
const DepthEnv = "OPENROUTING_DEPTH"

// Exit codes.
const (
	ExitUsage          = 2
	ExitNoStatus       = 3
	ExitAllUnavailable = 4
	ExitTimeout        = 124
	ExitInterrupted    = 130
)

// EchoStdoutTo, when set, receives the live echo of a text-output backend's
// stdout instead of os.Stdout (e.g. os.Stderr, to keep stdout for JSON).
var EchoStdoutTo io.Writer

// Attempt is one backend run.
type Attempt struct {
	Backend string
	Model   *string
	Outcome string // done | no_status | timeout | unavailable | missing | failed
	RC      *int
	Status  string
	Seconds float64
	Tokens  *ojson.Object
	Reason  string
	Text    string
}

func newAttempt(name string, model *string, outcome, reason string) Attempt {
	return Attempt{Backend: name, Model: model, Outcome: outcome, Reason: reason, Tokens: ojson.NewObject()}
}

func strList(v any) []string {
	var out []string
	switch l := v.(type) {
	case []any:
		for _, x := range l {
			out = append(out, ojson.Str(x))
		}
	case []string:
		out = append(out, l...)
	}
	return out
}

// BuildCommand returns the argv and the text for stdin (nil when the prompt goes in argv).
// A non-empty agent replaces the mode args with the backend's agent_args, if it has any.
func BuildCommand(backend *ojson.Object, model, mode, prompt, cwd, agent string) ([]string, *string) {
	var argv []string
	for _, part := range strList(backend.Val("command")) {
		switch part {
		case "{model_args}":
			if model != "" {
				for _, a := range strList(backend.Val("model_args")) {
					argv = append(argv, strings.ReplaceAll(a, "{model}", model))
				}
			}
		case "{mode_args}":
			if agentArgs := strList(backend.Val("agent_args")); agent != "" && len(agentArgs) > 0 {
				// The named agent carries its own permissions, so it replaces the mode's args.
				for _, a := range agentArgs {
					argv = append(argv, strings.ReplaceAll(a, "{agent}", agent))
				}
			} else {
				argv = append(argv, strList(backend.Obj("modes").Val(mode))...)
			}
		case "{prompt}":
			argv = append(argv, prompt)
		default:
			argv = append(argv, strings.ReplaceAll(part, "{cwd}", cwd))
		}
	}
	via, has := backend.Get("prompt_via")
	if !has {
		via = "stdin"
	}
	if via == "stdin" {
		p := prompt
		return argv, &p
	}
	return argv, nil
}

// CurrentDepth is the nesting depth from OPENROUTING_DEPTH; an unreadable value counts as nested.
func CurrentDepth() int {
	raw := py.Strip(os.Getenv(DepthEnv))
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(strings.ReplaceAll(raw, "_", ""))
	if err != nil {
		return 1
	}
	if n < 0 {
		return 0
	}
	return n
}

// ExitCodeOf maps a child's return code to a usable exit code (signal deaths become 128+N).
func ExitCodeOf(rc *int) int {
	if rc == nil {
		return 1
	}
	if *rc < 0 {
		return 128 - *rc
	}
	return *rc
}

// ---- process handling ----

type proc struct {
	cmd  *exec.Cmd
	done chan struct{}
	plat *platState
	mu   sync.Mutex
}

func (p *proc) wait(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-p.done:
		return true
	case <-t.C:
		return false
	}
}

func (p *proc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *proc) kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	killTree(p)
}

func (p *proc) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	closePlat(p.plat)
}

var active atomic.Pointer[proc]

// HandleSignals makes Ctrl+C and stop signals kill a running backend's tree before openroute exits.
func HandleSignals() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, stopSignals...)
	go func() {
		sig := <-ch
		if p := active.Load(); p != nil {
			p.kill()
			p.close()
		}
		code := ExitInterrupted
		if sig != os.Interrupt {
			code = 128 + signalNumber(sig)
		}
		os.Exit(code)
	}()
}

// utf8Decoder decodes a byte stream incrementally, replacing invalid bytes with U+FFFD.
type utf8Decoder struct{ pending []byte }

func (d *utf8Decoder) decode(raw []byte, final bool) string {
	data := append(d.pending, raw...)
	d.pending = nil
	var sb strings.Builder
	for i := 0; i < len(data); {
		if !final && !utf8.FullRune(data[i:]) {
			d.pending = append([]byte(nil), data[i:]...)
			break
		}
		r, size := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && size == 1 {
			sb.WriteRune(utf8.RuneError)
		} else {
			sb.Write(data[i : i+size])
		}
		i += size
	}
	return sb.String()
}

type sink struct {
	mu sync.Mutex
	sb strings.Builder
}

func (s *sink) add(t string) {
	s.mu.Lock()
	s.sb.WriteString(t)
	s.mu.Unlock()
}

func (s *sink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sb.String()
}

func pump(r *os.File, dst *sink, echo io.Writer, wg *sync.WaitGroup) {
	defer wg.Done()
	var dec utf8Decoder
	buf := make([]byte, 65536)
	for {
		n, err := r.Read(buf)
		final := err != nil
		text := dec.decode(buf[:n], final)
		if text != "" {
			dst.add(text)
			if echo != nil {
				if _, werr := io.WriteString(echo, text); werr != nil {
					echo = nil // our own output went away; keep capturing
				}
			}
		}
		if final {
			break
		}
	}
	r.Close()
}

// execute runs argv; echoes stderr (and stdout if asked) live; returns
// (rc, stdout, stderr, timedOut, startErr). The TTL covers the whole run,
// including handing over the prompt.
func execute(argv []string, stdin *string, cwd string, ttl int, env []string, echo bool) (int, string, string, bool, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = env
	outR, outW, err := os.Pipe()
	if err != nil {
		return 0, "", "", false, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return 0, "", "", false, err
	}
	cmd.Stdout = outW
	cmd.Stderr = errW
	var inR, inW *os.File
	if stdin != nil {
		inR, inW, err = os.Pipe()
		if err != nil {
			outR.Close()
			outW.Close()
			errR.Close()
			errW.Close()
			return 0, "", "", false, err
		}
		cmd.Stdin = inR
	}
	plat := prepare(cmd)
	err = cmd.Start()
	outW.Close()
	errW.Close()
	if inR != nil {
		inR.Close()
	}
	if err != nil {
		closePlat(plat)
		outR.Close()
		errR.Close()
		if inW != nil {
			inW.Close()
		}
		return 0, "", "", false, err
	}
	p := &proc{cmd: cmd, done: make(chan struct{}), plat: plat}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	active.Store(p)
	defer active.Store(nil)
	defer p.close() // kills anything still in the job

	if err := afterStart(p); err != nil {
		p.kill()
		outR.Close()
		errR.Close()
		if inW != nil {
			inW.Close()
		}
		return 0, "", "", false, err
	}

	var out, errs sink
	var wg sync.WaitGroup
	wg.Add(2)
	var echoOut io.Writer
	if echo {
		echoOut = os.Stdout
		if EchoStdoutTo != nil {
			echoOut = EchoStdoutTo
		}
	}
	go pump(outR, &out, echoOut, &wg)
	go pump(errR, &errs, os.Stderr, &wg)
	if inW != nil {
		go func() {
			_, _ = io.WriteString(inW, *stdin)
			inW.Close()
		}()
	}

	timedOut := false
	timer := time.NewTimer(time.Duration(ttl) * time.Second)
	select {
	case <-p.done:
		timer.Stop()
		p.kill() // leftovers that outlived the backend
	case <-timer.C:
		timedOut = true
		p.kill()
	}
	joined := make(chan struct{})
	go func() {
		wg.Wait()
		close(joined)
	}()
	select {
	case <-joined:
	case <-time.After(2 * time.Second):
	}
	rc := -1
	if p.exited() {
		ps := cmd.ProcessState
		if sig, ok := signalRC(ps); ok {
			rc = sig
		} else {
			rc = ps.ExitCode()
		}
	}
	return rc, out.String(), errs.String(), timedOut, nil
}

// ---- output parsing ----

var regexCache sync.Map

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;?<>=]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]`)

// StripANSI removes terminal escape sequences.
func StripANSI(s string) string {
	return ansiRE.ReplaceAllString(s, "")
}

// ParseOutput returns (resultText, tokens, backendSaysError).
func ParseOutput(backend *ojson.Object, stdout, stderr string) (string, *ojson.Object, bool) {
	tokens := ojson.NewObject()
	if backend.Val("output") == "claude-json" {
		var data any
		found := false
		lines := py.SplitLines(py.Strip(stdout))
		for i := len(lines) - 1; i >= 0; i-- {
			line := py.Strip(lines[i])
			if strings.HasPrefix(line, "{") {
				if v, err := ojson.Decode([]byte(line)); err == nil {
					data, found = v, true
					break
				}
			}
		}
		if !found {
			v, err := ojson.Decode([]byte(stdout))
			if err != nil {
				return stdout, tokens, false
			}
			data = v
		}
		obj, ok := data.(*ojson.Object)
		if !ok {
			return stdout, tokens, false
		}
		usage, _ := obj.Val("usage").(*ojson.Object)
		if usage == nil {
			usage = ojson.NewObject()
		}
		for _, kv := range [][2]string{{"input_tokens", "input"}, {"cache_creation_input_tokens", "cache_write"},
			{"cache_read_input_tokens", "cache_read"}, {"output_tokens", "output"}} {
			if n, ok := ojson.Int(usage.Val(kv[0])); ok {
				tokens.Set(kv[1], n)
			}
		}
		cost := obj.Val("total_cost_usd")
		if n, ok := ojson.Int(cost); ok {
			tokens.Set("cost_usd", n)
		} else if f, ok := ojson.Float(cost); ok {
			tokens.Set("cost_usd", py.Round(f, 4))
		}
		text := ""
		if r := obj.Val("result"); ojson.Truthy(r) {
			text = ojson.Str(r)
		}
		return text, tokens, ojson.Truthy(obj.Val("is_error"))
	}
	if pat, ok := backend.Val("usage_regex").(string); ok && pat != "" {
		var re *regexp.Regexp
		if c, ok := regexCache.Load(pat); ok {
			re = c.(*regexp.Regexp)
		} else if r, err := regexp.Compile("(?i)" + pat); err == nil {
			re = r
			regexCache.Store(pat, r)
		}
		if re != nil {
			matches := re.FindAllStringSubmatch(StripANSI(stdout+"\n"+stderr), -1)
			if len(matches) > 0 {
				last := matches[len(matches)-1]
				s := last[0]
				if len(last) > 1 {
					s = last[1]
				}
				if n, err := strconv.ParseInt(strings.ReplaceAll(py.Strip(s), ",", ""), 10, 64); err == nil {
					tokens.Set("total", n)
				}
			}
		}
	}
	return stdout, tokens, false
}

func limitHit(backend *ojson.Object, texts ...string) string {
	blob := strings.ToLower(StripANSI(strings.Join(texts, "\n")))
	for _, pat := range strList(backend.Val("limit_patterns")) {
		if strings.Contains(blob, strings.ToLower(pat)) {
			return pat
		}
	}
	return ""
}

func gitOut(cwd string, timeout time.Duration, args ...string) ([]byte, bool) {
	cmd := exec.Command("git", args...)
	cmd.Dir = cwd
	cmd.WaitDelay = 2 * time.Second
	done := make(chan struct{})
	var out []byte
	var err error
	go func() {
		out, err = cmd.Output()
		close(done)
	}()
	select {
	case <-done:
		return out, err == nil
	case <-time.After(timeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return nil, false
	}
}

// WorktreeFingerprint hashes git status, tracked diffs and untracked file contents.
// It tells whether a failed write run changed anything; ok is false when git fails.
func WorktreeFingerprint(cwd string) (string, bool) {
	st, ok1 := gitOut(cwd, 30*time.Second, "status", "--porcelain", "-z", "--untracked-files=all")
	if !ok1 {
		return "", false
	}
	df, ok2 := gitOut(cwd, 60*time.Second, "diff")
	if !ok2 {
		return "", false
	}
	dc, ok3 := gitOut(cwd, 60*time.Second, "diff", "--cached")
	if !ok3 {
		return "", false
	}
	h := sha1.New()
	for _, part := range [][]byte{st, df, dc} {
		h.Write(part)
		h.Write([]byte{0})
	}
	for _, entry := range strings.Split(string(st), "\x00") {
		if !strings.HasPrefix(entry, "?? ") {
			continue
		}
		rel := entry[3:]
		h.Write([]byte(rel + "\x00"))
		f, err := os.Open(filepath.Join(cwd, filepath.FromSlash(rel)))
		if err != nil {
			h.Write([]byte("<unreadable>"))
			continue
		}
		if _, err := io.Copy(h, f); err != nil {
			h.Write([]byte("<unreadable>"))
		}
		f.Close()
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func setEnv(env []string, key, value string) []string {
	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		same := k == key
		if runtime.GOOS == "windows" {
			same = strings.EqualFold(k, key)
		}
		if !same {
			out = append(out, kv)
		}
	}
	return append(out, key+"="+value)
}

// RunBackend runs one backend and classifies the outcome.
func RunBackend(name string, backend *ojson.Object, model *string, mode, prompt, cwd string, ttl int, agent string) Attempt {
	m := ""
	if model != nil {
		m = *model
	}
	argv, stdin := BuildCommand(backend, m, mode, prompt, cwd, agent)
	if len(argv) == 0 {
		return newAttempt(name, model, "missing", "'' not found on PATH")
	}
	exe, err := exec.LookPath(argv[0])
	if err != nil && !errors.Is(err, exec.ErrDot) {
		return newAttempt(name, model, "missing", fmt.Sprintf("'%s' not found on PATH", argv[0]))
	}
	if abs, aerr := filepath.Abs(exe); aerr == nil {
		exe = abs
	}
	argv[0] = exe
	if runtime.GOOS == "windows" {
		low := strings.ToLower(exe)
		if (strings.HasSuffix(low, ".cmd") || strings.HasSuffix(low, ".bat")) && stdin == nil {
			for _, a := range argv {
				if a == prompt {
					// cmd.exe would cut the prompt at its first newline and expand & | % ^.
					return newAttempt(name, model, "unavailable", fmt.Sprintf(
						"'%s' is a batch launcher, which cannot receive the prompt as an argument; "+
							"point backends.%s.command at the real executable or use prompt_via \"stdin\"", exe, name))
				}
			}
		}
	}
	env := setEnv(os.Environ(), DepthEnv, strconv.Itoa(CurrentDepth()+1))
	if extra := backend.Obj("env"); extra != nil {
		for _, k := range extra.Keys() {
			env = setEnv(env, k, ExpandHome(ojson.Str(extra.Val(k))))
		}
	}
	output, has := backend.Get("output")
	if !has {
		output = "text"
	}
	echo := output == "text"
	start := time.Now()
	rc, out, errText, timedOut, startErr := execute(argv, stdin, cwd, ttl, env, echo)
	if startErr != nil {
		if errors.Is(startErr, fs.ErrNotExist) {
			return newAttempt(name, model, "missing", startErr.Error())
		}
		return newAttempt(name, model, "unavailable", fmt.Sprintf("could not start: %v", startErr))
	}
	secs := py.Round(time.Since(start).Seconds(), 1)
	text, tokens, isError := ParseOutput(backend, out, errText)
	status := brief.StatusOf(text)
	a := Attempt{Backend: name, Model: model, Outcome: "failed", RC: &rc, Status: status,
		Seconds: secs, Tokens: tokens, Text: text}
	switch {
	case timedOut:
		a.Outcome, a.Reason = "timeout", fmt.Sprintf("TTL of %ds reached", ttl)
	case status != "":
		a.Outcome = "done"
	default:
		hit := limitHit(backend, text, out, errText)
		// A clean exit only counts as a limit when the reply is little more than the message.
		if hit != "" && (rc != 0 || isError || utf8.RuneCountInString(py.Strip(text)) < 300) {
			a.Outcome, a.Reason = "unavailable", fmt.Sprintf("looks like a usage/auth limit ('%s')", hit)
		} else {
			a.Outcome = "no_status"
			a.Reason = fmt.Sprintf("ended without a STATUS: report (exit code %d)", rc)
		}
	}
	return a
}

// StepModel is a route step's model, or nil.
func StepModel(step *ojson.Object) *string {
	v := step.Val("model")
	if v == nil {
		return nil
	}
	s := ojson.Str(v)
	return &s
}

// ExpandHome turns a leading ~ in an env value into the home folder
// (e.g. CLAUDE_CONFIG_DIR=~/.claude-work).
func ExpandHome(value string) string {
	if value == "~" || strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return home + value[1:]
		}
	}
	return value
}

// StepDetail is "MODEL, agent NAME" for a route step; either part may be missing.
func StepDetail(step *ojson.Object) string {
	var parts []string
	if ojson.Truthy(step.Val("model")) {
		parts = append(parts, ojson.Str(step.Val("model")))
	}
	if ojson.Truthy(step.Val("agent")) {
		parts = append(parts, "agent "+ojson.Str(step.Val("agent")))
	}
	return strings.Join(parts, ", ")
}

// StepBackend is the step's backend, with the step's env (if any) merged over the backend's env.
func StepBackend(cfg *ojson.Object, step *ojson.Object) *ojson.Object {
	backend := cfg.Obj("backends").Obj(ojson.Str(step.Val("backend")))
	extra := step.Obj("env")
	if extra.Len() == 0 {
		return backend
	}
	merged := ojson.Clone(backend).(*ojson.Object)
	env := ojson.NewObject()
	for _, k := range backend.Obj("env").Keys() {
		env.Set(k, backend.Obj("env").Val(k))
	}
	for _, k := range extra.Keys() {
		env.Set(k, extra.Val(k))
	}
	merged.Set("env", env)
	return merged
}

// Run tries the route in order and returns the exit code and every attempt.
func Run(cfg *ojson.Object, kindName, prompt, cwd string, route []*ojson.Object, ttl int, log func(string)) (int, []Attempt) {
	if log == nil {
		log = func(msg string) { fmt.Fprintln(os.Stderr, msg) }
	}
	kind := cfg.Obj("kinds").Obj(kindName)
	mode := kind.Str("mode")
	var attempts []Attempt
	var before string
	beforeOK := false
	if mode == "write" {
		before, beforeOK = WorktreeFingerprint(cwd)
	}
	for i, step := range route {
		name := ojson.Str(step.Val("backend"))
		backend := StepBackend(cfg, step)
		model := StepModel(step)
		label := name
		if detail := StepDetail(step); detail != "" {
			label += " (" + detail + ")"
		}
		log(fmt.Sprintf("openroute: %s -> %s [%s]", kindName, label, mode))
		agent := ""
		if ojson.Truthy(step.Val("agent")) {
			agent = ojson.Str(step.Val("agent"))
		}
		a := RunBackend(name, backend, model, mode, prompt, cwd, ttl, agent)
		attempts = append(attempts, a)
		if a.Outcome != "missing" && a.Outcome != "unavailable" {
			break
		}
		log(fmt.Sprintf("openroute: %s unavailable: %s", label, a.Reason))
		if i+1 < len(route) {
			if mode == "write" && beforeOK {
				after, afterOK := WorktreeFingerprint(cwd)
				if !afterOK || after != before {
					what := "could not check the working tree (git failed)"
					if afterOK {
						what = "the working tree changed during the failed run"
					}
					log(fmt.Sprintf("openroute: %s; not falling back "+
						"(check `git status`, then rerun with --backend to choose)", what))
					break
				}
			}
			log("openroute: falling back to the next backend")
		}
	}
	last := attempts[len(attempts)-1]
	var code int
	switch last.Outcome {
	case "done":
		code = ExitCodeOf(last.RC)
	case "timeout":
		code = ExitTimeout
	case "missing", "unavailable":
		code = ExitAllUnavailable
	case "no_status":
		if last.RC == nil || *last.RC == 0 {
			code = ExitNoStatus
		} else {
			code = ExitCodeOf(last.RC)
		}
	default:
		code = ExitCodeOf(last.RC)
		if code == 0 {
			code = 1
		}
	}
	return code, attempts
}

// LedgerEntry is one runs.jsonl line.
func LedgerEntry(kind string, attempts []Attempt, briefBytes, promptBytes, code int) *ojson.Object {
	last := attempts[len(attempts)-1]
	e := ojson.NewObject()
	e.Set("time", time.Now().Format("2006-01-02T15:04:05"))
	e.Set("kind", kind)
	e.Set("backend", last.Backend)
	if last.Model != nil {
		e.Set("model", *last.Model)
	} else {
		e.Set("model", nil)
	}
	e.Set("outcome", last.Outcome)
	if last.Status != "" {
		e.Set("status", last.Status)
	} else {
		e.Set("status", nil)
	}
	e.Set("exit", code)
	e.Set("seconds", last.Seconds)
	e.Set("brief_bytes", briefBytes)
	e.Set("prompt_bytes", promptBytes)
	e.Set("tokens", last.Tokens)
	fb := []any{}
	for _, a := range attempts[:len(attempts)-1] {
		fb = append(fb, a.Backend+":"+a.Outcome)
	}
	e.Set("fallbacks", fb)
	return e
}
