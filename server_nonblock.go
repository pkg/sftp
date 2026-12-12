//go:build !windows && !js && !wasip1
// +build !windows,!js,!wasip1

package sftp

import "syscall"

// openFlagNonblock keeps opens from blocking on FIFOs.
const openFlagNonblock = syscall.O_NONBLOCK
