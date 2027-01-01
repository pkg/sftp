package sftp

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func clientServerPair(t *testing.T, options ...ServerOption) (*Client, *Server) {
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	if *testAllocator {
		options = append(options, WithAllocator())
	}
	server, err := NewServer(struct {
		io.Reader
		io.WriteCloser
	}{sr, sw}, options...)
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	client, err := NewClientPipe(cr, cw)
	if err != nil {
		t.Fatalf("%+v\n", err)
	}
	return client, server
}

type sshFxpTestBadExtendedPacket struct {
	ID        uint32
	Extension string
	Data      string
}

func (p sshFxpTestBadExtendedPacket) id() uint32 { return p.ID }

func (p sshFxpTestBadExtendedPacket) MarshalBinary() ([]byte, error) {
	l := 4 + 1 + 4 + // uint32(length) + byte(type) + uint32(id)
		4 + len(p.Extension) +
		4 + len(p.Data)

	b := make([]byte, 4, l)
	b = append(b, sshFxpExtended)
	b = marshalUint32(b, p.ID)
	b = marshalString(b, p.Extension)
	b = marshalString(b, p.Data)

	return b, nil
}

func checkServerAllocator(t *testing.T, server *Server) {
	if server.pktMgr.alloc == nil {
		return
	}
	checkAllocatorBeforeServerClose(t, server.pktMgr.alloc)
	server.Close()
	checkAllocatorAfterServerClose(t, server.pktMgr.alloc)
}

// test that errors are sent back when we request an invalid extended packet operation
// this validates the following rfc draft is followed https://datatracker.ietf.org/doc/html/draft-ietf-secsh-filexfer-extensions-00
func TestInvalidExtendedPacket(t *testing.T) {
	client, server := clientServerPair(t)
	defer client.Close()
	defer server.Close()

	badPacket := sshFxpTestBadExtendedPacket{client.nextID(), "thisDoesn'tExist", "foobar"}
	typ, data, err := client.clientConn.sendPacket(context.Background(), nil, badPacket)
	if err != nil {
		t.Fatalf("unexpected error from sendPacket: %s", err)
	}
	if typ != sshFxpStatus {
		t.Fatalf("received non-FPX_STATUS packet: %v", typ)
	}

	err = unmarshalStatus(badPacket.id(), data)
	statusErr, ok := err.(*StatusError)
	if !ok {
		t.Fatal("failed to convert error from unmarshalStatus to *StatusError")
	}
	if statusErr.Code != sshFxOPUnsupported {
		t.Errorf("statusErr.Code => %d, wanted %d", statusErr.Code, sshFxOPUnsupported)
	}
	checkServerAllocator(t, server)
}

