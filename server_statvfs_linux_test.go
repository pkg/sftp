package sftp

import (
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/pkg/sftp/internal/encoding/ssh/filexfer/openssh"
)

func TestStatvfsFromStatfstFlags(t *testing.T) {
	const stValid = 0x20 // ST_VALID: Linux sets it in every statfs result

	for _, tt := range []struct {
		name string
		stat syscall.Statfs_t
		want uint64
	}{
		{"none", syscall.Statfs_t{Flags: stValid | unix.ST_RELATIME}, 0},
		{"read-only", syscall.Statfs_t{Flags: stValid | unix.ST_RDONLY}, openssh.MountFlagsReadOnly},
		{"nosuid", syscall.Statfs_t{Flags: stValid | unix.ST_NOSUID | unix.ST_NODEV}, openssh.MountFlagsNoSUID},
		{"both", syscall.Statfs_t{Flags: stValid | unix.ST_RDONLY | unix.ST_NOSUID | unix.ST_NOEXEC | unix.ST_NOATIME},
			openssh.MountFlagsReadOnly | openssh.MountFlagsNoSUID},
	} {
		t.Run(tt.name, func(t *testing.T) {
			vfs, err := statvfsFromStatfst(&tt.stat)
			require.NoError(t, err)
			assert.Equal(t, tt.want, vfs.Flag)
		})
	}
}

func TestStatvfsFromStatfstFsid(t *testing.T) {
	stat := &syscall.Statfs_t{Fsid: syscall.Fsid{X__val: [2]int32{-2, 0x0abcdef0}}}
	vfs, err := statvfsFromStatfst(stat)
	require.NoError(t, err)
	assert.Equal(t, uint64(0x0abcdef0fffffffe), vfs.Fsid)
}

func TestServerStatVFS(t *testing.T) {
	client, server := clientServerPair(t)
	defer client.Close()
	defer server.Close()

	dir := t.TempDir()
	vfs, err := client.StatVFS(dir)
	require.NoError(t, err)

	var stat syscall.Statfs_t
	require.NoError(t, syscall.Statfs(dir, &stat))

	var flags uint64
	if stat.Flags&unix.ST_RDONLY != 0 {
		flags |= openssh.MountFlagsReadOnly
	}
	if stat.Flags&unix.ST_NOSUID != 0 {
		flags |= openssh.MountFlagsNoSUID
	}
	assert.Equal(t, flags, vfs.Flag)
	assert.Equal(t, uint64(stat.Bsize), vfs.Bsize)
	assert.Equal(t, uint64(stat.Frsize), vfs.Frsize)
	assert.Equal(t, uint64(stat.Namelen), vfs.Namemax)
}
