package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"openrouting/internal/accounts"
	"openrouting/internal/ojson"
	"openrouting/internal/runproc"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type LoginStarted struct {
	ID             int
	Command, Login string
}

type LoginOutput struct {
	ID    int
	Lines []RunLine
}

type LoginDone struct {
	ID, Code            int
	Error, Status       string
	SignedIn, Cancelled bool
}

type loginEntry struct {
	proc  *runproc.Proc
	stdin io.WriteCloser
	id    int
	done  bool
}

type LoginService struct {
	mu      sync.Mutex
	seq     int
	current *loginEntry
	command func(accounts.Account, *ojson.Object) (*exec.Cmd, error)
	check   func(context.Context, accounts.Account, *ojson.Object) accounts.Status
	emit    func(name string, data any)
	poll    time.Duration
}

func init() {
	application.RegisterEvent[LoginOutput]("login:output")
	application.RegisterEvent[LoginDone]("login:done")
}

func NewLoginService() *LoginService {
	return &LoginService{
		command: accounts.LoginCommand,
		check:   accounts.Check,
		emit:    func(name string, data any) { application.Get().Event.Emit(name, data) },
		poll:    100 * time.Millisecond,
	}
}

func (s *LoginService) Start(root, name string) (LoginStarted, error) {
	set, _, err := openSet(root, false)
	if err != nil {
		return LoginStarted{}, err
	}
	cfg, err := set.Effective()
	if err != nil {
		return LoginStarted{}, err
	}
	a, ok := accounts.Find(accounts.List(cfg), name)
	if !ok {
		return LoginStarted{}, fmt.Errorf("unknown backend '%s'", name)
	}
	backend := cfg.Obj("backends").Obj(name)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil && !s.current.done {
		return LoginStarted{}, fmt.Errorf("a sign-in is already running")
	}
	cmd, err := s.command(a, backend)
	if err != nil {
		return LoginStarted{}, err
	}
	proc, stdin, err := runproc.StartInteractive(cmd)
	if err != nil {
		return LoginStarted{}, err
	}
	s.seq++
	entry := &loginEntry{proc: proc, stdin: stdin, id: s.seq}
	s.current = entry
	started := LoginStarted{ID: entry.id, Login: a.Location()}
	if a.CLI != nil {
		started.Command = strings.Join(a.CLI.Login, " ")
	}
	go s.collect(entry, a, backend)
	return started, nil
}

func (s *LoginService) collect(entry *loginEntry, a accounts.Account, backend *ojson.Object) {
	ticker := time.NewTicker(s.poll)
	for {
		select {
		case <-ticker.C:
		case <-entry.proc.Done():
		}
		lines, exited := entry.proc.Take()
		if len(lines) > 0 {
			s.emit("login:output", LoginOutput{ID: entry.id, Lines: toRunLines(lines)})
		}
		if exited {
			break
		}
	}
	ticker.Stop()
	_ = entry.stdin.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	st := s.check(ctx, a, backend)
	cancel()
	code, err := entry.proc.Result()
	done := LoginDone{
		ID: entry.id, Code: code, Status: st.String(),
		SignedIn: st.SignedIn, Cancelled: entry.proc.Cancelled(),
	}
	if err != nil {
		done.Error = err.Error()
	}
	s.mu.Lock()
	entry.done = true
	s.mu.Unlock()
	s.emit("login:done", done)
}

func (s *LoginService) running(id int) (*loginEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.current
	if entry != nil && entry.id == id && !entry.done {
		select {
		case <-entry.proc.Done():
		default:
			return entry, nil
		}
	}
	return nil, fmt.Errorf("login %d is not running", id)
}

func (s *LoginService) Send(id int, text string) error {
	entry, err := s.running(id)
	if err != nil {
		return err
	}
	_, err = io.WriteString(entry.stdin, text+"\n")
	return err
}

func (s *LoginService) Cancel(id int) error {
	entry, err := s.running(id)
	if err != nil {
		return err
	}
	go entry.proc.Stop(3 * time.Second)
	return nil
}

// OpenInTerminal signs in from the system terminal, for CLIs that need a real
// one. On Windows the release binary is a GUI program whose output a console
// does not show, so the terminal runs the account's own sign-in command there.
func (s *LoginService) OpenInTerminal(root, name string) error {
	if runtime.GOOS == "windows" {
		set, _, err := openSet(root, false)
		if err != nil {
			return err
		}
		cfg, err := set.Effective()
		if err != nil {
			return err
		}
		a, ok := accounts.Find(accounts.List(cfg), name)
		if !ok {
			return fmt.Errorf("unknown backend '%s'", name)
		}
		login, err := s.command(a, cfg.Obj("backends").Obj(name))
		if err != nil {
			return err
		}
		return windowsTerminal(login).Start()
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd, err := terminalCommand(runtime.GOOS, exe, root, name)
	if err != nil {
		return err
	}
	return cmd.Start()
}

// windowsTerminal opens a console window running login with its environment.
// The title has a space so that it is quoted, which start needs to read it as
// the title rather than the program.
func windowsTerminal(login *exec.Cmd) *exec.Cmd {
	args := append([]string{"/c", "start", "openroute sign-in", "cmd", "/k", login.Path}, login.Args[1:]...)
	cmd := exec.Command("cmd", args...)
	cmd.Env = login.Env
	return cmd
}

// terminalCommand runs this binary as the CLI in the system terminal (macOS and Linux).
func terminalCommand(goos, exe, root, name string) (*exec.Cmd, error) {
	args := []string{exe}
	if root != "" {
		args = append(args, "-C", root)
	}
	args = append(args, "account", "login", name)
	for i, arg := range args {
		args[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
	}
	line := "OPENROUTE_DESKTOP_CLI=1 " + strings.Join(args, " ")
	if goos == "darwin" {
		line = strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(line)
		return exec.Command("osascript", "-e", `tell application "Terminal" to do script "`+line+`"`,
			"-e", `tell application "Terminal" to activate`), nil
	}
	for _, name := range []string{"x-terminal-emulator", "gnome-terminal", "konsole", "xterm"} {
		if path, err := exec.LookPath(name); err == nil {
			return exec.Command(path, "-e", "sh", "-c", line+`; exec ${SHELL:-sh}`), nil
		}
	}
	return nil, fmt.Errorf("no terminal found")
}
