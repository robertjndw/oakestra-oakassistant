package runner

import "golang.org/x/sys/unix"

const auditArch = unix.AUDIT_ARCH_X86_64

// x32Bit marks the x32 ABI's syscall numbers, which reach the same kernel
// functions as the native ones under other numbers.
const x32Bit = 0x40000000

var archDeniedSyscalls = []uintptr{
	unix.SYS_IOPL, unix.SYS_IOPERM, unix.SYS__SYSCTL, unix.SYS_USELIB, unix.SYS_CREATE_MODULE,
}
