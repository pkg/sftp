//go:build !windows
// +build !windows

package sftp

import (
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// expandTilde returns a path transform that maps "~" and "~/..." to home.
func expandTilde(home string) func(string) string {
	return func(p string) string {
		if p == "~" {
			return home
		}
		if rest, ok := strings.CutPrefix(p, "~/"); ok {
			return path.Join(home, rest)
		}
		return p
	}
}

func TestServer_toLocalPathWithPathTransform(t *testing.T) {
	tests := []struct {
		name        string
		withWorkDir string
		p           string
		want        string
	}{
		{
			name: "tilde",
			p:    "~",
			want: "/home/user",
		},
		{
			name: "tilde and file",
			p:    "~/file",
			want: "/home/user/file",
		},
		{
			name: "untouched relative path",
			p:    "file",
			want: "file",
		},
		{
			name: "untouched absolute path",
			p:    "/file",
			want: "/file",
		},
		{
			name:        "transformed path is not joined with workdir",
			withWorkDir: "/srv",
			p:           "~/file",
			want:        "/home/user/file",
		},
		{
			name:        "untouched relative path is joined with workdir",
			withWorkDir: "/srv",
			p:           "file",
			want:        "/srv/file",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Server{}
			require.NoError(t, WithPathTransform(expandTilde("/home/user"))(s))
			if tt.withWorkDir != "" {
				require.NoError(t, WithServerWorkingDirectory(tt.withWorkDir)(s))
			}

			require.Equal(t, tt.want, s.toLocalPath(tt.p))
		})
	}
}

func TestServerPathTransform(t *testing.T) {
	home := filepath.ToSlash(t.TempDir())

	client, server := clientServerPair(t, WithPathTransform(expandTilde(home)))
	defer client.Close()
	defer server.Close()

	f, err := client.Create("~/x")
	require.NoError(t, err)
	_, err = f.Write([]byte("hello"))
	require.NoError(t, err)
	require.NoError(t, f.Close())

	contents, err := os.ReadFile(filepath.Join(home, "x"))
	require.NoError(t, err)
	require.Equal(t, "hello", string(contents))

	info, err := client.Stat("~/x")
	require.NoError(t, err)
	require.Equal(t, int64(5), info.Size())

	r, err := client.Open("~/x")
	require.NoError(t, err)
	got, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.Equal(t, "hello", string(got))

	require.NoError(t, client.Rename("~/x", "~/y"))
	_, err = os.Stat(filepath.Join(home, "y"))
	require.NoError(t, err)

	resolved, err := client.RealPath("~/y")
	require.NoError(t, err)
	require.Equal(t, path.Join(home, "y"), resolved)

	require.NoError(t, client.Remove("~/y"))
	_, err = os.Stat(filepath.Join(home, "y"))
	require.True(t, os.IsNotExist(err))
}
