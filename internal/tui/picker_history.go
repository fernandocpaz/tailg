package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/fernandocpaz/tailg/internal/history"
)

var historyWindows = [...]time.Duration{24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour}

func retentionLabel(d time.Duration) string {
	switch d {
	case historyWindows[0]:
		return "24h"
	case historyWindows[1]:
		return "7d"
	case historyWindows[2]:
		return "30d"
	}
	return "off"
}

type archivePage int

const (
	archivePods archivePage = iota
	archiveScans
	archiveLogs
)

type archiveView struct {
	records                       []history.Record
	page                          archivePage
	pod, scan, scroll, window     int
	busy, confirm, refreshPending bool
	cancel                        context.CancelFunc
	notice                        string
	text                          string
	lines                         []string
}

type archiveResult struct {
	request int
	records []history.Record
	text    string
	err     error
}

type dynarExit struct{ err error }

func (m *pickerModel) initHistory() {
	m.retention = 0
	store, err := history.Open(m.kubeContext, m.namespace)
	if err == nil {
		m.retention, err = store.Retention()
	}
	m.archiveError = err
}

func (m *pickerModel) loadHistory() tea.Cmd {
	a := m.archive
	m.archiveRequest++
	id := m.archiveRequest
	parent := m.refreshContext
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	a.cancel = cancel
	a.busy = true
	a.notice = ""
	scope, ns := m.kubeContext, m.namespace
	var snap *history.Snapshot
	if a.page == archiveLogs {
		snap = &a.records[a.pod].Scans[a.scan]
		a.scroll, a.lines, a.text = 0, nil, ""
	}
	return func() tea.Msg {
		defer cancel()
		result := archiveResult{request: id}
		if snap != nil {
			result.text, result.err = snap.Read()
		} else if store, err := history.Open(scope, ns); err != nil {
			result.err = err
		} else {
			result.records, result.err = store.List(ctx, time.Now())
		}
		return result
	}
}

func (a *archiveView) wrap(width int) {
	a.lines = nil
	if a.text != "" {
		for line := range strings.SplitSeq(a.text, "\n") {
			a.lines = append(a.lines, strings.Split(ansi.Hardwrap(line, max(1, width-2), true), "\n")...)
		}
	}
}

func (m *pickerModel) updateHistory(message tea.Msg) (bool, tea.Cmd) {
	a := m.archive
	switch msg := message.(type) {
	case archiveResult:
		if a == nil || msg.request != m.archiveRequest {
			return true, nil
		}
		a.busy = false
		if msg.err != nil {
			a.notice = "Incomplete history · " + pickerErrorSummary(msg.err)
		}
		if a.page == archiveLogs {
			a.text = strings.ReplaceAll(activityText(strings.TrimRight(msg.text, "\n")), "\t", "    ")
			w, _ := m.modalViewport()
			a.wrap(w)
		} else {
			if a.refreshPending && len(msg.records) == 0 {
				a.refreshPending = false
				return true, m.loadHistory()
			}
			a.refreshPending = false
			a.records = msg.records
			a.pod, a.scan = 0, 0
		}
		return true, nil
	case dynarExit:
		if a != nil && msg.err != nil {
			a.notice = "DynaR · " + pickerErrorSummary(msg.err)
		}
		return true, nil
	case tea.WindowSizeMsg:
		if a != nil && a.page == archiveLogs {
			a.wrap(msg.Width)
			a.scroll = min(a.scroll, max(0, len(a.lines)-historyRows(msg.Height)))
		}
	case tea.KeyMsg:
		if a != nil {
			return true, m.historyKey(msg.String())
		}
	}
	return false, nil
}

func (m *pickerModel) setHistory(d time.Duration) tea.Cmd {
	a := m.archive
	store, err := history.Open(m.kubeContext, m.namespace)
	if err == nil {
		err = store.Configure(d)
	}
	if err != nil {
		a.notice = pickerErrorSummary(err)
		return nil
	}
	m.retention, m.archiveError = d, nil
	// Don't resume an old capture after disabling, or wait for the next
	// interval when enabling history in an already running monitor.
	if m.monitorEnabled {
		m.togglePickerMonitoring()
	}
	a.records = nil
	var monitor tea.Cmd
	if d > 0 {
		monitor = m.togglePickerMonitoring()
	}
	return tea.Batch(monitor, m.loadHistory())
}

