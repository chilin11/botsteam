//go:build windows

package process

import (
	"fmt"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type nativeSupervisor struct {
	job, process   windows.Handle
	boot, creation string
}

func (n *nativeSupervisor) start(cmd *exec.Cmd, startedAt *time.Time) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	n.job = job
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		n.close()
		return err
	}
	var line string
	if cmd.SysProcAttr != nil {
		line = cmd.SysProcAttr.CmdLine
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line, HideWindow: true, CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = time.Second
	if err = cmd.Start(); err != nil {
		n.close()
		return err
	}
	// exec.Start closes the primary thread handle. Resume the suspended process
	// using its native handle only AFTER successful Job assignment (no breakaway).
	n.process, err = windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_INFORMATION|windows.SYNCHRONIZE|0x0800, false, uint32(cmd.Process.Pid))
	fail := func(e error) error { _ = cmd.Process.Kill(); _ = cmd.Wait(); n.close(); return e }
	if err != nil {
		return fail(err)
	}
	if err = windows.AssignProcessToJobObject(job, n.process); err != nil {
		return fail(fmt.Errorf("Job assignment before resume: %w", err))
	}
	var created, exited, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(n.process, &created, &exited, &kernel, &user); err != nil {
		return fail(err)
	}
	n.creation = fmt.Sprintf("%d:%d", cmd.Process.Pid, created.Nanoseconds())
	// SystemBootEnvironmentInformation includes the native boot GUID.
	var boot struct {
		ID       windows.GUID
		Firmware uint32
		Flags    uint64
	}
	query := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQuerySystemInformation")
	status, _, _ := query.Call(90, uintptr(unsafe.Pointer(&boot)), unsafe.Sizeof(boot), 0)
	if status != 0 {
		return fail(fmt.Errorf("boot identity unavailable: NTSTATUS %x", status))
	}
	n.boot = fmt.Sprint(boot.ID)
	resume := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")
	// Record the boundary before the child can execute (or even exit).
	*startedAt = time.Now()
	status, _, _ = resume.Call(uintptr(n.process))
	if status != 0 {
		return fail(fmt.Errorf("resume Job process: NTSTATUS %x", status))
	}
	return nil
}
func (n *nativeSupervisor) exited() (bool, error) {
	r, e := windows.WaitForSingleObject(n.process, 0)
	return r == windows.WAIT_OBJECT_0, e
}
func (n *nativeSupervisor) terminate(bool) error { return windows.TerminateJobObject(n.job, 1) }
func (n *nativeSupervisor) empty() (bool, error) {
	var a struct {
		TotalUser, TotalKernel, PeriodUser, PeriodKernel int64
		Faults, Total, Active, Terminated                uint32
	}
	err := windows.QueryInformationJobObject(n.job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&a)), uint32(unsafe.Sizeof(a)), nil)
	return a.Active == 0, err
}
func (n *nativeSupervisor) close() {
	if n.process != 0 {
		_ = windows.CloseHandle(n.process)
		n.process = 0
	}
	if n.job != 0 {
		_ = windows.CloseHandle(n.job)
		n.job = 0
	}
}
func (n *nativeSupervisor) identity() (string, string) { return n.boot, n.creation }
