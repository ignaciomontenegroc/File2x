package process

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Result struct {
	Stdout string
	Stderr string
}

type Runner interface {
	Run(ctx context.Context, env []string, executable string, args ...string) (Result, error)
}

type Spec struct {
	Dir            string
	Env            []string
	ReplaceEnv     bool
	MaxOutputBytes int
	WatchDir       string
	MaxDiskBytes   int64
	Redact         []string
}

type SpecRunner interface {
	RunSpec(ctx context.Context, spec Spec, executable string, args ...string) (Result, error)
}

type LimitError struct{ Message string }

func (e *LimitError) Error() string { return e.Message }

// StreamingRunner is implemented by runners that can expose stdout one line at
// a time while still preserving the complete process result.
type StreamingRunner interface {
	RunStreaming(ctx context.Context, env []string, executable string, onStdoutLine func(string), args ...string) (Result, error)
}

// WatchedStreamingRunner is implemented by runners that can stream stdout and
// stop the process when a directory exceeds a disk cap.
type WatchedStreamingRunner interface {
	RunStreamingWatched(ctx context.Context, env []string, executable string, onStdoutLine func(string), watchDir string, maxDiskBytes int64, args ...string) (Result, error)
}

// InteractiveRunner is implemented by runners that can inherit stdin while
// keeping child output off the caller's stdout contract.
type InteractiveRunner interface {
	RunInteractive(ctx context.Context, env []string, executable string, args ...string) (Result, error)
}

type DirectRunner struct{}

// maxDirectOutputBytes caps stdout/stderr capture for DirectRunner.Run and
// related probe/interactive helpers so a hostile PATH binary cannot OOM the
// process via unbounded diagnostic output.
const maxDirectOutputBytes = 4 << 20

func (DirectRunner) RunSpec(ctx context.Context, spec Spec, executable string, args ...string) (Result, error) {
	cmd := exec.Command(executable, args...)
	cmd.Dir = spec.Dir
	if spec.ReplaceEnv {
		cmd.Env = append([]string(nil), spec.Env...)
	} else {
		cmd.Env = append(os.Environ(), spec.Env...)
	}
	maxOutput := spec.MaxOutputBytes
	if maxOutput <= 0 {
		maxOutput = 64 << 10
	}
	stdout, stderr := newTailBuffer(maxOutput), newTailBuffer(maxOutput)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	configureProcessTree(cmd)
	if err := cmd.Start(); err != nil {
		return finish(ctx, executable, Result{}, err)
	}
	tree, err := attachProcessTree(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return Result{}, fmt.Errorf("contain process tree %q: %w", executable, err)
	}
	defer tree.Close()
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	var ticker *time.Ticker
	var ticks <-chan time.Time
	if spec.WatchDir != "" && spec.MaxDiskBytes > 0 {
		ticker = time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		ticks = ticker.C
	}
	result := func() Result {
		return Result{Stdout: redactOutput(stdout.String(), spec.Redact), Stderr: redactOutput(stderr.String(), spec.Redact)}
	}
	for {
		select {
		case runErr := <-wait:
			return finish(ctx, executable, result(), runErr)
		case <-ctx.Done():
			_ = tree.Kill()
			<-wait
			return result(), ctx.Err()
		case <-ticks:
			used, walkErr := directoryBytes(spec.WatchDir)
			if walkErr != nil || used > spec.MaxDiskBytes {
				_ = tree.Kill()
				<-wait
				if walkErr != nil {
					return result(), &LimitError{Message: "cannot enforce transaction disk limit: " + walkErr.Error()}
				}
				return result(), &LimitError{Message: fmt.Sprintf("transaction disk use %d exceeds %d bytes", used, spec.MaxDiskBytes)}
			}
		}
	}
}

func (DirectRunner) Run(ctx context.Context, env []string, executable string, args ...string) (Result, error) {
	cmd := exec.Command(executable, args...)
	cmd.Env = append(os.Environ(), env...)
	stdout, stderr := newTailBuffer(maxDirectOutputBytes), newTailBuffer(maxDirectOutputBytes)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	configureProcessTree(cmd)
	if err := cmd.Start(); err != nil {
		return finish(ctx, executable, Result{}, err)
	}
	tree, err := attachProcessTree(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return Result{}, fmt.Errorf("contain process tree %q: %w", executable, err)
	}
	defer tree.Close()
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	result := func() Result {
		return Result{Stdout: stdout.String(), Stderr: stderr.String()}
	}
	for {
		select {
		case runErr := <-wait:
			return finish(ctx, executable, result(), runErr)
		case <-ctx.Done():
			_ = tree.Kill()
			<-wait
			return result(), ctx.Err()
		}
	}
}

func (DirectRunner) RunStreaming(ctx context.Context, env []string, executable string, onStdoutLine func(string), args ...string) (Result, error) {
	return DirectRunner{}.RunStreamingWatched(ctx, env, executable, onStdoutLine, "", 0, args...)
}

