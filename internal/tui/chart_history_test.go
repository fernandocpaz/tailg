package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/fernandocpaz/tailg/internal/core"
)

func TestChartPageNavigation(t *testing.T) {
	now := time.Date(2026, 4, 8, 0, 2, 12, 0, time.Local)
	for _, period := range []int{5, 15} {
		var p chartPage
		if p.move("right", now, period) {
			t.Fatal("advanced past live")
		}
		start, _ := p.bounds(now, period)
		if !p.move("left", now, period) {
			t.Fatal("could not page back")
		}
		from, to := p.bounds(now.Add(3*time.Minute), period)
		if !to.Equal(start) || to.Sub(from) != time.Duration(period)*time.Minute {
			t.Fatal("gap or drifting history", from, to)
		}
		if !p.move("right", now, period) || !p.last.IsZero() {
			t.Fatal("right did not restore live")
		}
		for i := 0; i < 24*60/period-1; i++ {
			if !p.move("left", now, period) {
				t.Fatal("unexpected limit", i)
			}
		}
		if p.move("left", now, period) || !p.move("L", now, period) || !p.last.IsZero() {
			t.Fatal("retention or live shortcut")
		}
	}
}

func TestHTTPChartBackfillOverlapPagingAndCancellation(t *testing.T) {
	m := model{ctx: context.Background(), items: []core.InventoryItem{{Pod: "test-1", Container: "main"}}, width: 125, height: 35,
		analytics: core.NewRollingAnalytics(), state: core.NewFilterState(25), input: textinput.New(), followsLive: true}
	var end time.Time
	m.config.ChartLogs = func(_ context.Context, items []core.InventoryItem, from, to time.Time, observe func(core.LogEvent)) error {
		if len(items) != 1 || items[0].Container != "main" {
			t.Fatal("wrong inventory")
		}
		end = to
		for _, at := range []time.Time{from.Add(-time.Second), from, to.Add(-time.Minute), to.Add(-time.Minute), to} {
			observe(core.LogEvent{ObservedAt: at, Message: "HTTP GET /widgets/17 responded 500 in 20 ms"})
		}
		return nil
	}
	changed, cmd := m.Update(tea.KeyMsg{Type: tea.KeyF9})
	m = changed.(model)
	result := cmd().(chartResult)
	m.analytics.ObserveAt(core.LogEvent{ObservedAt: end.Add(-time.Minute), Message: "HTTP GET /widgets/17 responded 500 in 20 ms"}, end)
	changed, _ = m.Update(result)
	m = changed.(model)
	if snap := m.analyticsSnapshot(end); snap.Total.Requests != 3 || len(snap.Endpoints) != 1 || snap.Endpoints[0].Counts.Requests != 3 || snap.LastFive.ServerErrors != 2 {
		t.Fatalf("unexpected overlap or counts: %+v", snap.Total)
	}
	changed, _ = m.Update(pickerChartsKey("t"))
	m = changed.(model)
	if m.analyticsSnapshot(end).Total.Requests != 2 {
		t.Fatal("5m includes older bucket")
	}
	m.analyticsEndpointExpanded = true
	m.analyticsEndpointOffset = 12
	changed, cmd = m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = changed.(model)
	if result.request.ctx.Err() == nil || m.analyticsEndpointOffset != 0 || !strings.Contains(ansi.Strip(m.View()), "HISTORY") {
		t.Fatal("stale request or table offset")
	}
	m.analyticsPage.accept(result)
	if m.analyticsPage.result.request != nil {
		t.Fatal("accepted stale response")
	}
	changed, _ = m.Update(cmd())
	m = changed.(model)
	if got := m.analyticsSnapshot(end); got.Total.Requests != 2 || got.Endpoints[0].Path != "/widgets/{id}" {
		t.Fatal("historical endpoint ranking mismatch")
	}
	changed, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = changed.(model)
	if !m.analyticsPage.last.IsZero() {
		t.Fatal("right did not restore live")
	}
	changed, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd() != nil || !changed.(model).followsLive {
		t.Fatal("Esc did not cancel or changed follow")
	}
}

