package sftp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Table over open-flag combinations against the operations a handle can
// receive, using the library's own client against InMemHandler().
// A handle opened without WRITE must never write, whatever other
// flags (APPEND/CREAT/TRUNC/EXCL) ride along; a READ|WRITE handle
// must still work both ways.
func TestRequestOpenAccessModeTable(t *testing.T) {
	cases := []struct {
		name      string
		pflags    uint32
		wantOpen  bool
		wantWrite bool
		wantRead  bool
	}{
		{"read", sshFxfRead, true, false, true},
		{"read_append", sshFxfRead | sshFxfAppend, true, false, true},
		{"read_creat", sshFxfRead | sshFxfCreat, true, false, true},
		{"read_trunc", sshFxfRead | sshFxfTrunc, true, false, true},
		{"read_excl", sshFxfRead | sshFxfExcl, true, false, true},
		{"write", sshFxfWrite, true, true, false},
		{"write_append", sshFxfWrite | sshFxfAppend, true, true, false},
		{"read_write", sshFxfRead | sshFxfWrite, true, true, true},
		{"read_write_append", sshFxfRead | sshFxfWrite | sshFxfAppend, true, true, true},
		{"append_alone", sshFxfAppend, false, false, false},
		{"creat_alone", sshFxfCreat, false, false, false},
		{"trunc_alone", sshFxfTrunc, false, false, false},
		{"none", 0, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := clientRequestServerPair(t)
			defer p.Close()
			_, err := putTestFile(p.cli, "/foo", "hello")
			require.NoError(t, err)

			f, err := p.cli.open("/foo", tc.pflags)
			if !tc.wantOpen {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			defer f.Close()

			_, werr := f.WriteAt([]byte("XYZ"), 0)
			if tc.wantWrite {
				assert.NoError(t, werr)
			} else {
				assert.Error(t, werr, "write on a handle opened without WRITE must be refused")
			}

			buf := make([]byte, 5)
			_, rerr := f.ReadAt(buf, 0)
			if tc.wantRead {
				assert.NoError(t, rerr)
			} else {
				assert.Error(t, rerr)
			}

			terr := f.Truncate(1)
			if tc.wantWrite {
				assert.NoError(t, terr)
			} else {
				assert.Error(t, terr, "fsetstat on a read handle must be refused")
			}

			got, err := getTestFile(p.cli, "/foo")
			require.NoError(t, err)
			if !tc.wantWrite {
				assert.Equal(t, []byte("hello"), got, "file must be unchanged after refused writes")
			}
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
		_, werr := f.WriteAt([]byte("nope"), 0)
		assert.Error(t, werr)
	}
	r := p.testHandler()
	if ff, ferr := r.fetch("/newfile"); ferr == nil {
		assert.Empty(t, ff.content)
	}
}
