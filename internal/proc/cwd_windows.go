//go:build windows && (amd64 || arm64)

package proc

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Offsets in the 64-bit process environment block. They are not part of the
// documented API, but have been stable since Windows XP x64 and are what
// debuggers and Process Explorer read.
const (
	pebProcessParameters   = 0x20 // PEB.ProcessParameters
	paramsCurrentDirectory = 0x38 // RTL_USER_PROCESS_PARAMETERS.CurrentDirectory.DosPath
)

func list() ([]Process, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("proc: listing processes: %w", err)
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	var out []Process
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		cwd, err := cwdOf(e.ProcessID)
		if err != nil || cwd == "" {
			continue // another user's, protected, or gone since the snapshot
		}
		out = append(out, Process{
			PID:  int(e.ProcessID),
			PPID: int(e.ParentProcessID),
			Name: windows.UTF16ToString(e.ExeFile[:]),
			Cwd:  cwd,
		})
	}
	return out, nil
}

// cwdOf reads a process's current directory from its process parameters.
func cwdOf(pid uint32) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return "", err
	}
	defer func() { _ = windows.CloseHandle(h) }()

	var pbi windows.PROCESS_BASIC_INFORMATION
	if err := windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation,
		unsafe.Pointer(&pbi), uint32(unsafe.Sizeof(pbi)), nil); err != nil {
		return "", err
	}
	var params uintptr
	if err := read(h, uintptr(unsafe.Pointer(pbi.PebBaseAddress))+pebProcessParameters,
		unsafe.Pointer(&params), unsafe.Sizeof(params)); err != nil {
		return "", err
	}
	// A UNICODE_STRING: Length and MaximumLength in bytes, then the buffer.
	var us struct {
		Length, MaximumLength uint16
		_                     uint32
		Buffer                uintptr
	}
	if err := read(h, params+paramsCurrentDirectory, unsafe.Pointer(&us), unsafe.Sizeof(us)); err != nil {
		return "", err
	}
	if us.Length == 0 || us.Buffer == 0 || us.Length > us.MaximumLength || us.Length%2 != 0 {
		return "", nil
	}
	buf := make([]uint16, us.Length/2)
	if err := read(h, us.Buffer, unsafe.Pointer(&buf[0]), uintptr(us.Length)); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

func read(h windows.Handle, addr uintptr, dst unsafe.Pointer, size uintptr) error {
	return windows.ReadProcessMemory(h, addr, (*byte)(dst), size, nil)
}
