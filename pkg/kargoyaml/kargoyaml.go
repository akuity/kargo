// Package kargoyaml runs kargo-yaml (cmd/kargo-yaml), a small program that
// reads YAML for Kargo in a process of its own.
//
// The YAML that Kargo reads comes from places that a Project's users control,
// such as Helm chart repositories and Git repositories, while the controller
// that reads it serves every Project. Decoding YAML in the controller with
// yaml.v3 builds a tree of the whole document, at around 100 times its size,
// so one large document could exhaust the memory of the controller and stop
// promotions for every Project. kargo-yaml reads YAML as a stream of parser
// events instead, with memory bounded by what it keeps rather than by what it
// is sent. Should that ever fail, it runs out of memory in a process of its
// own, which raises its own oom_score_adj so that the kernel kills it, rather
// than the controller, first.
package kargoyaml

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	// pathEnvVar names the environment variable that overrides where the
	// kargo-yaml binary is found.
	pathEnvVar = "KARGO_YAML_PATH"
	// defaultPath is looked up in PATH. The image installs the binary to
	// /usr/local/bin.
	defaultPath = "kargo-yaml"
	// maxStderr bounds the error message read back.
	maxStderr = 64 << 10
	// waitDelay bounds how long to wait, once kargo-yaml exits, for the copy
	// of its input into its stdin to stop. That copy can be blocked on a
	// remote server that sends slowly.
	waitDelay = 5 * time.Second
)

// observeChild, when set, is called with the PID of each kargo-yaml process
// once it has started, and returns a function that is called once that
// process has been waited for. Only the benchmarks in bench_test.go set it,
// to sample the memory of kargo-yaml while it runs.
var observeChild func(pid int) (exited func())

// exitError is the message kargo-yaml wrote to stderr when it failed.
type exitError struct {
	message string
}

func (e *exitError) Error() string {
	return e.message
}

func binaryPath() string {
	if path := os.Getenv(pathEnvVar); path != "" {
		return path
	}
	return defaultPath
}

// run runs kargo-yaml with args. When kargo-yaml fails, it returns an
// *exitError with what it wrote to stderr.
func run(
	ctx context.Context,
	stdin io.Reader,
	stdout io.Writer,
	args ...string,
) error {
	path := binaryPath()
	// No shell is involved, and each argument is passed as it is.
	cmd := exec.CommandContext(ctx, path, args...) // #nosec G204 -- fixed binary, no shell
	// kargo-yaml needs nothing from the environment, and the controller's
	// environment, which can hold credentials, is not the business of a
	// parser of untrusted input.
	cmd.Env = []string{}
	errOut := &limitedBuffer{limit: maxStderr, truncate: true}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, errOut
	cmd.WaitDelay = waitDelay
	err := cmd.Start()
	if err == nil {
		if observeChild != nil {
			exited := observeChild(cmd.Process.Pid)
			defer exited()
		}
		err = cmd.Wait()
	}
	if err == nil {
		return nil
	}
	if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) && ctx.Err() == nil {
		return &exitError{message: strings.TrimSpace(errOut.String())}
	}
	return fmt.Errorf("error running %s: %w", path, err)
}

// errRecordingReader records the first error, other than io.EOF, that
// reading r returns.
type errRecordingReader struct {
	r   io.Reader
	err error
}

func (e *errRecordingReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && e.err == nil {
		e.err = err
	}
	return n, err
}

// limitedBuffer holds at most limit bytes written to it. Past the limit,
// writes fail, or, when truncate is set, are dropped.
//
// It holds its bytes.Buffer in a field rather than embedding it: an embedded
// buffer's ReadFrom, which io.Copy prefers to Write, would bypass the limit.
type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	truncate bool
	err      error
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.limit - l.buf.Len(); len(p) > room {
		if !l.truncate {
			l.err = fmt.Errorf("output is larger than %d bytes", l.limit)
			return 0, l.err
		}
		l.buf.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return l.buf.Write(p)
}

func (l *limitedBuffer) Bytes() []byte { return l.buf.Bytes() }

func (l *limitedBuffer) String() string { return l.buf.String() }