func (DirectRunner) RunStreamingWatched(ctx context.Context, env []string, executable string, onStdoutLine func(string), watchDir string, maxDiskBytes int64, args ...string) (Result, error) {
	cmd := exec.Command(executable, args...)
	cmd.Env = append(os.Environ(), env...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, fmt.Errorf("open process %q stdout: %w", executable, err)
	}
	stderr := newTailBuffer(maxDirectOutputBytes)
	cmd.Stderr = stderr
	configureProcessTree(cmd)
	if err := cmd.Start(); err != nil {
		return finish(ctx, executable, Result{Stderr: stderr.String()}, err)
	}
	tree, err := attachProcessTree(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return Result{}, fmt.Errorf("contain process tree %q: %w", executable, err)
	}
	defer tree.Close()
	stdoutCopy := newTailBuffer(maxDirectOutputBytes)
	type streamOutcome struct {
		scanErr error
		waitErr error
	}
	done := make(chan streamOutcome, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := scanner.Text()
			_, _ = stdoutCopy.Write([]byte(line))
			_, _ = stdoutCopy.Write([]byte{'\n'})
			if onStdoutLine != nil {
				onStdoutLine(line)
			}
		}
		done <- streamOutcome{scanErr: scanner.Err(), waitErr: cmd.Wait()}
	}()
	result := func() Result {
		return Result{Stdout: stdoutCopy.String(), Stderr: stderr.String()}
	}
	var ticker *time.Ticker
	var ticks <-chan time.Time
	if watchDir != "" && maxDiskBytes > 0 {
		ticker = time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		ticks = ticker.C
	}
	for {
		select {
		case outcome := <-done:
			out := result()
			if outcome.scanErr != nil && outcome.waitErr == nil {
				return out, fmt.Errorf("read process %q stdout: %w", executable, outcome.scanErr)
			}
			return finish(ctx, executable, out, outcome.waitErr)
		case <-ctx.Done():
			_ = tree.Kill()
			<-done
			return result(), ctx.Err()
		case <-ticks:
			used, walkErr := directoryBytes(watchDir)
			if walkErr != nil || used > maxDiskBytes {
				_ = tree.Kill()
				<-done
				if walkErr != nil {
					return result(), &LimitError{Message: "cannot enforce transaction disk limit: " + walkErr.Error()}
				}
				return result(), &LimitError{Message: fmt.Sprintf("transaction disk use %d exceeds %d bytes", used, maxDiskBytes)}
			}
		}
	}
}

func (DirectRunner) RunInteractive(ctx context.Context, env []string, executable string, args ...string) (Result, error) {
	cmd := exec.Command(executable, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = os.Stdin
	stdout, stderr := newTailBuffer(maxDirectOutputBytes), newTailBuffer(maxDirectOutputBytes)
	cmd.Stdout = io.MultiWriter(os.Stderr, stdout)
	cmd.Stderr = io.MultiWriter(os.Stderr, stderr)
	configureProcessTree(cmd)
	if err := cmd.Start(); err != nil {
		return finish(ctx, executable, Result{}, err)
	}
	tree, err := attachProcessTree(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return Result{}, fmt.Errorf("contain process tree %q: %w", executable, err)
	}
	defer tree.Close()
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	result := func() Result {
		return Result{Stdout: stdout.String(), Stderr: stderr.String()}
	}
	for {
		select {
		case runErr := <-wait:
			return finish(ctx, executable, result(), runErr)
		case <-ctx.Done():
			_ = tree.Kill()
			<-wait
			return result(), ctx.Err()
		}
	}
}

func finish(ctx context.Context, executable string, result Result, err error) (Result, error) {
	if err == nil {
		return result, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.Canceled) {
		return result, ctx.Err()
	}
	message := strings.TrimSpace(result.Stderr)
	if message == "" {
		message = err.Error()
	}
	return result, fmt.Errorf("process %q failed: %s", executable, message)
}

type tailBuffer struct {
	mu        sync.Mutex
	data      []byte
	maximum   int
	truncated bool
}

func newTailBuffer(maximum int) *tailBuffer { return &tailBuffer{maximum: maximum} }

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	original := len(p)
	if len(p) >= b.maximum {
		b.data = append(b.data[:0], p[len(p)-b.maximum:]...)
		b.truncated = true
		return original, nil
	}
	if overflow := len(b.data) + len(p) - b.maximum; overflow > 0 {
		copy(b.data, b.data[overflow:])
		b.data = b.data[:len(b.data)-overflow]
		b.truncated = true
	}
	b.data = append(b.data, p...)
	return original, nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.truncated {
		return "[diagnostic output truncated]\n" + string(b.data)
	}
	return string(b.data)
}

func redactOutput(value string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			value = strings.ReplaceAll(value, secret, "[redacted-path]")
			value = strings.ReplaceAll(value, filepath.ToSlash(secret), "[redacted-path]")
		}
	}
	return value
}

func directoryBytes(root string) (int64, error) {
	return directoryBytesOnce(root)
}

func directoryBytesOnce(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			if path != root && isTransientPathRace(err) {
				if entry != nil && entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			if path != root && isTransientPathRace(err) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || hasReparsePoint(info) {
			return &LimitError{Message: "transaction directory contains a symbolic link"}
		}
		if info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return &LimitError{Message: "transaction directory contains a special file"}
		}
		total += info.Size()
		return nil
	})
	return total, err
}
