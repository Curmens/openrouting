//go:build !windows

package runner

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

type platState struct{}

// prepare starts the child in its own session so its whole group can be killed.
func prepare(cmd *exec.Cmd) *platState {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return &platState{}
}

func afterStart(p *proc) error { return nil }

func killTree(p *proc) {
	pid := p.cmd.Process.Pid
	if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil {
		return
	}
	p.wait(5 * time.Second)
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	p.wait(5 * time.Second)
}

func closePlat(st *platState) {}

func signalRC(ps *os.ProcessState) (int, bool) {
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return -int(ws.Signal()), true
	}
	return 0, false
}

func signalNumber(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return int(s)
	}
	return 15
}
