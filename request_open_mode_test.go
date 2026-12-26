package sftp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An open carrying READ but not WRITE is a read handle, whatever else
// rides along: APPEND, CREAT, TRUNC and EXCL grant no access mode.
// Writes and truncates on the handle are refused, reads succeed, and
// the file is left exactly as it was.
func TestRequestOpenReadOnly(t *testing.T) {
	cases := []struct {
		name   string
		pflags uint32
	}{
		{name: "read", pflags: sshFxfRead},
		{name: "read_append", pflags: sshFxfRead | sshFxfAppend},
		{name: "read_creat", pflags: sshFxfRead | sshFxfCreat},
		{name: "read_trunc", pflags: sshFxfRead | sshFxfTrunc},
		{name: "read_excl", pflags: sshFxfRead | sshFxfExcl},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := clientRequestServerPair(t)
			defer p.Close()
			_, err := putTestFile(p.cli, "/foo", "hello")
			require.NoError(t, err)

			f, err := p.cli.open("/foo", tc.pflags)
			require.NoError(t, err)
			defer f.Close()

			_, err = f.WriteAt([]byte("XYZ"), 0)
			assert.Error(t, err, "write on a handle opened without WRITE must be refused")

			err = f.Truncate(1)
			assert.Error(t, err, "fsetstat on a read handle must be refused")

			buf := make([]byte, 5)
			_, err = f.ReadAt(buf, 0)
			assert.NoError(t, err)
			assert.Equal(t, []byte("hello"), buf)

			got, err := getTestFile(p.cli, "/foo")
			require.NoError(t, err)
			assert.Equal(t, []byte("hello"), got, "file must be unchanged after refused writes")
		})
	}
}

// An open carrying WRITE but not READ is a write handle: writes and
// truncates succeed, reads are refused.
func TestRequestOpenWriteOnly(t *testing.T) {
	cases := []struct {
		name   string
		pflags uint32
	}{
		{name: "write", pflags: sshFxfWrite},
		{name: "write_append", pflags: sshFxfWrite | sshFxfAppend},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := clientRequestServerPair(t)
			defer p.Close()
			_, err := putTestFile(p.cli, "/foo", "hello")
			require.NoError(t, err)

			f, err := p.cli.open("/foo", tc.pflags)
			require.NoError(t, err)
			defer f.Close()

			buf := make([]byte, 5)
			_, err = f.ReadAt(buf, 0)
			assert.Error(t, err, "read on a handle opened without READ must be refused")

			_, err = f.WriteAt([]byte("XYZ"), 0)
			assert.NoError(t, err)

			err = f.Truncate(1)
			assert.NoError(t, err)

			got, err := getTestFile(p.cli, "/foo")
			require.NoError(t, err)
			assert.Equal(t, []byte("X"), got)
		})
	}
}

// An open carrying both READ and WRITE is a read-write handle: reads,
// writes and truncates all succeed.
func TestRequestOpenReadWrite(t *testing.T) {
	cases := []struct {
		name   string
		pflags uint32
	}{
		{name: "read_write", pflags: sshFxfRead | sshFxfWrite},
		{name: "read_write_append", pflags: sshFxfRead | sshFxfWrite | sshFxfAppend},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := clientRequestServerPair(t)
			defer p.Close()
			_, err := putTestFile(p.cli, "/foo", "hello")
			require.NoError(t, err)

			f, err := p.cli.open("/foo", tc.pflags)
			require.NoError(t, err)
			defer f.Close()

			buf := make([]byte, 5)
			_, err = f.ReadAt(buf, 0)
			assert.NoError(t, err)
			assert.Equal(t, []byte("hello"), buf)

			_, err = f.WriteAt([]byte("XYZ"), 0)
			assert.NoError(t, err)

			err = f.Truncate(1)
			assert.NoError(t, err)

			got, err := getTestFile(p.cli, "/foo")
			require.NoError(t, err)
			assert.Equal(t, []byte("X"), got)
		})
	}
}

// An open with neither READ nor WRITE is refused outright, as the
// plain Server answers EINVAL to the same flags: APPEND, CREAT or
// TRUNC alone grant no access mode.
func TestRequestOpenNoAccessMode(t *testing.T) {
	cases := []struct {
		name   string
		pflags uint32
	}{
		{name: "append_alone", pflags: sshFxfAppend},
		{name: "creat_alone", pflags: sshFxfCreat},
		{name: "trunc_alone", pflags: sshFxfTrunc},
		{name: "none", pflags: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := clientRequestServerPair(t)
			defer p.Close()
			_, err := putTestFile(p.cli, "/foo", "hello")
			require.NoError(t, err)

			_, err = p.cli.open("/foo", tc.pflags)
			assert.Error(t, err)

			got, err := getTestFile(p.cli, "/foo")
			require.NoError(t, err)
			assert.Equal(t, []byte("hello"), got, "file must be unchanged after a refused open")
		})
	}
}

// A new file can no longer be created and filled through a READ|CREAT open.
func TestRequestReadCreatDoesNotCreateWritableFile(t *testing.T) {
	p := clientRequestServerPair(t)
	defer p.Close()
	f, err := p.cli.open("/newfile", sshFxfRead|sshFxfCreat)
	if err == nil {
		defer f.Close()
		_, err := f.WriteAt([]byte("nope"), 0)
		assert.Error(t, err)
	}
	r := p.testHandler()
	if ff, err := r.fetch("/newfile"); err == nil {
		assert.Empty(t, ff.content)
	}
}
