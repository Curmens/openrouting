package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"openrouting/internal/accounts"
	"openrouting/internal/brief"
	"openrouting/internal/config"
	"openrouting/internal/configedit"
	"openrouting/internal/ojson"
	"openrouting/internal/projects"
	"openrouting/internal/runproc"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type BriefFields struct{ Task, Context, DoneWhen, Budget, Evidence string }

func (f BriefFields) Text() string {
	var b strings.Builder
	for _, field := range []struct{ label, value string }{
		{"Task", f.Task}, {"Context", f.Context}, {"Done when", f.DoneWhen},
		{"Budget", f.Budget}, {"Evidence required", f.Evidence},
	} {
		if value := strings.TrimSpace(field.value); value != "" {
			fmt.Fprintf(&b, "%s: %s\n", field.label, value)
		}
	}
	return b.String()
}

type StepInfo struct{ Backend, Model, Text string }

type KindInfo struct {
	Name, Description, Mode string
	Route                   []StepInfo
}

type BriefCheck struct {
	Bytes, Warn, Max int64
	Problem          string
}

type RunLine struct {
	Text   string
	Stderr bool
}

type RunOutput struct {
	ID    int
	Lines []RunLine
}

type RunDone struct {
	ID, Code               int
	Meaning, Status, Error string
	Seconds                float64
	Cancelled, Preview     bool
}

type RunSnapshot struct {
	ID                  int
	Root, Kind, Started string
	Preview             bool
	Lines               []RunLine
	Done                *RunDone
}

type runEntry struct {
	snapshot RunSnapshot
	proc     *runproc.Proc
	lines    []runproc.Line
}

type RunService struct {
	mu      sync.Mutex
	seq     int
	runs    map[int]*runEntry
	command func(root string, args ...string) (*exec.Cmd, error)
	emit    func(name string, data any)
	poll    time.Duration
}

func init() {
	application.RegisterEvent[RunOutput]("run:output")
	application.RegisterEvent[RunDone]("run:done")
}

func NewRunService() *RunService {
	return &RunService{
		runs: make(map[int]*runEntry),
		command: func(root string, args ...string) (*exec.Cmd, error) {
			exe, err := os.Executable()
			if err != nil {
				return nil, err
			}
			cmd := exec.Command(exe, append([]string{"-C", root}, args...)...)
			cmd.Env = append(cmd.Environ(), "OPENROUTE_DESKTOP_CLI=1")
			return cmd, nil
		},
		emit: func(name string, data any) { application.Get().Event.Emit(name, data) },
		poll: 100 * time.Millisecond,
	}
}

func loadRunConfig(root string) (*ojson.Object, error) {
	project, err := projects.Resolve(root, false)
	if err != nil {
		return nil, err
	}
	return config.Load(project.ConfigPath())
}

func (s *RunService) Kinds(root string) ([]KindInfo, error) {
	cfg, err := loadRunConfig(root)
	if err != nil {
		return nil, err
	}
	kinds := cfg.Obj("kinds")
	result := make([]KindInfo, 0, len(kinds.Keys()))
	for _, name := range kinds.Keys() {
		kind := kinds.Obj(name)
		info := KindInfo{Name: name, Description: kind.Str("description"), Mode: kind.Str("mode"), Route: []StepInfo{}}
		for _, step := range configedit.Steps(kind.Val("route")) {
			info.Route = append(info.Route, StepInfo{Backend: step.Str("backend"), Model: step.Str("model"), Text: configedit.StepString(step)})
		}
		result = append(result, info)
	}
	return result, nil
}

func (s *RunService) Statuses(root string) (map[string]string, error) {
	cfg, err := loadRunConfig(root)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	result := make(map[string]string)
	for backend, status := range accounts.CheckAll(ctx, cfg, accounts.List(cfg)) {
		result[backend] = status.String()
	}
	return result, nil
}

func checkRunBrief(cfg *ojson.Object, text string) BriefCheck {
	limits := cfg.Obj("limits")
	max, _ := ojson.Float(limits.Val("max_brief_bytes"))
	warn, _ := ojson.Float(limits.Val("warn_brief_bytes"))
	result := BriefCheck{Bytes: int64(len(text)), Max: int64(max), Warn: int64(warn)}
	if text == "" {
		result.Problem = "the brief is empty"
	} else if _, err := brief.Check(text, result.Max, result.Warn); err != nil {
		result.Problem, _, _ = strings.Cut(err.Error(), "\n")
	}
	return result
}