// test that server handles concurrent requests correctly
func TestConcurrentRequests(t *testing.T) {
	skipIfWindows(t)
	var filename string
	switch runtime.GOOS {
	case "plan9":
		filename = "/lib/ndb/local"
	case "zos":
		filename = "/etc/.shrc"
	default:
		filename = "/etc/passwd"
	}
	client, server := clientServerPair(t)
	defer client.Close()
	defer server.Close()

	concurrency := 2
	var wg sync.WaitGroup
	wg.Add(concurrency)

	for i := 0; i < concurrency; i++ {
		go func() {
			defer wg.Done()

			for j := 0; j < 1024; j++ {
				f, err := client.Open(filename)
				if err != nil {
					t.Errorf("failed to open file: %v", err)
					continue
				}
				if err := f.Close(); err != nil {
					t.Errorf("failed t close file: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	checkServerAllocator(t, server)
}

// Test error conversion
func TestStatusFromError(t *testing.T) {
	type test struct {
		err error
		pkt *sshFxpStatusPacket
	}
	tpkt := func(id, code uint32) *sshFxpStatusPacket {
		return &sshFxpStatusPacket{
			ID:          id,
			StatusError: StatusError{Code: code},
		}
	}
	testCases := []test{
		{syscall.ENOENT, tpkt(1, sshFxNoSuchFile)},
		{&os.PathError{Err: syscall.ENOENT},
			tpkt(2, sshFxNoSuchFile)},
		{&os.PathError{Err: errors.New("foo")}, tpkt(3, sshFxFailure)},
		{ErrSSHFxEOF, tpkt(4, sshFxEOF)},
		{ErrSSHFxOpUnsupported, tpkt(5, sshFxOPUnsupported)},
		{io.EOF, tpkt(6, sshFxEOF)},
		{os.ErrNotExist, tpkt(7, sshFxNoSuchFile)},
		{connectionLostError(io.EOF), tpkt(8, sshFxConnectionLost)},
	}
	for _, tc := range testCases {
		tc.pkt.StatusError.msg = tc.err.Error()
		assert.Equal(t, tc.pkt, statusFromError(tc.pkt.ID, tc.err))
	}
}

// This was written to test a race b/w open immediately followed by a stat.
// Previous to this the Open would trigger the use of a worker pool, then the
// stat packet would come in an hit the pool and return faster than the open
// (returning a file-not-found error).
// The below by itself wouldn't trigger the race however, I needed to add a
// small sleep in the openpacket code to trigger the issue. I wanted to add a
// way to inject that in the code but right now there is no good place for it.
// I'm thinking after I convert the server into a request-server backend I
// might be able to do something with the runWorker method passed into the
// packet manager. But with the 2 implementations fo the server it just doesn't
// fit well right now.
func TestOpenStatRace(t *testing.T) {
	client, server := clientServerPair(t)
	defer client.Close()
	defer server.Close()

	// openpacket finishes to fast to trigger race in tests
	// need to add a small sleep on server to openpackets somehow
	tmppath := path.Join(os.TempDir(), "stat_race")
	pflags := toPflags(os.O_RDWR | os.O_CREATE | os.O_TRUNC)
	ch := make(chan result, 3)
	id1 := client.nextID()
	id2 := client.nextID()
	client.dispatchRequest(ch, &sshFxpOpenPacket{
		ID:     id1,
		Path:   tmppath,
		Pflags: pflags,
	})
	client.dispatchRequest(ch, &sshFxpLstatPacket{
		ID:   id2,
		Path: tmppath,
	})
	testreply := func(id uint32) {
		r := <-ch
		require.NoError(t, r.err)
		switch r.typ {
		case sshFxpAttrs, sshFxpHandle: // ignore
		case sshFxpStatus:
			err := normaliseError(unmarshalStatus(id, r.data))
			assert.NoError(t, err, "race hit, stat before open")
		default:
			t.Fatal("unexpected type:", r.typ)
		}
	}
	testreply(id1)
	testreply(id2)
	os.Remove(tmppath)
	checkServerAllocator(t, server)
}

func TestOpenWithPermissions(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	skipIfWindows(t)

	client, server := clientServerPair(t)
	defer client.Close()
	defer server.Close()

	tmppath := path.Join(os.TempDir(), "open_permissions")
	defer os.Remove(tmppath)

	pflags := toPflags(os.O_RDWR | os.O_CREATE | os.O_TRUNC)

	id1 := client.nextID()
	id2 := client.nextID()

	typ, data, err := client.sendPacket(ctx, nil, &sshFxpOpenPacket{
		ID:     id1,
		Path:   tmppath,
		Pflags: pflags,
		Flags:  sshFileXferAttrPermissions,
		Attrs: &FileStat{
			Mode: 0o745,
		},
	})
	if err != nil {
		t.Fatal("unexpected error:", err)
	}
	switch typ {
	case sshFxpHandle:
		// do nothing, we can just leave the handle open.
	case sshFxpStatus:
		t.Fatal("unexpected status:", normaliseError(unmarshalStatus(id1, data)))
	default:
		t.Fatal("unpexpected packet type:", unimplementedPacketErr(typ))
	}

	stat, err := os.Stat(tmppath)
	if err != nil {
		t.Fatal("unexpected error:", err)
	}

	if stat.Mode()&os.ModePerm != 0o745 {
		t.Errorf("stat.Mode() = %v was expecting 0o745", stat.Mode())
	}

	// Existing files should not have their permissions changed.
	typ, data, err = client.sendPacket(ctx, nil, &sshFxpOpenPacket{
		ID:     id2,
		Path:   tmppath,
		Pflags: pflags,
		Flags:  sshFileXferAttrPermissions,
		Attrs: &FileStat{
			Mode: 0o755,
		},
	})
	if err != nil {
		t.Fatal("unexpected error:", err)
	}
	switch typ {
	case sshFxpHandle:
		// do nothing, we can just leave the handle open.
	case sshFxpStatus:
		t.Fatal("unexpected status:", normaliseError(unmarshalStatus(id2, data)))
	default:
		t.Fatal("unpexpected packet type:", unimplementedPacketErr(typ))
	}

	if stat.Mode()&os.ModePerm != 0o745 {
		t.Errorf("stat.Mode() = %v, was expecting unchanged 0o745", stat.Mode())
	}

	checkServerAllocator(t, server)
}

func TestMkdirWithPermissions(t *testing.T) {
	skipIfWindows(t)

	client, server := clientServerPair(t)
	defer client.Close()
	defer server.Close()

	dir := path.Join(t.TempDir(), "private")

	id := client.nextID()
	typ, data, err := client.sendPacket(context.Background(), nil, &sshFxpMkdirPacket{
		ID:    id,
		Path:  dir,
		Flags: sshFileXferAttrPermissions,
		Attrs: &FileStat{
			Mode: 0o700,
		},
	})
	require.NoError(t, err)
	require.EqualValues(t, sshFxpStatus, typ)
	require.NoError(t, normaliseError(unmarshalStatus(id, data)))

	stat, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), stat.Mode()&os.ModePerm)

	checkServerAllocator(t, server)
}

// Ensure that a read-only server rejects requests that modify the filesystem
// even when they do not ask for write access.
func TestReadOnlyServerRejectsWrites(t *testing.T) {
	skipIfWindows(t)

	client, server := clientServerPair(t, ReadOnly())
	defer client.Close()
	defer server.Close()

	dir := t.TempDir()
	existing := path.Join(dir, "existing")
	require.NoError(t, os.WriteFile(existing, []byte("content"), 0o644))

	// hardlink@openssh.com
	link := path.Join(dir, "link")
	assert.Error(t, client.Link(existing, link))
	assert.NoFileExists(t, link)

	// SSH_FXF_READ|SSH_FXF_CREAT
	created := path.Join(dir, "created")
	if f, err := client.OpenFile(created, os.O_RDONLY|os.O_CREATE); err == nil {
		f.Close()
		t.Error("expected error opening with O_CREATE on a read-only server")
	}
	assert.NoFileExists(t, created)

	// SSH_FXF_READ|SSH_FXF_TRUNC
	if f, err := client.OpenFile(existing, os.O_RDONLY|os.O_TRUNC); err == nil {
		f.Close()
		t.Error("expected error opening with O_TRUNC on a read-only server")
	}
	b, err := os.ReadFile(existing)
	require.NoError(t, err)
	assert.Equal(t, "content", string(b))

	// Plain reads must still work.
	f, err := client.Open(existing)
	require.NoError(t, err)
	f.Close()
}

// Ensure that SSH_FXP_RENAME does not replace an existing file,
// matching the protocol and OpenSSH. posix-rename@openssh.com is the overwriting form.
func TestRenameDoesNotOverwrite(t *testing.T) {
	client, server := clientServerPair(t)
	defer client.Close()
	defer server.Close()

	dir := t.TempDir()
	oldpath := path.Join(dir, "old")
	newpath := path.Join(dir, "new")
	require.NoError(t, os.WriteFile(oldpath, []byte("old"), 0o644))
	require.NoError(t, os.WriteFile(newpath, []byte("new"), 0o644))

	assert.Error(t, client.Rename(oldpath, newpath))

	b, err := os.ReadFile(oldpath)
	require.NoError(t, err)
	assert.Equal(t, "old", string(b))
	b, err = os.ReadFile(newpath)
	require.NoError(t, err)
	assert.Equal(t, "new", string(b))

	// Renaming onto a path that does not exist still works.
	require.NoError(t, os.Remove(newpath))
	require.NoError(t, client.Rename(oldpath, newpath))
	assert.NoFileExists(t, oldpath)
	b, err = os.ReadFile(newpath)
	require.NoError(t, err)
	assert.Equal(t, "old", string(b))

	// posix-rename@openssh.com may overwrite.
	require.NoError(t, os.WriteFile(oldpath, []byte("posix"), 0o644))
	require.NoError(t, client.PosixRename(oldpath, newpath))
	assert.NoFileExists(t, oldpath)
	b, err = os.ReadFile(newpath)
	require.NoError(t, err)
	assert.Equal(t, "posix", string(b))

	checkServerAllocator(t, server)
}

// Ensure that only one of several sessions renaming to the same new path succeeds,
// and that the files of the others are left alone.
func TestRenameDoesNotOverwriteConcurrent(t *testing.T) {
	// On Windows, the check for an existing file is not atomic.
	skipIfWindows(t)

	// A session handles its own renames one at a time, so each of these needs a server of its own.
	var clients [4]*Client
	for i := range clients {
		client, server := clientServerPair(t)
		defer client.Close()
		defer server.Close()
		clients[i] = client
	}

	for range 100 {
		dir := t.TempDir()
		newpath := path.Join(dir, "new")

		var oldpaths [len(clients)]string
		for i := range oldpaths {
			oldpaths[i] = path.Join(dir, strconv.Itoa(i))
			require.NoError(t, os.WriteFile(oldpaths[i], []byte(oldpaths[i]), 0o644))
		}

		var errs [len(clients)]error
		var wg sync.WaitGroup
		for i, client := range clients {
			wg.Go(func() {
				errs[i] = client.Rename(oldpaths[i], newpath)
			})
		}
		wg.Wait()

		var succeeded int
		for i, err := range errs {
			name := oldpaths[i]
			if err == nil {
				succeeded++
				assert.NoFileExists(t, oldpaths[i])
				name = newpath
			}

			b, err := os.ReadFile(name)
			require.NoError(t, err)
			require.Equal(t, oldpaths[i], string(b))
		}
		require.Equal(t, 1, succeeded)
	}
}

// Ensure that SSH_FXP_RENAME still moves what cannot be hard linked, or should not be.
func TestRenameDirectoryAndSymlink(t *testing.T) {
	skipIfWindows(t)

	client, server := clientServerPair(t)
	defer client.Close()
	defer server.Close()

	dir := t.TempDir()

	olddir := path.Join(dir, "olddir")
	newdir := path.Join(dir, "newdir")
	require.NoError(t, os.Mkdir(olddir, 0o755))
	require.NoError(t, os.WriteFile(path.Join(olddir, "file"), []byte("content"), 0o644))

	require.NoError(t, client.Rename(olddir, newdir))
	assert.NoDirExists(t, olddir)
	assert.FileExists(t, path.Join(newdir, "file"))

	oldlink := path.Join(dir, "oldlink")
	newlink := path.Join(dir, "newlink")
	require.NoError(t, os.Symlink("newdir/file", oldlink))

	require.NoError(t, client.Rename(oldlink, newlink))
	_, err := os.Lstat(oldlink)
	assert.ErrorIs(t, err, os.ErrNotExist)
	target, err := os.Readlink(newlink)
	require.NoError(t, err)
	assert.Equal(t, "newdir/file", target)

	checkServerAllocator(t, server)
}

// Ensure that SSH_FXP_RENAME does not leave the file under both names when the old one cannot be removed.
func TestRenameCannotRemoveOld(t *testing.T) {
	skipIfWindows(t)
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}

	client, server := clientServerPair(t)
	defer client.Close()
	defer server.Close()

	dir := t.TempDir()
	readonly := path.Join(dir, "readonly")
	oldpath := path.Join(readonly, "old")
	newpath := path.Join(dir, "new")
	require.NoError(t, os.Mkdir(readonly, 0o755))
	require.NoError(t, os.WriteFile(oldpath, []byte("old"), 0o644))
	require.NoError(t, os.Chmod(readonly, 0o555))
	defer os.Chmod(readonly, 0o755)

	assert.ErrorIs(t, client.Rename(oldpath, newpath), os.ErrPermission)
	assert.FileExists(t, oldpath)
	assert.NoFileExists(t, newpath)

	checkServerAllocator(t, server)
}

// Ensure that proper error codes are returned for non existent files, such
// that they are mapped back to a 'not exists' error on the client side.
func TestStatNonExistent(t *testing.T) {
	client, server := clientServerPair(t)
	defer client.Close()
	defer server.Close()

	for _, file := range []string{"/doesnotexist", "/doesnotexist/a/b"} {
		_, err := client.Stat(file)
		if !os.IsNotExist(err) {
			t.Errorf("expected 'does not exist' err for file %q.  got: %v", file, err)
		}
	}
}

func TestServerWithBrokenClient(t *testing.T) {
	validInit := sp(&sshFxInitPacket{Version: 3})
	brokenOpen := sp(&sshFxpOpenPacket{Path: "foo"})
	brokenOpen = brokenOpen[:len(brokenOpen)-2]

	for _, clientInput := range [][]byte{
		// Packet length zero (never valid). This used to crash the server.
		{0, 0, 0, 0},
		append(validInit, 0, 0, 0, 0),

		// Client hangs up mid-packet.
		append(validInit, brokenOpen...),
	} {
		srv, err := NewServer(struct {
			io.Reader
			io.WriteCloser
		}{
			bytes.NewReader(clientInput),
			&sink{},
		})
		require.NoError(t, err)

		err = srv.Serve()
		assert.Error(t, err)
		srv.Close()
	}
}

func TestServerDoesNotExecuteMalformedPacket(t *testing.T) {
	dir := path.Join(t.TempDir(), "should-not-exist")

	// A mkdir packet with its trailing attrs flags cut off: the path parses,
	// but the packet as a whole is malformed and must not be executed.
	mkdir := sp(&sshFxpMkdirPacket{ID: 1, Path: dir})
	mkdir = mkdir[:len(mkdir)-4]
	binary.BigEndian.PutUint32(mkdir, uint32(len(mkdir)-4))

	srv, err := NewServer(struct {
		io.Reader
		io.WriteCloser
	}{
		bytes.NewReader(append(sp(&sshFxInitPacket{Version: 3}), mkdir...)),
		&sink{},
	})
	require.NoError(t, err)

	err = srv.Serve()
	assert.ErrorIs(t, err, errShortPacket)
	srv.Close()

	_, err = os.Stat(dir)
	assert.True(t, os.IsNotExist(err), "malformed mkdir was executed: %v", err)
}