func TestPickerChartWindowAndRetainedAlerts(t *testing.T) {
	m := pickerChartsDemo()
	m.charts.open = true
	now := time.Now().Truncate(time.Minute)
	m.charts.resources = map[string][]pickerResourcePoint{"api": {
		{at: now.Add(-20 * time.Minute), cpuKnown: true, cpu: 30},
		{at: now, cpuKnown: true, cpu: 987654},
	}}
	changed, _ := m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = changed.(pickerModel)
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "HISTORY") || !strings.Contains(view, "1 collected sample") || strings.Contains(view, "2 collected sample") {
		t.Fatal(view)
	}
	cmd := m.charts.page.load(context.Background(), func(_ context.Context, _ []core.InventoryItem, from, to time.Time, observe func(core.LogEvent)) error {
		observe(core.LogEvent{ObservedAt: from, Message: "[02:10:00 ERR] failed"})
		observe(core.LogEvent{ObservedAt: from.Add(time.Second), Message: "[02:10:01 WRN] delayed"})
		observe(core.LogEvent{ObservedAt: to, Message: "[02:25:00 WRN] next"})
		return errors.New("other pod unavailable")
	}, nil, "api", core.Formatter{})
	changed, _ = m.Update(cmd())
	m = changed.(pickerModel)
	logs := m.chartLogs("api")
	if len(logs) != 1 || logs[0].errors != 1 || logs[0].warnings != 1 || !strings.Contains(ansi.Strip(m.View()), "Incomplete logs") {
		t.Fatal(logs)
	}
	m.external = true
	m.refreshContext = context.Background()
	changed, cmd = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = changed.(pickerModel)
	if cmd != nil || len(m.chartLogs("worker")) != 0 || m.charts.page.request != nil {
		t.Fatal("workload change reused stale logs or started kubectl")
	}
	changed, cmd = m.Update(pickerChartsKey("l"))
	if cmd != nil || !changed.(pickerModel).charts.page.last.IsZero() {
		t.Fatal("external chart navigation")
	}
}

func TestChartCacheCoversHourBoundaryAndIsolatesWorkloads(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 4, 8, 10, 2, 0, 0, time.UTC)
	for _, age := range []time.Duration{26 * time.Hour, 5 * time.Minute, time.Minute, 0} {
		frame := resourceFrame{At: now.Add(-age).UnixMilli(), Values: map[string]resourceValue{"demo": {CPU: 100, CPUValid: true}, "other": {CPU: 202, CPUValid: true}}}
		if err := frame.save(dir); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, chartHour(now.Add(-26*time.Hour)))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expired cache file remains")
	}
	points, err := readChartCache(dir, "demo", now.Add(-5*time.Minute), now)
	if err != nil || len(points) != 2 || points[0].cpu != 100 || points[1].memoryKnown {
		t.Fatalf("wrong chart range %+v %v", points, err)
	}
	live := pickerResourcePoint{at: points[0].at.Add(time.Millisecond), cpu: 50, cpuKnown: true}
	prom := pickerResourcePoint{at: points[0].at, memory: 300, memoryKnown: true, cpu: 10, cpuKnown: true}
	got := mergeResourcePoints([]pickerResourcePoint{prom}, points, []pickerResourcePoint{live})
	if len(got) != 2 || got[0].cpu != 50 || got[0].memory != 300 || !got[0].memoryKnown {
		t.Fatal("source overlap", got)
	}
	a, _ := chartCacheDir(activityScope("lab", "demo"))
	b, _ := chartCacheDir(activityScope("lab", "other"))
	c, _ := chartCacheDir(activityScope("other", "demo"))
	if a == b || a == c || b == c {
		t.Fatal("cache scope collision")
	}
}
