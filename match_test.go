package sftp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGlobLiteralPaths(t *testing.T) {
	p := clientRequestServerPair(t)
	defer p.Close()

	require.NoError(t, p.cli.Mkdir("/home"))
	_, err := putTestFile(p.cli, "/home/file", "")
	require.NoError(t, err)

	for _, pattern := range []string{
		"/home/", "home/", "./home/", "/home//", "/home/./", "/home/../home/",
		"/", ".", "/home", "home/file", "./home/file", "/home/file",
	} {
		t.Run(pattern, func(t *testing.T) {
			matches, err := p.cli.Glob(pattern)
			require.NoError(t, err)
			assert.Equal(t, []string{pattern}, matches)
		})
	}

	matches, err := p.cli.Glob("/missing")
	require.NoError(t, err)
	assert.Empty(t, matches)
	matches, err = p.cli.Glob("/home/*")
	require.NoError(t, err)
	assert.Equal(t, []string{"/home/file"}, matches)
	_, err = p.cli.Glob("[")
	assert.ErrorIs(t, err, ErrBadPattern)
	checkRequestServerAllocator(t, p)
}

// globDirServer answers every STAT with a directory and lists names, in the
// given order, for every directory that is opened.
func globDirServer(names ...string) func(typ fxp, id uint32) (fxp, []byte, bool) {
	listed := false
	return func(typ fxp, id uint32) (fxp, []byte, bool) {
		switch typ {
		case sshFxpStat, sshFxpLstat:
			b := marshalUint32(nil, id)
			b = marshalUint32(b, sshFileXferAttrPermissions)
			return sshFxpAttrs, marshalUint32(b, 0o40755), true
		case sshFxpOpendir:
			listed = false
			return sshFxpHandle, marshalString(marshalUint32(nil, id), "handle"), true
		case sshFxpReaddir:
			if listed {
				return sshFxpStatus, statusBody(marshalUint32(nil, id), sshFxEOF), true
			}
			listed = true
			b := marshalUint32(marshalUint32(nil, id), uint32(len(names)))
			for _, name := range names {
				b = dirEntry(b, name)
			}
			return sshFxpName, b, true
		case sshFxpClose:
			return sshFxpStatus, statusBody(marshalUint32(nil, id), sshFxOk), true
		default:
			return 0, nil, false
		}
	}
}

func TestGlobSortsMatches(t *testing.T) {
	// Servers list directories in no particular order (OpenSSH returns
	// readdir(3) order); Glob returns the matches of each directory in
	// lexicographical order, like filepath.Glob.
	c := startScriptedClient(t, globDirServer("c.txt", "a.txt", "b.log", "b.txt"))
	defer c.Close()

	matches, err := c.Glob("/dir/*.txt")
	require.NoError(t, err)
	assert.Equal(t, []string{"/dir/a.txt", "/dir/b.txt", "/dir/c.txt"}, matches)
}

func TestGlobBadPatternWithoutEntries(t *testing.T) {
	// A malformed pattern must be reported even when no directory entry is
	// compared against it.
	c := startScriptedClient(t, func(typ fxp, id uint32) (fxp, []byte, bool) {
		return sshFxpStatus, statusBody(marshalUint32(nil, id), sshFxNoSuchFile), true
	})
	defer c.Close()

	for _, pattern := range []string{"/missing/[", "/missing/*/[", "[/*", `/missing/a\`} {
		matches, err := c.Glob(pattern)
		assert.ErrorIs(t, err, ErrBadPattern, pattern)
		assert.Nil(t, matches, pattern)
	}
}
