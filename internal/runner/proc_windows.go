package runner

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"openrouting/internal/sh"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	ntdll            = syscall.NewLazyDLL("ntdll.dll")
	procCreateJob    = kernel32.NewProc("CreateJobObjectW")
	procSetInfoJob   = kernel32.NewProc("SetInformationJobObject")
	procAssignJob    = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJob = kernel32.NewProc("TerminateJobObject")
	procOpenProcess  = kernel32.NewProc("OpenProcess")
	procCloseHandle  = kernel32.NewProc("CloseHandle")
	procNtResumeProc = ntdll.NewProc("NtResumeProcess")
	stopSignals      = []os.Signal{os.Interrupt, syscall.SIGTERM}
)

const (
	createNewProcessGroup = 0x200
	createSuspended       = 0x4
	killOnJobClose        = 0x2000
	extendedLimitInfo     = 9
)

type basicLimit struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type extendedLimit struct {
	Basic                 basicLimit
	IO                    [6]uint64
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type platState struct {
	job       uintptr
	suspended bool
}

func newJob() uintptr {
	job, _, _ := procCreateJob.Call(0, 0)
	if job == 0 {
		return 0
	}
	info := extendedLimit{}
	info.Basic.LimitFlags = killOnJobClose
	ok, _, _ := procSetInfoJob.Call(job, extendedLimitInfo, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if ok == 0 {
		procCloseHandle.Call(job)
		return 0
	}
	return job
}

// prepare puts the child in its own process group and, when a job object
// can be made, starts it suspended so it joins the job before it runs.
func prepare(cmd *exec.Cmd) *platState {
	st := &platState{job: newJob()}
	flags := uint32(createNewProcessGroup)
	if st.job != 0 {
		flags |= createSuspended
		st.suspended = true
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
	return st
}

// afterStart assigns the suspended child to the job, then lets it run.
func afterStart(p *proc) error {
	st := p.plat
	if st == nil || !st.suspended {
		return nil
	}
	h, _, err := procOpenProcess.Call(0x0001|0x0100|0x0800, 0, uintptr(p.cmd.Process.Pid))
	if h == 0 {
		return err
	}
	defer procCloseHandle.Call(h)
	if ok, _, _ := procAssignJob.Call(st.job, h); ok == 0 {
		procCloseHandle.Call(st.job)
		st.job = 0
	}
	if status, _, _ := procNtResumeProc.Call(h); status != 0 {
		return syscall.Errno(status)
	}
	return nil
}

func killTree(p *proc) {
	st := p.plat
	if st != nil && st.job != 0 {
		procTerminateJob.Call(st.job, 1)
		p.wait(10 * time.Second)
	}
	if p.exited() {
		return
	}
	res, err := sh.Run([]string{"taskkill", "/PID", strconv.Itoa(p.cmd.Process.Pid), "/T", "/F"}, "", nil, 15*time.Second)
	if err != nil || res.RC != 0 {
		_ = p.cmd.Process.Kill()
	}
	p.wait(10 * time.Second)
}

func closePlat(st *platState) {
	if st != nil && st.job != 0 {
		procCloseHandle.Call(st.job) // kills anything left in the job
		st.job = 0
	}
}

func signalRC(ps *os.ProcessState) (int, bool) { return 0, false }

func signalNumber(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return int(s)
	}
	return 2
}
