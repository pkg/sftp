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

// rename renames oldpath to newpath, where the caller has already checked that newpath does not exist.
func (s *Server) rename(oldpath, newpath string) error {
	// The caller's check is racy, and os.Rename would replace a newpath created since then.
	// Like OpenSSH, link and then remove a regular file, as os.Link never replaces newpath.
	if fi, err := os.Lstat(oldpath); err == nil && fi.Mode().IsRegular() {
		err := os.Link(oldpath, newpath)
		if err == nil {
			if err := os.Remove(oldpath); err != nil {
				// Don't leave the file under both names.
				_ = os.Remove(newpath)
				return err
			}
			return nil
		}

		if errors.Is(err, fs.ErrExist) {
			return err
		}
	}

	// Anything but a regular file, or a file that can't be linked here because the filesystem
	// or the system doesn't allow it, is still renamed with the racy check.
	return os.Rename(oldpath, newpath)
}
