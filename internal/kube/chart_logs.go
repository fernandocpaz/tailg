package kube

import (
	"bufio"
	"context"
	"errors"
	"io"
	"time"

	"github.com/fernandocpaz/tailg/internal/core"
)

// ChartLogs streams retained records in [start,end) without growing the live
// buffer. A blank container selects all containers for picker workloads.
// The caller owns the deadline. Limit total work even on very noisy pods.
func (r Runner) ChartLogs(ctx context.Context, items []core.InventoryItem, start, end time.Time, observe func(core.LogEvent)) error {
	if !start.Before(end) || len(items) == 0 {
		return errors.New("no chart sources")
	}
	remaining := int64(32 << 20)
	var partial error
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item.Key()] {
			continue
		}
		seen[item.Key()] = true
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if remaining <= 0 {
			return errors.New("chart byte limit reached")
		}
		if err := r.chartSource(ctx, item, start, end, &remaining, observe); err != nil {
			partial = err
		}
	}
	return partial
}

func (r Runner) chartSource(ctx context.Context, item core.InventoryItem, start, end time.Time, remaining *int64, observe func(core.LogEvent)) error {
	args := []string{"logs", "pod/" + item.Pod, "--timestamps=true", "--tail=-1", "--since-time=" + start.UTC().Format(time.RFC3339)}
	if item.Container != "" {
		args = append(args, "-c", item.Container)
	} else {
		args = append(args, "--all-containers=true")
	}
	cmd := r.Command(ctx, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	reader := &io.LimitedReader{R: stdout, N: *remaining}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), 2<<20)
	scanner.Split(func(data []byte, eof bool) (int, []byte, error) {
		// A byte limit can split a record. Never count a truncated line.
		if eof && reader.N == 0 {
			return 0, nil, nil
		}
		return bufio.ScanLines(data, eof)
	})
	ended := false
	for scanner.Scan() {
		if ctx.Err() != nil {
			break
		}
		message, at := SplitTimestamp(scanner.Text())
		if at.Before(start) {
			continue
		}
		if !at.Before(end) {
			// kubectl concatenates all-container streams in arbitrary order.
			if item.Container != "" {
				ended = true
				break
			}
			continue
		}
		observe(core.LogEvent{Pod: item.Pod, Container: item.Container, ObservedAt: at, Message: message})
	}
	*remaining = reader.N
	if ended || scanner.Err() != nil || reader.N == 0 {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case ended:
		return nil
	case reader.N == 0:
		return errors.New("chart byte limit reached")
	case scanner.Err() != nil:
		return scanner.Err()
	default:
		return waitErr
	}
}
