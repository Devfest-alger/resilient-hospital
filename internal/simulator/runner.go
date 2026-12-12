package simulator

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Runner runs one podman command. args are podman's arguments, one per
// element: no shell ever reads them.
type Runner interface {
	Run(ctx context.Context, args []string) (Output, error)
}

// Output is what the command printed.
type Output struct {
	Stdout, Stderr []byte
}

// Podman runs the real podman program.
type Podman struct {
	// Timeout bounds one command. Zero: 60 seconds.
	Timeout time.Duration
}

// maxOutput bounds what one command may print into memory.
const maxOutput = 4 << 20

func (p Podman) Run(ctx context.Context, args []string) (Output, error) {
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "podman", args...)
	var stdout, stderr limited
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	out := Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	if err != nil {
		msg := strings.TrimSpace(string(out.Stderr))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return out, fmt.Errorf("podman %s: %w: %s", args[0], err, msg)
	}
	return out, nil
}

// limited keeps the first maxOutput bytes and drops the rest.
type limited struct{ bytes.Buffer }

func (l *limited) Write(p []byte) (int, error) {
	if room := maxOutput - l.Len(); room > 0 {
		l.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
