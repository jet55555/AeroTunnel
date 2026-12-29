package gpuagent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// CommandRunner executes fixed executables with explicit argument arrays. It
// never invokes a shell and caps captured output. Tests inject a fake runner
// so no real GPU or shutdown tool is ever executed by the test suite.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) (stdout string, stderr string, err error)
}

const maxCommandOutput = 1 << 20

// ExecRunner is the production CommandRunner backed by os/exec.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) (string, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	hideCommandWindow(cmd)
	var outBuf, errBuf limitedBuffer
	outBuf.limit = maxCommandOutput
	errBuf.limit = maxCommandOutput
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		if cmdErr := new(exec.ExitError); errors.As(err, &cmdErr) {
			return outBuf.String(), errBuf.String(), fmt.Errorf("命令 %s 退出码 %d", name, cmdErr.ExitCode())
		}
		return outBuf.String(), errBuf.String(), fmt.Errorf("命令 %s 执行失败: %w", name, err)
	}
	return outBuf.String(), errBuf.String(), nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	orig := len(p)
	if b.limit > 0 && b.buf.Len() < b.limit {
		remain := b.limit - b.buf.Len()
		if len(p) > remain {
			p = p[:remain]
		}
		_, _ = b.buf.Write(p)
	}
	return orig, nil
}

func (b *limitedBuffer) String() string { return strings.TrimSpace(b.buf.String()) }

// runCommand is a helper that enforces a timeout when the caller did not set a
// deadline already.
func runCommand(parent context.Context, runner CommandRunner, timeoutMS int, name string, args ...string) (string, string, error) {
	ctx := parent
	var cancel context.CancelFunc
	if timeoutMS > 0 {
		ctx, cancel = context.WithTimeout(parent, timeMillis(timeoutMS))
		defer cancel()
	}
	return runner.Run(ctx, name, args...)
}

var _ io.Writer = (*limitedBuffer)(nil)
