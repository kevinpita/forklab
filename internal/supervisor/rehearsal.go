package supervisor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// RehearsalHelper returns the helper installed alongside the running executable.
func RehearsalHelper() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	path := filepath.Join(filepath.Dir(exe), "forklab-rehearsal")
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("rehearsal helper: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("rehearsal helper %s is not an executable regular file", path)
	}
	return path, nil
}

type rehearsal struct {
	helper string
	dir    string
	lock   *os.File
	alive  *os.File
	log    *log.Logger
	cancel context.CancelFunc
	done   chan struct{}
}

func startRehearsal(dir string, specs []NodeSpec, lock *os.File, logger *log.Logger) (*rehearsal, error) {
	config := filepath.Join(dir, "rehearsal.json")
	info, err := os.Lstat(config)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !ownedByUser(info) {
		return nil, fmt.Errorf("%s must be a private file owned by the current user", config)
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !rootInfo.IsDir() || !ownedByUser(rootInfo) || rootInfo.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("rehearsal lab %s must be owned by the current user and not writable by others", dir)
	}
	if len(specs) != 4 {
		return nil, errors.New("rehearsal requires four host nodes")
	}
	for i, spec := range specs {
		home, err := filepath.EvalSymlinks(spec.Home)
		if err != nil {
			return nil, err
		}
		if spec.Container != nil || home != filepath.Join(root, fmt.Sprintf("node%d", i)) {
			return nil, fmt.Errorf("rehearsal node %d must use its own lab home on the host", i)
		}
	}
	helper, err := RehearsalHelper()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &rehearsal{helper: helper, dir: dir, lock: lock, log: logger, cancel: cancel, done: make(chan struct{})}
	cmd, err := r.start(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	go r.watch(ctx, cmd)
	return r, nil
}

func ownedByUser(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Getuid())
}

func (r *rehearsal) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.helper, args...)
	cmd.Stdout = r.log.Writer()
	cmd.Stderr = r.log.Writer()
	// Keep the supervisor lock until every helper has exited, including when
	// the supervisor itself is killed during a checkpoint-sensitive write.
	cmd.ExtraFiles = []*os.File{r.lock}
	return cmd
}

func (r *rehearsal) start(ctx context.Context) (*exec.Cmd, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	livenessReader, livenessWriter, err := os.Pipe()
	if err != nil {
		_ = writer.Close()
		return nil, err
	}
	defer func() { _ = livenessReader.Close() }()
	cmd := r.command(ctx, "serve", r.dir)
	cmd.ExtraFiles = append(cmd.ExtraFiles, writer, livenessReader)
	err = cmd.Start()
	_ = writer.Close()
	if err != nil {
		_ = livenessWriter.Close()
		return nil, fmt.Errorf("start rehearsal signer: %w", err)
	}
	ready := make(chan error, 1)
	go func() {
		var b [1]byte
		_, err := io.ReadFull(reader, b[:])
		if err == nil && b[0] != '1' {
			err = fmt.Errorf("unexpected readiness byte %q", b[0])
		}
		ready <- err
	}()
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	select {
	case err = <-ready:
	case <-ctx.Done():
		err = ctx.Err()
	case <-timer.C:
		err = errors.New("readiness timed out")
	}
	if err != nil {
		_ = livenessWriter.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("start rehearsal signer: %w", err)
	}
	r.alive = livenessWriter
	return cmd, nil
}

func (r *rehearsal) prepare(spec NodeSpec) error {
	cmd := r.command(context.Background(), "socket-prepare", spec.Home)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("prepare rehearsal signer socket: %w", err)
	}
	return nil
}

func (r *rehearsal) watch(ctx context.Context, cmd *exec.Cmd) {
	defer close(r.done)
	for {
		err := cmd.Wait()
		_ = r.alive.Close()
		if ctx.Err() != nil {
			return
		}
		r.log.Printf("rehearsal signer exited: %v; restarting", err)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			cmd, err = r.start(ctx)
			if err != nil {
				r.log.Printf("rehearsal signer restart: %v", err)
				continue
			}
			break
		}
	}
}

func (r *rehearsal) close() {
	r.cancel()
	<-r.done
}
