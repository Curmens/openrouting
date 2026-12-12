// Package runproc runs a child openroute process and collects its output
// line by line, for the TUI's Run tab and the desktop app.
package runproc

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"openrouting/internal/brief"
	"openrouting/internal/runner"
)

// Line is one cleaned line of a child's output.
type Line struct {
	Text   string
	Stderr bool
}

// Proc is a started child process whose output is collected line by line.
type Proc struct {
	process *os.Process
	start   time.Time
	done    chan struct{}

	mu        sync.Mutex
	pending   []Line
	end       time.Time
	code      int
	err       error
	cancelled bool
}

// Start runs cmd with stdin as its input and collects both output streams.
func Start(cmd *exec.Cmd, stdin string) (*Proc, error) {
	cmd.Stdin = strings.NewReader(stdin)
	return start(cmd, false)
}

// StartInteractive starts cmd with a pipe to its stdin, for prompts that wait for input.
// Output text that does not end in a newline is delivered as a line as soon as it is read.
func StartInteractive(cmd *exec.Cmd) (*Proc, io.WriteCloser, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	p, err := start(cmd, true)
	if err != nil {
		_ = stdin.Close()
		return nil, nil, err
	}
	return p, stdin, nil
}

func start(cmd *exec.Cmd, interactive bool) (*Proc, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &Proc{process: cmd.Process, start: time.Now(), done: make(chan struct{})}
	read := p.readLines
	if interactive {
		read = p.readChunks
	}
	go func() {
		var wg sync.WaitGroup
		wg.Add(2)
		go read(stdout, false, &wg)
		go read(stderr, true, &wg)
		wg.Wait()
		err := cmd.Wait()
		end := time.Now()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code, err = ee.ExitCode(), nil
		}
		p.mu.Lock()
		p.end, p.code, p.err = end, code, err
		close(p.done)
		p.mu.Unlock()
	}()
	return p, nil
}

func (p *Proc) readLines(r io.Reader, stderr bool, wg *sync.WaitGroup) {
	defer wg.Done()
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		s, err := br.ReadString('\n')
		if s != "" {
			p.appendLine(s, stderr)
		}
		if err != nil {
			return
		}
	}
}

func (p *Proc) readChunks(r io.Reader, stderr bool, wg *sync.WaitGroup) {
	defer wg.Done()
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		for s := string(buf[:n]); s != ""; {
			line, rest, _ := strings.Cut(s, "\n")
			p.appendLine(line, stderr)
			s = rest
		}
		if err != nil {
			return
		}
	}
}

func (p *Proc) appendLine(s string, stderr bool) {
	line := Line{Text: CleanLine(s), Stderr: stderr}
	p.mu.Lock()
	p.pending = append(p.pending, line)
	p.mu.Unlock()
}

// Take returns the lines since the last call and whether the process is done.
func (p *Proc) Take() (lines []Line, exited bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	lines, p.pending = p.pending, nil
	return lines, !p.end.IsZero()
}

// Done is closed once the child has exited and both pipes have been drained.
func (p *Proc) Done() <-chan struct{} { return p.done }

// Result returns the child's exit code and any non-exit error after Done closes.
func (p *Proc) Result() (code int, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.code, p.err
}

// Elapsed returns the time since start, frozen at exit.
func (p *Proc) Elapsed() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.end.IsZero() {
		return time.Since(p.start)
	}
	return p.end.Sub(p.start)
}

// Interrupt marks the run as cancelled and signals the child if still running.
func (p *Proc) Interrupt() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.end.IsZero() {
		return
	}
	p.cancelled = true
	if runtime.GOOS == "windows" {
		_ = p.process.Kill()
		return
	}
	_ = p.process.Signal(os.Interrupt)
}

// Stop interrupts the child, waits up to d for Done, then kills it if needed.
func (p *Proc) Stop(d time.Duration) {
	p.Interrupt()
	select {
	case <-p.Done():
	case <-time.After(d):
		_ = p.process.Kill()
	}
}

// Cancelled reports whether Interrupt was requested before exit.
func (p *Proc) Cancelled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cancelled
}

// CleanLine drops terminal escapes and control characters from a line.
func CleanLine(s string) string {
	s = strings.TrimRight(s, "\r\n")
	s = runner.StripANSI(s)
	if i := strings.LastIndex(s, "\r"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.ReplaceAll(s, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// ExitMeaning explains openroute's exit codes.
func ExitMeaning(code int, cancelled bool) string {
	switch code {
	case 0:
		return "done"
	case runner.ExitUsage:
		return "brief or config problem"
	case runner.ExitNoStatus:
		return "no STATUS report"
	case runner.ExitAllUnavailable:
		return "every backend was unavailable"
	case runner.ExitTimeout:
		return "time limit reached"
	case runner.ExitInterrupted:
		return "cancelled"
	case -1:
		if cancelled {
			return "cancelled"
		}
		return "killed"
	}
	return fmt.Sprintf("exit code %d", code)
}

// StatusOf returns the STATUS reported on stdout, or "".
func StatusOf(lines []Line) string {
	var b strings.Builder
	for _, l := range lines {
		if !l.Stderr {
			b.WriteString(l.Text + "\n")
		}
	}
	return brief.StatusOf(b.String())
}
