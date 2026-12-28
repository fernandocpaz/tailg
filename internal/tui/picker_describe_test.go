package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/fernandocpaz/tailg/internal/core"
	"github.com/muesli/termenv"
)

func TestDescribePodUsesHighlightedReplicaAndPickerScope(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX kubectl fixture")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\"\nprintf 'Status: Running\\nEvents:\\n  Warning  BackOff\\n'\n"
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	m := selectionFixture("pods")
	m.kubeContext, m.namespace = "test-cluster", "demo"
	if !strings.Contains(ansi.Strip(m.View()), "D Describe") {
		t.Fatal("missing shortcut")
	}
	m = pickerTestKey(pickerTestKey(m, " "), "j")
	updated, cmd := m.Update(pickerTestKeyMsg("D"))
	m = updated.(pickerModel)
	if cmd == nil || !strings.Contains(ansi.Strip(m.View()), "Loading pod description") {
		t.Fatal("missing loading state")
	}
	updated, _ = m.Update(cmd())
	m = updated.(pickerModel)
	view := ansi.Strip(m.View())
	for _, s := range []string{"--context test-cluster -n demo describe pod/api-2", "Status: Running", "Warning  BackOff"} {
		if !strings.Contains(view, s) {
			t.Fatalf("missing %q in %s", s, view)
		}
	}
	m = pickerTestKey(pickerTestKey(m, "enter"), "esc")
	if m.selection == nil || m.selection.describe != nil || m.selection.pods.index != 1 || !m.selection.pods.checked["api-1"] {
		t.Fatal("description changed the picker selection")
	}
}

func TestDescribePodRefreshCancellationAndRollout(t *testing.T) {
	m := selectionFixture("pods")
	updated, first := m.Update(pickerTestKeyMsg("d"))
	m = updated.(pickerModel)
	if _, cmd := m.Update(pickerTestKeyMsg("r")); cmd != nil {
		t.Fatal("overlapping refresh")
	}
	m = pickerTestKey(m, "esc")
	m = pickerTestKey(pickerTestKey(m, "j"), "D")
	defer m.closePickerSelection()
	late := first().(podDescriptionResult)
	if !errors.Is(late.err, context.Canceled) {
		t.Fatal("Esc did not cancel kubectl")
	}
	updated, _ = m.Update(late)
	m = updated.(pickerModel)
	if !m.selection.describe.busy {
		t.Fatal("late result replaced new request")
	}
	updated, _ = m.Update(podDescriptionResult{request: m.selectionRequest, err: errors.New("Forbidden\x1b[2J")})
	m = updated.(pickerModel)
	if !strings.Contains(m.View(), "Forbidden") || strings.Contains(m.View(), "\x1b[2J") {
		t.Fatal("missing or unsafe error")
	}
	m.selection.pods.refreshPods(pickerRefreshResult{apps: []core.AppChoice{{Name: "api", Pods: []string{"api-3"}}}})
	updated, cmd := m.Update(pickerTestKeyMsg("R"))
	m = updated.(pickerModel)
	if cmd == nil || !m.selection.describe.busy || m.selection.describe.pod != "api-2" || m.inventoryBusy {
		t.Fatal("refresh switched replicas or refreshed inventory")
	}
}

func TestDescribePodScrollAndResize(t *testing.T) {
	m := pickerTestKey(selectionFixture("pods"), "d")
	defer m.closePickerSelection()
	output := "Name: api-1\r\n\x1b[2J\x07Events:\n" + strings.Repeat("  Warning  BackOff "+strings.Repeat("界", 65)+"\n", 30) + "last event"
	updated, _ := m.Update(podDescriptionResult{request: m.selectionRequest, text: output})
	m = updated.(pickerModel)
	if strings.ContainsAny(m.selection.describe.text, "\x1b\x07\r") {
		t.Fatal("terminal controls survived")
	}
	for _, size := range []tea.WindowSizeMsg{{Width: 40, Height: 12}, {Width: 80, Height: 24}, {Width: 160, Height: 40}} {
		updated, _ = m.Update(size)
		m = updated.(pickerModel)
		m = pickerTestKey(m, "home")
		if !strings.Contains(m.View(), "Name: api-1") {
			t.Fatal("Home missed first line")
		}
		m = pickerTestKey(m, "pgdown")
		if m.selection.describe.scroll <= 1 {
			t.Fatal("page down did not move")
		}
		m = pickerTestKey(m, "pgup")
		if m.selection.describe.scroll != 0 {
			t.Fatal("page up failed")
		}
		m = pickerTestKey(m, "end")
		view := m.pickerSelectionView()
		if lipgloss.Height(view) > size.Height || lipgloss.Width(view) > size.Width || !strings.Contains(ansi.Strip(view), "last event") || !strings.Contains(view, "Esc Back") {
			t.Fatalf("bad layout at %+v:\n%s", size, view)
		}
	}
}

func TestDescribePodUnavailableWithoutKubernetesPod(t *testing.T) {
	for _, external := range []bool{true, false} {
		m := selectionFixture("pods")
		m.external = external
		if !external {
			m.selection.pods.rows = nil
		}
		updated, cmd := m.Update(pickerTestKeyMsg("d"))
		if cmd != nil || updated.(pickerModel).selection.describe != nil {
			t.Fatal("unexpected kubectl request")
		}
		if external && strings.Contains(m.View(), "D Describe") {
			t.Fatal("Kubernetes shortcut shown for external provider")
		}
	}
}

func TestDescribePodHighlightsHealthAndWarnings(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	m := pickerTestKey(selectionFixture("pods"), "D")
	defer m.closePickerSelection()
	updated, _ := m.Update(podDescriptionResult{request: m.selectionRequest, text: "Status: Running\n  Reason: OOMKilled\n  Restart Count: 3\nEvents:\n  Warning  BackOff"})
	view := updated.View()
	for _, expected := range []string{okStyle.Render("Status: Running"), alertStyle.Render("  Reason: OOMKilled"), warnStyle.Render("  Restart Count: 3"), headerStyle.Render("Events:"), alertStyle.Render("  Warning  BackOff")} {
		if !strings.Contains(view, expected) {
			t.Fatalf("expected highlighted line %q in %q", expected, view)
		}
	}
}
