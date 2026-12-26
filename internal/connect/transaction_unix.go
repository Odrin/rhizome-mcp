//go:build darwin || linux

package connect

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

type configDirectory struct {
	file *os.File
}

type configStage struct {
	parent    *configDirectory
	directory *os.File
	dirName   string
	file      *os.File
	fileName  string
	published bool
}

func openConfigDirectory(path string) (*configDirectory, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimPrefix(filepath.Clean(absolute), "/"), "/")
	if runtime.GOOS == "darwin" && len(parts) > 0 {
		parts, err = expandTrustedDarwinAlias(fd, parts)
		if err != nil {
			return nil, errors.Join(err, unix.Close(fd))
		}
	}
	for _, part := range parts {
		if part == "" {
			continue
		}
		next, openErr := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if errors.Is(openErr, unix.ENOENT) {
			if mkdirErr := unix.Mkdirat(fd, part, 0o755); mkdirErr != nil && !errors.Is(mkdirErr, unix.EEXIST) {
				return nil, errors.Join(fmt.Errorf("create config directory %q: %w", part, mkdirErr), unix.Close(fd))
			}
			next, openErr = unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		}
		if openErr != nil {
			return nil, errors.Join(fmt.Errorf("open config directory %q without following symlinks: %w", part, openErr), unix.Close(fd))
		}
		if closeErr := unix.Close(fd); closeErr != nil {
			return nil, errors.Join(closeErr, unix.Close(next))
		}
		fd = next
	}
	file := os.NewFile(uintptr(fd), absolute)
	if err := verifyConfigDirectory(file); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return &configDirectory{file: file}, nil
}

func expandTrustedDarwinAlias(root int, parts []string) ([]string, error) {
	part := parts[0]
	if part != "var" && part != "tmp" && part != "etc" {
		return parts, nil
	}
	var rootInfo, entry unix.Stat_t
	if err := unix.Fstat(root, &rootInfo); err != nil {
		return nil, err
	}
	if err := unix.Fstatat(root, part, &entry, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return parts, nil
		}
		return nil, err
	}
	if entry.Mode&unix.S_IFMT != unix.S_IFLNK {
		return parts, nil
	}
	if rootInfo.Uid != 0 || rootInfo.Mode&0o022 != 0 || entry.Uid != 0 {
		return nil, fmt.Errorf("untrusted system directory alias %q", part)
	}
	buf := make([]byte, 256)
	n, err := unix.Readlinkat(root, part, buf)
	if err != nil {
		return nil, err
	}
	if string(buf[:n]) != "private/"+part {
		return nil, fmt.Errorf("unrecognized system directory alias %q", part)
	}
	return append([]string{"private", part}, parts[1:]...), nil
}

func (dir *configDirectory) Close() error {
	return dir.file.Close()
}

func (dir *configDirectory) sync() error {
	return dir.file.Sync()
}

func (dir *configDirectory) openSource(name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.file.Fd()), name,
		unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open config without following symlinks", Path: name, Err: err}
	}
	file := os.NewFile(uintptr(fd), name)
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Nlink != 1 {
		return nil, errors.Join(errors.New("config destination must be a regular file with one link"), file.Close())
	}
	return file, nil
}

func (dir *configDirectory) sourceMatches(name string, source *os.File) error {
	if err := verifyConfigDirectory(dir.file); err != nil {
		return fmt.Errorf("config directory changed during update: %w", err)
	}
	current, err := dir.openSource(name)
	if source == nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err == nil {
			return errors.Join(errors.New("config destination appeared during update"), current.Close())
		}
		return err
	}
	if err != nil {
		return fmt.Errorf("config destination changed during update: %w", err)
	}
	originalInfo, originalErr := source.Stat()
	currentInfo, currentErr := current.Stat()
	closeErr := current.Close()
	if originalErr != nil || currentErr != nil || closeErr != nil {
		return errors.Join(originalErr, currentErr, closeErr)
	}
	if !os.SameFile(originalInfo, currentInfo) {
		return errors.New("config destination changed during update")
	}
	return nil
}

func (dir *configDirectory) createStage(_ bool) (*configStage, error) {
	for range 10 {
		path, err := newConfigTempPath(".")
		if err != nil {
			return nil, err
		}
		name := filepath.Base(path)
		stageDir, err := makePrivateConfigDirectory(int(dir.file.Fd()), name)
		if err != nil {
			if errors.Is(err, unix.EEXIST) {
				continue
			}
			return nil, err
		}
		stage := &configStage{parent: dir, directory: stageDir, dirName: name}
		if err := verifyPrivateConfigDirectory(stageDir); err != nil {
			return nil, errors.Join(err, stage.Close())
		}
		stage.fileName = "config"
		stage.file, err = createPrivateConfigFile(int(stageDir.Fd()), stage.fileName)
		if err != nil {
			return nil, errors.Join(err, stage.Close())
		}
		return stage, nil
	}
	return nil, errors.New("could not create a unique config staging directory")
}