func (m *pickerModel) historyKey(k string) tea.Cmd {
	a := m.archive
	w, h := m.modalViewport()
	if k == "ctrl+c" {
		if a.cancel != nil {
			a.cancel()
		}
		m.podMonitorState.stop()
		m.result.Action = PickerQuit
		return tea.Quit
	}
	if k == "esc" || k == "q" || k == "Q" {
		if a.confirm {
			a.confirm = false
			return nil
		}
		if a.cancel != nil {
			a.cancel()
		}
		m.archiveRequest++
		a.busy, a.notice = false, ""
		if a.page == archivePods {
			m.archive = nil
		} else {
			a.page--
			a.lines, a.text = nil, ""
		}
		return nil
	}
	if w < 60 || h < 13 || a.busy {
		return nil
	}
	if a.confirm {
		a.confirm = false
		if k == "y" || k == "Y" {
			return m.setHistory(0)
		}
		return nil
	}
	switch k {
	case "w", "W":
		a.window = (a.window + 1) % len(historyWindows)
		return nil
	case "b", "B", "d", "D":
		pod := ""
		if k == "d" || k == "D" {
			if len(a.records) == 0 {
				a.notice = "No local pod selected. B opens the DynaR namespace picker."
				return nil
			}
			pod = a.records[a.pod].Name
		}
		a.notice = ""
		cmd := dynarHistoryCommand(m.kubeContext, m.namespace, pod, historyWindows[a.window])
		if cmd.Err != nil {
			a.notice = "Install dynar on PATH to open Dynatrace history."
			return nil
		}
		return tea.ExecProcess(cmd, func(err error) tea.Msg { return dynarExit{err} })
	}
	if a.page == archivePods {
		switch k {
		case "1", "2", "3":
			return m.setHistory(historyWindows[k[0]-'1'])
		case "0":
			a.confirm = true
			return nil
		case "m", "M":
			return m.togglePickerMonitoring()
		case "r", "R":
			m.initHistory()
			return m.loadHistory()
		}
	}
	if len(a.records) == 0 {
		return nil
	}
	scans := a.records[a.pod].Scans
	if k == "enter" {
		switch a.page {
		case archivePods:
			a.page, a.scan = archiveScans, 0
		case archiveScans:
			a.page = archiveLogs
			return m.loadHistory()
		}
		return nil
	}
	pos, last := &a.pod, len(a.records)-1
	page := historyRows(h)
	if a.page == archiveScans {
		pos, last = &a.scan, len(scans)-1
	}
	if a.page == archiveLogs {
		pos, last = &a.scroll, max(0, len(a.lines)-page)
		old := a.scan
		if k == "left" {
			a.scan = min(len(scans)-1, a.scan+1)
		}
		if k == "right" {
			a.scan = max(0, a.scan-1)
		}
		if a.scan != old {
			return m.loadHistory()
		}
	}
	switch k {
	case "up", "k":
		*pos = max(0, *pos-1)
	case "down", "j":
		*pos = min(last, *pos+1)
	case "home":
		*pos = 0
	case "end":
		*pos = last
	case "pgup":
		*pos = max(0, *pos-page)
	case "pgdown":
		*pos = min(last, *pos+page)
	}
	return nil
}

func dynarCluster(scope string) string {
	if override := strings.TrimSpace(os.Getenv("TAILG_DYNAR_CLUSTER")); override != "" {
		return override
	}
	return scope
}

// DynaR owns its configuration and credentials. Pass argv directly, never
// interpolate Kubernetes or user-supplied names into an interactive shell.
func dynarHistoryCommand(scope, ns, pod string, window time.Duration) *exec.Cmd {
	args := []string{"-n", ns, "--cluster", dynarCluster(scope), "--since", fmt.Sprintf("%dh", int(window.Hours()))}
	if pod != "" {
		args = append(args, "--pod-exact", pod)
	}
	return exec.Command("dynar", args...)
}
