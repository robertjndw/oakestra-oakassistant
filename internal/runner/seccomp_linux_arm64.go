package runner

import "golang.org/x/sys/unix"

const auditArch = unix.AUDIT_ARCH_AARCH64

// x32Bit is amd64 only.
const x32Bit = 0

var archDeniedSyscalls []uintptr
