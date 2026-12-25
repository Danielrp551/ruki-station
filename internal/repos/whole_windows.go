package repos

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tree is a program started with all it starts in one job.
type tree struct{ job windows.Handle }

// startWhole starts cmd suspended, puts it in a job of its own that, when it
// runs by itself (quiet), ends every program in it when its last handle is
// closed, and only then lets it run: nothing it starts, as git-remote-https and the credential helper, is
// outside the job (internal/apply's job puts a program in its job once it
// runs, and a program it started in that moment is not). quiet keeps it from
// opening a window: the scheduled turn has none.
func startWhole(cmd *exec.Cmd, quiet bool) (*tree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("a job for it: %w", err)
	}
	// In the owner's console what git leaves is let live when it ends well:
	// the credential helper may have opened a browser to sign in (found by
	// the independent review of 16a, A5). A time out, or a Ctrl-C, still
	// ends the whole job (kill).
	if quiet {
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
			BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE}}
		if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil { //nolint:gosec // G103: the system's own way to take it
			_ = windows.CloseHandle(job)
			return nil, fmt.Errorf("a job for it: %w", err)
		}
	}
	flags := uint32(windows.CREATE_SUSPENDED)
	if quiet {
		flags |= windows.CREATE_NO_WINDOW
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	t := &tree{job: job}
	pid := uint32(cmd.Process.Pid) //nolint:gosec // a process id
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err == nil {
		err = windows.AssignProcessToJobObject(job, process)
		_ = windows.CloseHandle(process)
	}
	if err == nil {
		err = resume(pid)
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("a job for it: %w", err)
	}
	return t, nil
}

// resume lets the one thread of a process started suspended run.
func resume(pid uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(snap) }()
	var te windows.ThreadEntry32
	te.Size = uint32(unsafe.Sizeof(te)) //nolint:gosec // G103: the system's own way to take it
	for err = windows.Thread32First(snap, &te); err == nil; err = windows.Thread32Next(snap, &te) {
		if te.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, te.ThreadID)
		if err != nil {
			return err
		}
		_, err = windows.ResumeThread(thread)
		_ = windows.CloseHandle(thread)
		return err
	}
	return errors.New("its thread is not found")
}

// kill ends every program of the tree now.
func (t *tree) kill() error { return windows.TerminateJobObject(t.job, 1) }

// close ends what is left of the tree.
func (t *tree) close() { _ = windows.CloseHandle(t.job) }
