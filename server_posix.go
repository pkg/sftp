//go:build !windows
// +build !windows

package sftp

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// errNotRegularFile is returned by a Server restricted to regular files.
var errNotRegularFile = fmt.Errorf("not a regular file: %w", ErrSSHFxPermissionDenied)

// isRegularOrDir reports whether a Server restricted to regular files may open the file.
func isRegularOrDir(fi fs.FileInfo) bool {
	// Directories are opened for SSH_FXP_OPENDIR.
	return fi.Mode().IsRegular() || fi.IsDir()
}

func (s *Server) openfile(path string, flag int, mode fs.FileMode) (file, error) {
	if !s.regularFilesOnly {
		return os.OpenFile(path, flag, mode)
	}

	// Refuse anything that isn't a regular file or directory before opening it, as opening
	// a FIFO blocks and opening a device node may reach the device.
	fi, err := os.Stat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	if err == nil && !isRegularOrDir(fi) {
		return nil, &os.PathError{Op: "open", Path: path, Err: errNotRegularFile}
	}

	// The check above is racy as the path may be swapped before the open, which
	// can't be prevented portably. So never block on the open and check what was
	// actually opened, a swapped in device node is still opened, then closed.
	f, err := os.OpenFile(path, flag|openFlagNonblock, mode)
	if err != nil {
		return nil, err
	}

	fi, err = f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}

	if !isRegularOrDir(fi) {
		_ = f.Close()
		return nil, &os.PathError{Op: "open", Path: path, Err: errNotRegularFile}
	}

	return f, nil
}

func (s *Server) lstat(name string) (os.FileInfo, error) {
	return os.Lstat(name)
}

func (s *Server) stat(name string) (os.FileInfo, error) {
	return os.Stat(name)
}
