package tui

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/fernandocpaz/tailg/internal/core"
	"github.com/fernandocpaz/tailg/internal/history"
)

func testArchive(t *testing.T) (pickerModel, history.Store) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	store, err := history.Open("test", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Configure(24 * time.Hour); err != nil {
		t.Fatal(err)
	}
	m := newPickerModel(nil, 0, "test", "demo", nil)
	m.width, m.height = 94, 24
	m.initHistory()
	return m, store
}

func historyPress(t *testing.T, m pickerModel, k string) pickerModel {
	t.Helper()
	model, cmd := m.Update(pickerTestKeyMsg(k))
	if cmd == nil {
		t.Fatalf("missing history command %q", k)
	}
	model, _ = model.Update(cmd())
	return model.(pickerModel)
}

func TestHistoricalPodsAfterRollout(t *testing.T) {
	m, s := testArchive(t)
	now := time.Now()
	for i, line := range []string{"old line", "new line\x1b[2J"} {
		if err := s.Write(t.Context(), now.Add(time.Duration(i-1)*time.Minute), []history.Sample{{Pod: history.Pod{Name: "worker-0", UID: "abc", Phase: "Running", ImageTags: "v1"}, Lines: 1, Text: line}}); err != nil {
			t.Fatal(err)
		}
	}
	m = historyPress(t, m, "A")
	if view := ansi.Strip(m.View()); !strings.Contains(view, "Absent") || !strings.Contains(view, "v1") {
		t.Fatal(view)
	}
	m.allApps = []core.AppChoice{{PodChoices: []core.PodChoice{{Name: "worker-0", UID: "def", Phase: "Running"}}}}
	if !strings.Contains(m.View(), "Replaced") {
		t.Fatal(m.View())
	}
	m = pickerTestKey(m, "enter")
	m = historyPress(t, m, "enter")
	if view := m.View(); !strings.Contains(view, "new line") || strings.Contains(view, "\x1b[2J") {
		t.Fatal(view)
	}
	m = historyPress(t, m, "left")
	if !strings.Contains(m.View(), "old line") {
		t.Fatal(m.View())
	}
	for range 3 {
		m = pickerTestKey(m, "esc")
	}
	if m.archive != nil {
		t.Fatal("archive retained after closing")
	}
}

func TestHistoryIgnoresCancelledResultsAndRequiresClearConfirmation(t *testing.T) {
	m, s := testArchive(t)
	updated, cmd := m.Update(pickerTestKeyMsg("a"))
	m = pickerTestKey(updated.(pickerModel), "esc")
	m = historyPress(t, m, "a")
	m = pickerTestKey(m, "0")
	updated, _ = m.Update(cmd())
	m = pickerTestKey(updated.(pickerModel), "esc")
	if m.archive == nil || m.archive.confirm {
		t.Fatal("cancel should stay in history")
	}
	if d, _ := s.Retention(); d != 24*time.Hour {
		t.Fatal(d)
	}
	m = pickerTestKey(m, "0")
	m = historyPress(t, m, "y")
	if d, _ := s.Retention(); d != 0 || m.monitorEnabled {
		t.Fatal("clear failed")
	}
	m.external = true
	m.archive = nil
	if pickerTestKey(m, "A").archive != nil {
		t.Fatal("external picker opened local storage")
	}
}

func TestMonitorArchivesExistingReadWithPrefixes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX kubectl fixture")
	}
	m, s := testArchive(t)
	bin := t.TempDir()
	script := `#!/bin/sh
echo "$*" >> "$PATH/calls"
echo '[pod/worker-0/api] 2026-01-01T01:02:03Z [01:02:03.000 ERR] example'
`
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	rows := []podPickerRow{{app: "worker", pod: core.PodChoice{Name: "worker-0", UID: "u1", Phase: "Running", ImageTags: "v2"}}}
	run := func() podHealthScanMsg {
		return scanPodHealthCmd(context.Background(), rows, m.kubeContext, m.namespace, 5)().(podHealthScanMsg)
	}
	msg := run()
	sample := msg.samples["worker-0"]
	if msg.archiveErr != nil || sample.errors != 1 || sample.lastLogAt.IsZero() {
		t.Fatal(msg.archiveErr, sample)
	}
	calls, err := os.ReadFile(filepath.Join(bin, "calls"))
	if err != nil || strings.Count(string(calls), "logs pod/worker-0") != 1 || !strings.Contains(string(calls), "--prefix=true") {
		t.Fatal(string(calls), err)
	}
	records, err := s.List(t.Context(), time.Now())
	if err != nil || len(records) != 1 || records[0].UID != "u1" || records[0].ImageTags != "v2" {
		t.Fatal(records, err)
	}
	line, err := records[0].Scans[0].Read()
	if err != nil || !strings.Contains(line, "[pod/worker-0/api]") {
		t.Fatal(line, err)
	}
}

func TestDynarHistoryArguments(t *testing.T) {
	t.Setenv("TAILG_DYNAR_CLUSTER", "")
	cmd := dynarHistoryCommand("cluster", "demo", "", 24*time.Hour)
	if !reflect.DeepEqual(cmd.Args, []string{"dynar", "-n", "demo", "--cluster", "cluster", "--since", "24h"}) {
		t.Fatal(cmd.Args)
	}
	t.Setenv("TAILG_DYNAR_CLUSTER", "demo cluster")
	cmd = dynarHistoryCommand("other", "qa", "worker-0", 720*time.Hour)
	if !reflect.DeepEqual(cmd.Args, []string{"dynar", "-n", "qa", "--cluster", "demo cluster", "--since", "720h", "--pod-exact", "worker-0"}) {
		t.Fatal(cmd.Args)
	}
}

func TestRetentionChoiceStartsMonitoring(t *testing.T) {
	m, s := testArchive(t)
	m = historyPress(t, m, "a")
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	m = updated.(pickerModel)
	defer m.podMonitorState.stop()
	if d, _ := s.Retention(); cmd == nil || !m.monitorEnabled || d != 168*time.Hour {
		t.Fatal("expected automatic monitoring", d)
	}
}