func (stage *configStage) publish(name string, existing bool) error {
	if err := verifyConfigDirectory(stage.parent.file); err != nil {
		return fmt.Errorf("config directory changed during update: %w", err)
	}
	if err := verifyPrivateConfigDirectory(stage.directory); err != nil {
		return fmt.Errorf("config staging directory changed during update: %w", err)
	}
	if err := stage.verifyFile(); err != nil {
		return err
	}
	if err := publishConfigFile(int(stage.directory.Fd()), stage.fileName, int(stage.parent.file.Fd()), name, existing); err != nil {
		return err
	}
	stage.published = true
	return nil
}

func (stage *configStage) sync() error {
	return stage.directory.Sync()
}

func (stage *configStage) verifyFile() error {
	var current, opened unix.Stat_t
	if err := unix.Fstat(int(stage.file.Fd()), &opened); err != nil {
		return err
	}
	if err := unix.Fstatat(int(stage.directory.Fd()), stage.fileName, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("stat config staging file: %w", err)
	}
	if current.Mode&unix.S_IFMT != unix.S_IFREG || current.Nlink != 1 ||
		current.Dev != opened.Dev || current.Ino != opened.Ino {
		return errors.New("config staging file changed during update")
	}
	return nil
}

func unlinkOpenedConfigEntry(parent int, name string, opened int, flags int) error {
	var current, original unix.Stat_t
	if err := unix.Fstat(opened, &original); err != nil {
		return err
	}
	if err := unix.Fstatat(parent, name, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if current.Dev != original.Dev || current.Ino != original.Ino {
		return errors.New("config staging entry changed before cleanup")
	}
	return unix.Unlinkat(parent, name, flags)
}

func (stage *configStage) Close() error {
	var result error
	if stage.file != nil {
		if !stage.published {
			if err := stage.verifyFile(); err != nil {
				result = errors.Join(result, err)
			} else if err := unix.Unlinkat(int(stage.directory.Fd()), stage.fileName, 0); err != nil {
				result = errors.Join(result, fmt.Errorf("remove temporary config file: %w", err))
			}
		}
		result = errors.Join(result, stage.file.Close())
	}
	if stage.directory != nil {
		var current, opened unix.Stat_t
		parentErr := verifyConfigDirectory(stage.parent.file)
		statErr := unix.Fstatat(int(stage.parent.file.Fd()), stage.dirName, &current, unix.AT_SYMLINK_NOFOLLOW)
		openedErr := unix.Fstat(int(stage.directory.Fd()), &opened)
		if parentErr != nil || statErr != nil || openedErr != nil {
			result = errors.Join(result, parentErr, statErr, openedErr)
		} else if current.Dev != opened.Dev || current.Ino != opened.Ino {
			result = errors.Join(result, errors.New("config staging directory changed before cleanup"))
		} else if err := unix.Unlinkat(int(stage.parent.file.Fd()), stage.dirName, unix.AT_REMOVEDIR); err != nil {
			result = errors.Join(result, fmt.Errorf("remove config staging directory: %w", err))
		}
		result = errors.Join(result, stage.directory.Close())
	}
	return result
}

func readUnixSecurityAttributes(file *os.File, include func(string) bool) (map[string][]byte, error) {
	fd := int(file.Fd())
	size, err := unix.Flistxattr(fd, nil)
	if err != nil {
		return nil, err
	}
	if size > 1<<20 {
		return nil, errors.New("security attribute list exceeds maximum size")
	}
	list := make([]byte, size)
	if size > 0 {
		n, err := unix.Flistxattr(fd, list)
		if err != nil {
			return nil, err
		}
		list = list[:n]
	}
	result := make(map[string][]byte)
	for _, name := range strings.Split(string(list), "\x00") {
		if !include(name) {
			continue
		}
		size, err := unix.Fgetxattr(fd, name, nil)
		if err != nil {
			return nil, err
		}
		if size > 1<<20 {
			return nil, fmt.Errorf("security attribute %q exceeds maximum size", name)
		}
		value := make([]byte, size)
		if size > 0 {
			n, err := unix.Fgetxattr(fd, name, value)
			if err != nil {
				return nil, err
			}
			value = value[:n]
		}
		result[name] = value
	}
	return result, nil
}
