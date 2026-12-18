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
	if stat.Flags&unix.MNT_RDONLY != 0 {
		flag |= openssh.MountFlagsReadOnly
	}
	if stat.Flags&unix.MNT_NOSUID != 0 {
		flag |= openssh.MountFlagsNoSUID
	}

	return &StatVFS{
		Bsize:   uint64(stat.Bsize),
		Frsize:  uint64(stat.Bsize), // fragment size is a linux thing; use block size here
		Blocks:  stat.Blocks,
		Bfree:   stat.Bfree,
		Bavail:  stat.Bavail,
		Files:   stat.Files,
		Ffree:   stat.Ffree,
		Favail:  stat.Ffree,                                                      // not sure how to calculate Favail
		Fsid:    uint64(uint64(stat.Fsid.Val[1])<<32 | uint64(stat.Fsid.Val[0])), // endianness?
		Flag:    flag,                                                            // SSH_FXE_STATVFS_ST_RDONLY and SSH_FXE_STATVFS_ST_NOSUID
		Namemax: 1024,                                                            // man 2 statfs shows: #define MAXPATHLEN      1024
	}, nil
}
