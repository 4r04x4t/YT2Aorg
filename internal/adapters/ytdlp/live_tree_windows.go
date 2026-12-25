package ytdlp

import (
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// liveTree makes sure that everything a child process started ends with it.
// The packaged yt-dlp.exe runs the real program in a second process that would
// survive the first one. A job object ends both, and Windows closes the job
// when this program ends for any reason.
type liveTree struct {
	cmd *exec.Cmd
	mu  sync.Mutex
	job windows.Handle
}

// newLiveTree prepares cmd, which must come from exec.CommandContext and must
// not have been started.
func newLiveTree(cmd *exec.Cmd) *liveTree {
	tree := &liveTree{cmd: cmd}
	cmd.Cancel = func() error {
		tree.mu.Lock()
		defer tree.mu.Unlock()
		if tree.job != 0 {
			_ = windows.TerminateJobObject(tree.job, 1)
		}
		return cmd.Process.Kill()
	}
	return tree
}

// started puts the running process into the job. Without a job only the
// process itself is stopped, as for every other yt-dlp call.
func (t *liveTree) started() {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))) //nolint:gosec // G103: the Windows API takes a pointer to this structure
	if err == nil {
		err = t.assign(job)
	}
	if err != nil {
		_ = windows.CloseHandle(job)
		return
	}
	t.mu.Lock()
	t.job = job
	t.mu.Unlock()
}

func (t *liveTree) assign(job windows.Handle) error {
	const access = windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE
	process, err := windows.OpenProcess(access, false, uint32(t.cmd.Process.Pid)) //nolint:gosec // G115: a process ID fits 32 bits
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(process) }()
	return windows.AssignProcessToJobObject(job, process)
}

// release ends whatever is left in the job.
func (t *liveTree) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job != 0 {
		_ = windows.CloseHandle(t.job)
		t.job = 0
	}
}
