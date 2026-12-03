package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/unix"
)

type workdayListener struct {
	*net.UnixListener
	lock *os.File
}

func openWorkdayListener(path string) (*workdayListener, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("workday socket path must be absolute")
	}
	dir := filepath.Dir(path)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("create workday directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("inspect workday directory: %w", err)
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm() != 0o700 || owner.Uid != uint32(os.Geteuid()) {
		return nil, errors.New("workday socket directory must be owned by the server user and have mode 0700")
	}
	fd, err := unix.Open(filepath.Join(dir, ".lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open workday lock: %w", err)
	}
	lock := os.NewFile(uintptr(fd), "workday lock")
	opened := false
	defer func() {
		if !opened {
			_ = lock.Close()
		}
	}()
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errors.New("GitLab workday is already active")
		}
		return nil, fmt.Errorf("lock workday socket: %w", err)
	}
	// An abruptly stopped process can leave its socket on the Docker volume.
	// The lock ensures this never removes a running server's socket.
	if stale, err := os.Lstat(path); err == nil {
		if stale.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("workday socket path is already occupied")
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove stale workday socket: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect workday socket: %w", err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("listen on workday socket: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("restrict workday socket: %w", err)
	}
	opened = true
	return &workdayListener{UnixListener: listener, lock: lock}, nil
}

func (l *workdayListener) Close() {
	_ = l.UnixListener.Close()
	_ = l.lock.Close()
}

// The hard deadline applies to every connection, including a client that
// remains open while the laptop sleeps. Recheck wall time after resuming.
func serveWorkday(ctx context.Context, deadline time.Time, listener *net.UnixListener, server *mcp.Server) error {
	day, cancel := context.WithCancel(ctx)
	ticker := time.NewTicker(time.Second)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-day.Done():
				return
			case <-ticker.C:
				if !time.Now().Before(deadline) {
					cancel()
					return
				}
			}
		}
	}()
	stop := context.AfterFunc(day, func() { _ = listener.Close() })
	var clients sync.WaitGroup
	defer func() {
		cancel()
		stop()
		clients.Wait()
	}()
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if day.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept workday connection: %w", err)
		}
		if !time.Now().Before(deadline) || day.Err() != nil {
			_ = conn.Close()
			return nil
		}
		clients.Go(func() {
			defer conn.Close()
			transport := workdayTransport{
				IOTransport: mcp.IOTransport{Reader: conn, Writer: nopCloseWriter{conn}},
				deadline:    deadline,
			}
			session, err := server.Connect(day, &transport, nil)
			if err != nil {
				return
			}
			stop := context.AfterFunc(day, func() { _ = conn.Close() })
			defer stop()
			_ = session.Wait()
		})
	}
}

type workdayTransport struct {
	mcp.IOTransport
	deadline time.Time
}

func (t *workdayTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := t.IOTransport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &workdayConnection{Connection: conn, deadline: t.deadline, id: rand.Text()}, nil
}

type workdayConnection struct {
	mcp.Connection
	deadline time.Time
	id       string
}

func (c *workdayConnection) SessionID() string { return c.id }

func (c *workdayConnection) Read(ctx context.Context) (jsonrpc.Message, error) {
	message, err := c.Connection.Read(ctx)
	if !time.Now().Before(c.deadline) {
		return nil, context.DeadlineExceeded
	}
	return message, err
}

// The same executable acts as Codex's stdin/stdout transport. This mode
// never loads a policy or credential and has no network role.
func runLocalConnector(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("connect-local", flag.ContinueOnError)
	socket := flags.String("socket", "", "private workday Unix socket")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if !filepath.IsAbs(*socket) || flags.NArg() != 0 {
		return errors.New("connect-local requires an absolute --socket path")
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	raw, err := dialer.DialContext(ctx, "unix", *socket)
	if err != nil {
		return errors.New("GitLab workday is inactive. Enable it before opening an MCP connection.")
	}
	conn := raw.(*net.UnixConn)
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		_ = conn.CloseWrite()
	}()
	_, err = io.Copy(os.Stdout, conn)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
