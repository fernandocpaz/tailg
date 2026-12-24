package tui

import (
	"context"
	"fmt"
	"sort"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/fernandocpaz/tailg/internal/core"
	"github.com/fernandocpaz/tailg/internal/kube"
)

const chartRetention = 24 * time.Hour

type chartLogReader func(context.Context, []core.InventoryItem, time.Time, time.Time, func(core.LogEvent)) error

// last is the final calendar minute of a frozen page. Its zero value follows
// the live clock. Each request is unique, even after closing/reopening F9.
type chartPage struct {
	last    time.Time
	request *chartRequest
	result  chartResult
}

type chartRequest struct {
	ctx    context.Context
	cancel context.CancelFunc
	app    string
}

type chartResult struct {
	request *chartRequest
	http    *core.RollingAnalytics
	logs    []pickerLogPoint
	partial bool
}

func (p chartPage) minute(now time.Time) time.Time {
	if p.last.IsZero() {
		return now.Truncate(time.Minute)
	}
	return p.last
}

func (p chartPage) bounds(now time.Time, minutes int) (time.Time, time.Time) {
	end := p.minute(now).Add(time.Minute)
	return end.Add(-time.Duration(minutes) * time.Minute), end
}

func (p *chartPage) move(key string, now time.Time, minutes int) bool {
	before := p.last
	step := time.Duration(minutes) * time.Minute
	switch key {
	case "left":
		next := p.minute(now).Add(-step)
		if next.Before(now.Truncate(time.Minute).Add(-chartRetention + step)) {
			return false
		}
		p.last = next
	case "right":
		if before.IsZero() {
			return false
		}
		p.last = before.Add(step)
		if !p.last.Before(now.Truncate(time.Minute).Add(-time.Minute)) {
			p.last = time.Time{}
		}
	case "l", "L":
		p.last = time.Time{}
	}
	return !before.Equal(p.last)
}

func (p chartPage) label(now time.Time, minutes int) string {
	start, end := p.bounds(now, minutes)
	mode := "HISTORY"
	if p.last.IsZero() {
		mode = "LIVE"
		end = now
	}
	layout := "15:04"
	if start.Local().YearDay() != end.Local().YearDay() {
		layout = "Jan 02 15:04"
	}
	label := fmt.Sprintf("%s · %s–%s", mode, start.Local().Format("Jan 02 15:04"), end.Local().Format(layout))
	switch {
	case p.request != nil && p.result.request == nil:
		label += " · Loading logs…"
	case p.result.partial:
		label += " · Incomplete logs"
	case p.result.request != nil && len(p.result.logs) == 0 && p.result.http == nil:
		label += " · No retained logs"
	}
	return label
}

func (p *chartPage) stop() {
	if p.request != nil {
		p.request.cancel()
	}
	p.request = nil
	p.result = chartResult{}
}

func (p *chartPage) accept(msg chartResult) {
	if p.request != nil && p.request == msg.request {
		p.result = msg
	}
}

func (p *chartPage) load(parent context.Context, read chartLogReader, items []core.InventoryItem, app string, formatter core.Formatter) tea.Cmd {
	p.stop()
	if read == nil || parent == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	req := &chartRequest{ctx: ctx, cancel: cancel, app: app}
	p.request = req
	items = append([]core.InventoryItem(nil), items...)
	// Always include the 5m comparison and allow T to resize without refetching.
	start, end := p.bounds(time.Now(), 15)
	if p.last.IsZero() {
		// Live streams own the current, incomplete minute.
		end = end.Add(-time.Minute)
	}
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(120 * time.Millisecond): // coalesce repeated arrow keys
		}
		limited, finish := context.WithTimeout(ctx, 20*time.Second)
		defer finish()
		out := chartResult{request: req}
		if app == "" {
			out.http = core.NewRollingAnalytics()
		}
		buckets := map[int64]pickerLogPoint{}
		err := read(limited, items, start, end, func(event core.LogEvent) {
			if event.ObservedAt.Before(start) || !event.ObservedAt.Before(end) {
				return
			}
			if out.http != nil {
				if len(formatter.Format(event.Pod, event.Container, event.Message, true)) > 0 {
					out.http.ObserveAt(event, end.Add(-time.Nanosecond))
				}
				return
			}
			minute := event.ObservedAt.Truncate(time.Minute)
			point := buckets[minute.Unix()]
			point.at = minute
			switch core.ParseLogFields(event).Level {
			case "ERR":
				point.errors++
			case "WRN":
				point.warnings++
			}
			buckets[minute.Unix()] = point
		})
		out.partial = err != nil
		for _, point := range buckets {
			out.logs = append(out.logs, point)
		}
		sort.Slice(out.logs, func(i, j int) bool { return out.logs[i].at.Before(out.logs[j].at) })
		return out
	}
}

func (m *model) loadAnalytics() tea.Cmd {
	return m.analyticsPage.load(m.ctx, m.config.ChartLogs, m.items, "", m.config.Formatter)
}

func (m model) analyticsSnapshot(now time.Time) core.AnalyticsSnapshot {
	return m.analytics.SnapshotWithHistory(m.analyticsPage.minute(now), m.analyticsWindowMinutes, m.analyticsPage.result.http)
}

func (m pickerModel) chartApp() string {
	if m.index < 0 || m.index >= len(m.apps) {
		return ""
	}
	return m.apps[m.index].Name
}

func (m *pickerModel) loadPickerPage() tea.Cmd {
	m.charts.page.stop()
	m.charts.prom, m.charts.cached, m.charts.promStatus = nil, nil, ""
	if m.external || m.refreshContext == nil || m.chartApp() == "" {
		return nil
	}
	var items []core.InventoryItem
	for _, pod := range m.apps[m.index].Pods {
		items = append(items, core.InventoryItem{Pod: pod})
	}
	runner := kube.NewRunner(m.namespace, m.kubeContext)
	logs := m.charts.page.load(m.refreshContext, runner.ChartLogs, items, m.chartApp(), core.Formatter{})
	return tea.Batch(logs, m.loadChartCache(), m.loadChartMetrics(runner))
}
