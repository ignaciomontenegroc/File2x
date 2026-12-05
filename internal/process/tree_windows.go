//go:build windows

package process

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
	processSetQuota                   = 0x0100
	processTerminate                  = 0x0001
	createNewProcessGroup             = 0x00000200
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	createJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	setInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	assignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	terminateJobObject       = kernel32.NewProc("TerminateJobObject")
	openProcess              = kernel32.NewProc("OpenProcess")
	closeHandle              = kernel32.NewProc("CloseHandle")
)

type jobObjectBasicLimitInformation struct {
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

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformationStruct struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type windowsProcessTree struct{ job syscall.Handle }

func configureProcessTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
}

func attachProcessTree(cmd *exec.Cmd) (windowsProcessTree, error) {
	jobValue, _, createErr := createJobObjectW.Call(0, 0)
	if jobValue == 0 {
		return windowsProcessTree{}, fmt.Errorf("CreateJobObjectW: %w", createErr)
	}
	job := syscall.Handle(jobValue)
	closeOnError := true
	defer func() {
		if closeOnError {
			_, _, _ = closeHandle.Call(uintptr(job))
		}
	}()
	limits := jobObjectExtendedLimitInformationStruct{}
	limits.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	ok, _, setErr := setInformationJobObject.Call(
		uintptr(job), jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits),
	)
	if ok == 0 {
		return windowsProcessTree{}, fmt.Errorf("SetInformationJobObject: %w", setErr)
	}
	processValue, _, openErr := openProcess.Call(processSetQuota|processTerminate, 0, uintptr(cmd.Process.Pid))
	if processValue == 0 {
		return windowsProcessTree{}, fmt.Errorf("OpenProcess: %w", openErr)
	}
	processHandle := syscall.Handle(processValue)
	defer func() { _, _, _ = closeHandle.Call(uintptr(processHandle)) }()
	ok, _, assignErr := assignProcessToJobObject.Call(uintptr(job), uintptr(processHandle))
	if ok == 0 {
		return windowsProcessTree{}, fmt.Errorf("AssignProcessToJobObject: %w", assignErr)
	}
	closeOnError = false
	return windowsProcessTree{job: job}, nil
}

func (t windowsProcessTree) Kill() error {
	ok, _, err := terminateJobObject.Call(uintptr(t.job), 1)
	if ok == 0 {
		return err
	}
	return nil
}

func (t windowsProcessTree) Close() error {
	ok, _, err := closeHandle.Call(uintptr(t.job))
	if ok == 0 {
		return err
	}
	return nil
}

func hasReparsePoint(info os.FileInfo) bool {
	attributes, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && attributes.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func isTransientPathRace(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.Errno(5)) || errors.Is(err, syscall.Errno(32))
}
