//go:build windows

package fsguard

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	tokenQuery                       = 0x0008
	tokenUserClass                   = 1
	seFileObject                     = 1
	daclSecurityInformation          = 0x00000004
	protectedDaclSecurityInformation = 0x80000000
	grantAccess                      = 1
	trusteeIsSID                     = 0
	trusteeIsUser                    = 1
	objectInheritAce                 = 0x1
	containerInheritAce              = 0x2
	fileAllAccess                    = 0x001F01FF
	seDACLProtected                  = 0x1000
)

var (
	advapi32                  = syscall.NewLazyDLL("advapi32.dll")
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentProcess     = kernel32.NewProc("GetCurrentProcess")
	procCloseHandle           = kernel32.NewProc("CloseHandle")
	procLocalFree             = kernel32.NewProc("LocalFree")
	procOpenProcessToken      = advapi32.NewProc("OpenProcessToken")
	procGetTokenInformation   = advapi32.NewProc("GetTokenInformation")
	procSetEntriesInAclW      = advapi32.NewProc("SetEntriesInAclW")
	procSetNamedSecurityInfoW = advapi32.NewProc("SetNamedSecurityInfoW")
	procGetNamedSecurityInfoW = advapi32.NewProc("GetNamedSecurityInfoW")
)

type windowsTrustee struct {
	MultipleTrustee          uintptr
	MultipleTrusteeOperation uint32
	TrusteeForm              uint32
	TrusteeType              uint32
	Name                     uintptr
}

type windowsExplicitAccess struct {
	Permissions uint32
	AccessMode  uint32
	Inheritance uint32
	Trustee     windowsTrustee
}

type windowsACLHeader struct {
	Revision byte
	Sbz1     byte
	AclSize  uint16
	AceCount uint16
	Sbz2     uint16
}

type windowsSecurityDescriptor struct {
	Revision byte
	Sbz1     byte
	Control  uint16
}

// Restrict replaces the directory DACL with one owner-only ACE. The ACE is
// inheritable by files and subdirectories and is protected from parent ACLs.
// Failure leaves the caller to discard the directory.
func Restrict(path string) error {
	sid, buffer, token, err := currentUserSID()
	if err != nil {
		return err
	}
	defer procCloseHandle.Call(token)
	defer runtime.KeepAlive(buffer)

	access := windowsExplicitAccess{
		Permissions: fileAllAccess,
		AccessMode:  grantAccess,
		Inheritance: objectInheritAce | containerInheritAce,
		Trustee: windowsTrustee{
			TrusteeForm: trusteeIsSID,
			TrusteeType: trusteeIsUser,
			Name:        sid,
		},
	}
	var acl uintptr
	status, _, _ := procSetEntriesInAclW.Call(
		1,
		uintptr(unsafe.Pointer(&access)),
		0,
		uintptr(unsafe.Pointer(&acl)),
	)
	if status != 0 {
		return fmt.Errorf("build owner-only access list: windows error %d", status)
	}
	defer procLocalFree.Call(acl)

	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	status, _, _ = procSetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		seFileObject,
		daclSecurityInformation|protectedDaclSecurityInformation,
		0,
		0,
		acl,
		0,
	)
	if status != 0 {
		return fmt.Errorf("apply owner-only directory ACL: windows error %d", status)
	}
	return nil
}

func currentUserSID() (uintptr, []byte, uintptr, error) {
	process, _, _ := procGetCurrentProcess.Call()
	var token uintptr
	ok, _, err := procOpenProcessToken.Call(process, tokenQuery, uintptr(unsafe.Pointer(&token)))
	if ok == 0 {
		return 0, nil, 0, fmt.Errorf("open process token: %w", err)
	}
	var needed uint32
	_, _, _ = procGetTokenInformation.Call(token, tokenUserClass, 0, 0, uintptr(unsafe.Pointer(&needed)))
	if needed == 0 {
		procCloseHandle.Call(token)
		return 0, nil, 0, fmt.Errorf("process token user size is unavailable")
	}
	buffer := make([]byte, needed)
	ok, _, err = procGetTokenInformation.Call(
		token,
		tokenUserClass,
		uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(needed),
		uintptr(unsafe.Pointer(&needed)),
	)
	if ok == 0 {
		procCloseHandle.Call(token)
		return 0, nil, 0, fmt.Errorf("read process token user: %w", err)
	}
	sid := *(*uintptr)(unsafe.Pointer(&buffer[0]))
	if sid == 0 {
		procCloseHandle.Call(token)
		return 0, nil, 0, fmt.Errorf("process token has no user SID")
	}
	return sid, buffer, token, nil
}

func directoryACL(path string) (aces int, protected bool, err error) {
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, false, err
	}
	var dacl, descriptor unsafe.Pointer
	status, _, _ := procGetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		seFileObject,
		daclSecurityInformation,
		0,
		0,
		uintptr(unsafe.Pointer(&dacl)),
		0,
		uintptr(unsafe.Pointer(&descriptor)),
	)
	if status != 0 {
		return 0, false, fmt.Errorf("read directory ACL: windows error %d", status)
	}
	defer procLocalFree.Call(uintptr(descriptor))
	if dacl == nil || descriptor == nil {
		return 0, false, fmt.Errorf("directory ACL is missing")
	}
	header := (*windowsACLHeader)(dacl)
	control := (*windowsSecurityDescriptor)(descriptor).Control
	return int(header.AceCount), control&seDACLProtected != 0, nil
}
