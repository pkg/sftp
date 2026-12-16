//go:build linux
// +build linux

package sftp

import (
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/pkg/sftp/internal/encoding/ssh/filexfer/openssh"
)

func statvfsFromStatfst(stat *syscall.Statfs_t) (*StatVFS, error) {
	// statvfs@openssh.com defines only these two flags; send none of the
	// platform's other mount flags.
	var flag uint64
	if stat.Flags&unix.ST_RDONLY != 0 {
		flag |= openssh.MountFlagsReadOnly
	}
	if stat.Flags&unix.ST_NOSUID != 0 {
		flag |= openssh.MountFlagsNoSUID
	}

	return &StatVFS{
		Bsize:   uint64(stat.Bsize),
		Frsize:  uint64(stat.Frsize),
		Blocks:  stat.Blocks,
		Bfree:   stat.Bfree,
		Bavail:  stat.Bavail,
		Files:   stat.Files,
		Ffree:   stat.Ffree,
		Favail:  stat.Ffree, // not sure how to calculate Favail
		Fsid:    uint64(uint32(stat.Fsid.X__val[1]))<<32 | uint64(uint32(stat.Fsid.X__val[0])),
		Flag:    flag, // SSH_FXE_STATVFS_ST_RDONLY and SSH_FXE_STATVFS_ST_NOSUID
		Namemax: uint64(stat.Namelen),
	}, nil
}
