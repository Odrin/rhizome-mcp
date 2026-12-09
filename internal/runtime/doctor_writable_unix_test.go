//go:build linux || darwin

package runtime

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"rhizome-mcp/internal/clock"
	"rhizome-mcp/internal/projectconfig"

	"golang.org/x/sys/unix"
)

type doctorWritableGenerator string

func (generator doctorWritableGenerator) New() (string, error) {
	return string(generator), nil
}

func TestProjectDoctorQueryOnlyConnection(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "tasks.db")
	if err := os.WriteFile(databasePath, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "PRAGMA query_only = ON"); err != nil {
		t.Fatal(err)
	}

	message, err := checkDatabaseWritableConnection(context.Background(), conn, databasePath)
	if err == nil {
		t.Fatalf("checkDatabaseWritableConnection() unexpectedly succeeded: %q", message)
	}
	if message != "" {
		t.Fatalf("checkDatabaseWritableConnection() message = %q, want empty", message)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = checkDatabaseWritableConnection(canceled, conn, databasePath)
	if err != context.Canceled {
		t.Fatalf("checkDatabaseWritableConnection(canceled) error = %v, want context canceled", err)
	}
}

const (
	doctorFcntlChildEnv = "RHIZOME_DOCTOR_FCNTL_CHILD"
	doctorFcntlOffset   = int64(1 << 31)
)

func TestProjectDoctorPreservesParentFcntlLock(t *testing.T) {
	if databasePath := os.Getenv(doctorFcntlChildEnv); databasePath != "" {
		runDoctorFcntlChild(t, databasePath)
		return
	}

	repository := filepath.Join(t.TempDir(), "repository")
	if err := os.Mkdir(repository, 0o700); err != nil {
		t.Fatal(err)
	}
	dataRoot := filepath.Join(t.TempDir(), "application-data", "rhizome-mcp")
	if _, err := projectconfig.Initialize(repository, doctorWritableGenerator("01ARZ3NDEKTSV4RRFFQ69G5FAV"), dataRoot); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	project, err := OpenProject(context.Background(), Options{
		StartingPath: repository,
		DataRoot:     dataRoot,
		Clock:        clock.NewFakeClock(time.Date(2026, 7, 13, 12, 30, 45, 0, time.UTC)),
	})
	if err != nil {
		t.Fatalf("OpenProject() error = %v", err)
	}
	defer func() { _ = project.Close(context.Background()) }()

	lockFD, err := os.OpenFile(project.DatabasePath, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open parent lock file: %v", err)
	}
	defer lockFD.Close()
	lock := unix.Flock_t{
		Type:   unix.F_WRLCK,
		Whence: 0,
		Start:  doctorFcntlOffset,
		Len:    1,
	}
	if err := unix.FcntlFlock(lockFD.Fd(), unix.F_SETLK, &lock); err != nil {
		t.Fatalf("parent F_SETLK: %v", err)
	}
	defer func() {
		lock.Type = unix.F_UNLCK
		_ = unix.FcntlFlock(lockFD.Fd(), unix.F_SETLK, &lock)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProjectDoctorPreservesParentFcntlLock$")
	cmd.Env = append(os.Environ(), doctorFcntlChildEnv+"="+project.DatabasePath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdin.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	reader := bufio.NewReader(stdout)
	if result := probeDoctorFcntl(t, stdin, reader); result != "contended" {
		t.Fatalf("fcntl contention before Doctor = %q, want contended", result)
	}

	report, err := project.Doctor(context.Background(), DoctorOptions{})
	if err != nil {
		t.Fatalf("Doctor() error = %v (report=%+v)", err, report)
	}

	if result := probeDoctorFcntl(t, stdin, reader); result != "contended" {
		t.Fatalf("fcntl contention after Doctor = %q, want contended", result)
	}

	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("fcntl child process error = %v (stderr=%q)", err, stderr.String())
	}
}

func probeDoctorFcntl(t *testing.T, stdin io.WriteCloser, reader *bufio.Reader) string {
	t.Helper()
	if _, err := fmt.Fprintln(stdin, "probe"); err != nil {
		t.Fatalf("write child probe: %v", err)
	}
	result := make(chan string, 1)
	go func() {
		line, err := reader.ReadString('\n')
		if err != nil {
			result <- "error=" + err.Error()
			return
		}
		result <- string(bytes.TrimSpace([]byte(line)))
	}()
	select {
	case value := <-result:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for fcntl child probe")
		return ""
	}
}

func runDoctorFcntlChild(t *testing.T, databasePath string) {
	reader := bufio.NewScanner(os.Stdin)
	for reader.Scan() {
		if reader.Text() != "probe" {
			continue
		}
		fd, err := unix.Open(databasePath, unix.O_RDWR, 0)
		if err != nil {
			fmt.Printf("error=open:%v\n", err)
			continue
		}
		lock := unix.Flock_t{
			Type:   unix.F_WRLCK,
			Whence: 0,
			Start:  doctorFcntlOffset,
			Len:    1,
		}
		err = unix.FcntlFlock(uintptr(fd), unix.F_SETLK, &lock)
		if err != nil {
			if err == unix.EACCES || err == unix.EAGAIN {
				fmt.Println("contended")
			} else {
				fmt.Printf("error=fcntl:%v\n", err)
			}
			_ = unix.Close(fd)
			continue
		}
		lock.Type = unix.F_UNLCK
		_ = unix.FcntlFlock(uintptr(fd), unix.F_SETLK, &lock)
		_ = unix.Close(fd)
		fmt.Println("acquired")
	}
}