func (s *RunService) Check(root string, f BriefFields) (BriefCheck, error) {
	cfg, err := loadRunConfig(root)
	if err != nil {
		return BriefCheck{}, err
	}
	return checkRunBrief(cfg, f.Text()), nil
}

func (s *RunService) Start(root, kind string, f BriefFields, preview bool) (int, error) {
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return 0, fmt.Errorf("run root is not an existing directory: %q", root)
	}
	cfg, err := loadRunConfig(root)
	if err != nil {
		return 0, err
	}
	if cfg.Obj("kinds").Obj(kind) == nil {
		return 0, fmt.Errorf("unknown kind %q", kind)
	}
	text := f.Text()
	if check := checkRunBrief(cfg, text); check.Problem != "" {
		return 0, errors.New(check.Problem)
	}
	args := []string{"run", kind}
	if preview {
		args = append(args, "--dry-run")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if latest := s.runs[s.seq]; latest != nil && latest.snapshot.Done == nil {
		return 0, errors.New("a run is in progress")
	}
	cmd, err := s.command(root, args...)
	if err != nil {
		return 0, err
	}
	proc, err := runproc.Start(cmd, text)
	if err != nil {
		return 0, err
	}
	s.seq++
	id := s.seq
	entry := &runEntry{
		snapshot: RunSnapshot{ID: id, Root: root, Kind: kind, Started: time.Now().Format(time.RFC3339Nano), Preview: preview},
		proc:     proc,
	}
	s.runs[id] = entry
	delete(s.runs, id-20)
	go s.collect(entry)
	return id, nil
}

func toRunLines(lines []runproc.Line) []RunLine {
	out := make([]RunLine, len(lines))
	for i, line := range lines {
		out[i] = RunLine(line)
	}
	return out
}

func (s *RunService) collect(entry *runEntry) {
	proc := entry.proc
	id := entry.snapshot.ID
	ticker := time.NewTicker(s.poll)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
		case <-proc.Done():
		}
		lines, exited := proc.Take()
		if len(lines) > 0 {
			s.mu.Lock()
			entry.lines = append(entry.lines, lines...)
			s.mu.Unlock()
			s.emit("run:output", RunOutput{ID: id, Lines: toRunLines(lines)})
		}
		if exited {
			break
		}
	}
	code, err := proc.Result()
	cancelled := proc.Cancelled()
	done := RunDone{
		ID: id, Code: code, Meaning: runproc.ExitMeaning(code, cancelled),
		Status: runproc.StatusOf(entry.lines), Seconds: proc.Elapsed().Seconds(),
		Cancelled: cancelled, Preview: entry.snapshot.Preview,
	}
	if err != nil {
		done.Error = err.Error()
	}
	s.mu.Lock()
	entry.snapshot.Done = &done
	s.mu.Unlock()
	s.emit("run:done", done)
}

func (s *RunService) Cancel(id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[id]
	if entry == nil {
		return fmt.Errorf("unknown run %d", id)
	}
	if entry.snapshot.Done == nil {
		go entry.proc.Stop(3 * time.Second)
	}
	return nil
}

// copySnapshot is called with the service lock held.
func (entry *runEntry) copySnapshot() RunSnapshot {
	snapshot := entry.snapshot
	snapshot.Lines = toRunLines(entry.lines)
	if snapshot.Done != nil {
		done := *snapshot.Done
		snapshot.Done = &done
	}
	return snapshot
}

func (s *RunService) Snapshot(id int) (RunSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[id]; entry != nil {
		return entry.copySnapshot(), nil
	}
	return RunSnapshot{}, fmt.Errorf("unknown run %d", id)
}

func (s *RunService) Latest() *RunSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[s.seq]; entry != nil {
		snapshot := entry.copySnapshot()
		return &snapshot
	}
	return nil
}

func (s *RunService) ServiceShutdown() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.runs {
		if entry.snapshot.Done == nil {
			entry.proc.Stop(3 * time.Second)
		}
	}
	return nil
}
