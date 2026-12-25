package repos

import (
	"errors"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	getSystemPowerStatus = kernel32.NewProc("GetSystemPowerStatus")
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	coCreateInstance     = ole32.NewProc("CoCreateInstance")
)

// OnBattery tells whether this machine runs on its battery now. What cannot
// be read is taken for a battery, a clone that comes by itself waits; but a
// machine with no battery runs on none, whatever its line says (found by the
// independent review of 16a, A11: a desktop's line may read unknown).
func OnBattery() bool {
	var status struct {
		ACLineStatus, BatteryFlag, BatteryLifePercent, SystemStatusFlag byte
		BatteryLifeTime, BatteryFullLifeTime                            uint32
	}
	ok, _, _ := getSystemPowerStatus.Call(uintptr(unsafe.Pointer(&status))) //nolint:gosec // G103: the system's own way to take it
	const noBattery = 128                                                   // BatteryFlag: no system battery
	switch {
	case ok == 0:
		return true
	case status.ACLineStatus == 1, status.BatteryFlag != 255 && status.BatteryFlag&noBattery != 0:
		return false
	}
	return true
}

// The network list manager, and its cost interface (netlistmgr.h).
var (
	clsidNetworkListManager = windows.GUID{Data1: 0xDCB00C01, Data2: 0x570F, Data3: 0x4A9B, Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B}}
	iidNetworkCostManager   = windows.GUID{Data1: 0xDCB00008, Data2: 0x570F, Data3: 0x4A9B, Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B}}
)

// The costs of a connection (NLM_CONNECTION_COST) that make it metered.
const (
	costFixed         = 0x2
	costVariable      = 0x4
	costOverDataLimit = 0x10000
	costRoaming       = 0x40000
)

// Metered tells whether Windows takes this machine's connection for one
// that costs by what it carries: a phone's, or one the owner set so. What
// cannot be read is taken for metered: a clone that comes by itself waits.
func Metered() bool {
	cost, ok := connectionCost()
	return !ok || cost&(costFixed|costVariable|costOverDataLimit|costRoaming) != 0
}

// connectionCost asks INetworkCostManager::GetCost the cost of the machine's
// connections, for no address in particular.
func connectionCost() (uint32, bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const (
		multithreaded = 0x0
		sFalse        = windows.Errno(1)          // already initialized on this thread
		changedMode   = windows.Errno(0x80010106) // initialized otherwise: usable as it is
	)
	switch err := windows.CoInitializeEx(0, multithreaded); {
	case err == nil, errors.Is(err, sFalse):
		defer windows.CoUninitialize()
	case errors.Is(err, changedMode):
	default:
		return 0, false
	}
	const clsctxAll = 0x17
	var manager *struct{ vtbl *[6]uintptr }
	hr, _, _ := coCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidNetworkListManager)), 0, clsctxAll, //nolint:gosec // G103: the system's own way to take it
		uintptr(unsafe.Pointer(&iidNetworkCostManager)), uintptr(unsafe.Pointer(&manager))) //nolint:gosec // G103: the system's own way to take it
	if hr != 0 || manager == nil {
		return 0, false
	}
	this := uintptr(unsafe.Pointer(manager))                             //nolint:gosec // G103: a COM object is called by its table
	defer func() { _, _, _ = syscall.SyscallN(manager.vtbl[2], this) }() // IUnknown::Release
	var cost uint32
	hr, _, _ = syscall.SyscallN(manager.vtbl[3], this, uintptr(unsafe.Pointer(&cost)), 0) //nolint:gosec // G103: GetCost(pCost, NULL)
	return cost, hr == 0
}
