package tui

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/fernandocpaz/tailg/internal/kube"
)

// One line per metrics poll, split into hourly files. No raw log data,
// credentials, pod names, endpoint paths or kubeconfig are written.
type resourceFrame struct {
	At     int64
	Values map[string]resourceValue
}
type resourceValue struct {
	CPU, Memory           float64
	CPUValid, MemoryValid bool
}

type cachedChartMsg struct {
	request *chartRequest
	points  []pickerResourcePoint
	err     error
}
type chartCacheWriteMsg struct {
	scope string
	err   error
}

const chartHourLimit = 16 << 20

func chartCacheDir(scope string) (string, error) {
	root, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "tailg", "charts", fmt.Sprintf("%x", sha256.Sum256([]byte(scope)))), nil
}

func chartHour(at time.Time) string { return at.UTC().Format("2006010215") + ".jsonl" }

func (frame resourceFrame) save(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	at := time.UnixMilli(frame.At)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	cutoff := chartHour(at.Add(-chartRetention))
	for _, entry := range entries {
		name := entry.Name()
		if _, err := time.Parse("2006010215.jsonl", name); err == nil && name < cutoff && entry.Type().IsRegular() {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	line, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, chartHour(at)), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return err
	}
	if stat.Size()+int64(len(line))+1 > chartHourLimit {
		return errors.New("hourly chart cache full")
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

func readChartCache(dir, app string, start, end time.Time) ([]pickerResourcePoint, error) {
	var points []pickerResourcePoint
	for hour := start.Truncate(time.Hour); hour.Before(end); hour = hour.Add(time.Hour) {
		f, err := os.Open(filepath.Join(dir, chartHour(hour)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return points, err
		}
		scanner := bufio.NewScanner(io.LimitReader(f, chartHourLimit))
		scanner.Buffer(make([]byte, 64<<10), chartHourLimit)
		for scanner.Scan() {
			var frame resourceFrame
			if json.Unmarshal(scanner.Bytes(), &frame) != nil {
				continue
			}
			at := time.UnixMilli(frame.At)
			v, ok := frame.Values[app]
			if !ok || at.Before(start) || !at.Before(end) {
				continue
			}
			points = appendBoundedResource(points, pickerResourcePoint{at: at, cpu: v.CPU, memory: v.Memory, cpuKnown: v.CPUValid, memoryKnown: v.MemoryValid})
		}
		_ = f.Close()
		if err := scanner.Err(); err != nil {
			return points, err
		}
	}
	return points, nil
}

func (m pickerModel) saveChartCache(at time.Time) tea.Cmd {
	if m.external || m.refreshContext == nil || m.kubeContext == "" || m.namespace == "" || at.IsZero() {
		return nil
	}
	frame := resourceFrame{At: at.UnixMilli(), Values: make(map[string]resourceValue)}
	for name, points := range m.charts.resources {
		if len(points) == 0 {
			continue
		}
		p := points[len(points)-1]
		if !p.at.Equal(at) || (!p.cpuKnown && !p.memoryKnown) {
			continue
		}
		frame.Values[name] = resourceValue{p.cpu, p.memory, p.cpuKnown, p.memoryKnown}
	}
	if len(frame.Values) == 0 {
		return nil
	}
	scope := activityScope(m.kubeContext, m.namespace)
	return func() tea.Msg {
		dir, err := chartCacheDir(scope)
		if err == nil {
			err = frame.save(dir)
		}
		return chartCacheWriteMsg{scope, err}
	}
}

func (m *pickerModel) loadChartCache() tea.Cmd {
	m.charts.cached = nil
	m.charts.cacheReadError = false
	if m.kubeContext == "" || m.namespace == "" {
		return nil
	}
	scope := activityScope(m.kubeContext, m.namespace)
	req := m.charts.page.request
	start, end := m.charts.page.bounds(time.Now(), 15)
	return func() tea.Msg {
		dir, err := chartCacheDir(scope)
		msg := cachedChartMsg{request: req, err: err}
		if err == nil {
			msg.points, msg.err = readChartCache(dir, req.app, start, end)
		}
		return msg
	}
}

// Merge by observation time. A live point supersedes its saved copy.
func mergeResourcePoints(prom, saved, live []pickerResourcePoint) []pickerResourcePoint {
	if len(saved) == 0 && len(prom) == 0 {
		return live
	}
	points := make(map[int64]pickerResourcePoint, len(saved)+len(live))
	for _, list := range [][]pickerResourcePoint{prom, saved, live} {
		for _, p := range list {
			slot := p.at.Unix() / 15
			prev := points[slot]
			if !p.cpuKnown {
				p.cpuKnown, p.cpu = prev.cpuKnown, prev.cpu
			}
			if !p.memoryKnown {
				p.memoryKnown, p.memory = prev.memoryKnown, prev.memory
			}
			points[slot] = p
		}
	}
	out := make([]pickerResourcePoint, 0, len(points))
	for _, p := range points {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

type chartMetricsMsg struct {
	request *chartRequest
	points  []pickerResourcePoint
	err     error
}

func (m *pickerModel) loadChartMetrics(runner kube.Runner) tea.Cmd {
	service := os.Getenv("TAILG_PROMETHEUS_SERVICE")
	if service == "" {
		return nil
	}
	m.charts.promStatus = "Loading Prometheus…"
	pods := append([]string(nil), m.apps[m.index].Pods...)
	start, end := m.charts.page.bounds(time.Now(), 15)
	if now := time.Now(); end.After(now) {
		end = now
	}
	req := m.charts.page.request
	return func() tea.Msg {
		select {
		case <-req.ctx.Done():
			return nil
		case <-time.After(120 * time.Millisecond):
		}
		ctx, cancel := context.WithTimeout(req.ctx, 10*time.Second)
		defer cancel()
		result, err := runner.ChartMetrics(ctx, service, pods, start, end)
		msg := chartMetricsMsg{request: req, err: err}
		for ts, v := range result {
			msg.points = append(msg.points, pickerResourcePoint{at: time.Unix(ts, 0), cpu: v.CPUMilli, memory: v.MemoryBytes / (1024 * 1024), cpuKnown: v.CPUValid, memoryKnown: v.MemoryValid})
		}
		return msg
	}
}
