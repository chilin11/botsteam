package codequerydeps

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Private trees inherit the user profile ACL. Reject directory junctions and
// other reparse points too (not only ordinary symlinks).
func safeOwner(st os.FileInfo) bool {
	s, ok := st.Sys().(*syscall.Win32FileAttributeData)
	return ok && s.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}
func windowsSystem() string {
	system, e := windows.GetSystemWindowsDirectory()
	if e != nil {
		return `C:\Windows`
	}
	return system
}
func tryLock(f *os.File) (bool, error) {
	var overlap windows.Overlapped
	e := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlap)
	if errors.Is(e, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return e == nil, e
}

// Create suspended so uv/go cannot spawn a worker before joining the job.
func runTree(ctx context.Context, cmd *exec.Cmd) error {
	job, e := windows.CreateJobObject(nil, nil)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(job)
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, e = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if e != nil {
		return e
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW}
	if e = cmd.Start(); e != nil {
		return e
	}
	pid := uint32(cmd.Process.Pid)
	proc, e := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if e == nil {
		e = windows.AssignProcessToJobObject(job, proc)
		windows.CloseHandle(proc)
	}
	if e == nil {
		e = resume(pid)
	}
	if e != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return e
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case e := <-done:
		return e
	case <-ctx.Done():
		windows.TerminateJobObject(job, 1)
		<-done
		return ctx.Err()
	}
}
func resume(pid uint32) error {
	s, e := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(s)
	var t windows.ThreadEntry32
	t.Size = uint32(unsafe.Sizeof(t))
	for e = windows.Thread32First(s, &t); e == nil; e = windows.Thread32Next(s, &t) {
		if t.OwnerProcessID == pid {
			h, e := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, t.ThreadID)
			if e != nil {
				return e
			}
			defer windows.CloseHandle(h)
			_, e = windows.ResumeThread(h)
			return e
		}
	}
	return errors.New("cannot locate suspended installer thread")
}
