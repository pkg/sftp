package sftp_test

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/pkg/sftp"
)

const testPacket = 32768

func openTestFile(t *testing.T, concurrent bool, data []byte) (*sftp.File, string) {
	t.Helper()
	a, b := net.Pipe()
	srv, err := sftp.NewServer(b)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve() }()
	t.Cleanup(func() { a.Close(); srv.Close(); <-done })
	c, err := sftp.NewClientPipe(a, a, sftp.MaxPacket(testPacket), sftp.UseConcurrentReads(concurrent))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	path := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := c.OpenFile(path, os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f, path
}

func TestFileWriteToOffsetAfterCopy(t *testing.T) {
	for _, tc := range []struct {
		name        string
		concurrent  bool
		start, size int
	}{
		{"sequential", false, 0, testPacket + 1},
		{"aligned", true, 0, 2 * testPacket},
		{"tail_32769", true, 0, testPacket + 1},
		{"tail_65336", true, 0, 2*testPacket - 200},
		{"tail_65535", true, 0, 2*testPacket - 1},
		{"nonzero_start", true, 100, 2*testPacket + 500},
		{"at_eof", true, 2 * testPacket, 2 * testPacket},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, tc.size)
			for i := range data {
				data[i] = byte(i)
			}
			f, path := openTestFile(t, tc.concurrent, data)
			if tc.start > 0 {
				if _, err := f.Seek(int64(tc.start), io.SeekStart); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < 2; i++ {
				var dest bytes.Buffer
				n, err := f.WriteTo(&dest)
				want := int64(0)
				if i == 0 {
					want = int64(tc.size - tc.start)
				}
				if err != nil || n != want || !bytes.Equal(dest.Bytes(), data[tc.start:tc.start+int(n)]) {
					t.Fatalf("WriteTo #%d: n=%d want=%d err=%v", i+1, n, want, err)
				}
			}
			// Append without querying the position first.
			if n, err := f.Write([]byte{'Z'}); err != nil || n != 1 {
				t.Fatalf("Write: n=%d err=%v", n, err)
			}
			if pos, err := f.Seek(0, io.SeekCurrent); err != nil || pos != int64(tc.size+1) {
				t.Fatalf("position = %d, err=%v, want %d", pos, err, tc.size+1)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.size+1 || !bytes.Equal(got[:tc.size], data) || got[tc.size] != 'Z' {
				t.Fatalf("file length = %d, want %d with contiguous data", len(got), tc.size+1)
			}
		})
	}
}

func TestFileWriteToWriterError(t *testing.T) {
	data := make([]byte, testPacket+1)
	f, _ := openTestFile(t, true, data)
	werr := errors.New("write failed")
	calls := 0
	w := writeFunc(func(p []byte) (int, error) {
		calls++
		if calls == 2 {
			return 0, werr
		}
		return len(p), nil
	})
	n, err := f.WriteTo(w)
	if !errors.Is(err, werr) || n != testPacket {
		t.Fatalf("WriteTo: n=%d err=%v, want n=%d err=%v", n, err, testPacket, werr)
	}
}

type writeFunc func([]byte) (int, error)

func (f writeFunc) Write(p []byte) (int, error) { return f(p) }
