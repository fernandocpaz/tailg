package tui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/fernandocpaz/tailg/internal/core"
)

func TestPickerTerminal(t *testing.T) {
	m := newPickerModel(pickerViewportFixture(), 13, "lab", "orders", []string{"app-00"})
	m.width, m.height, m.index = 120, 30, 2
	if !strings.Contains(ansi.Strip(m.View()), "T Terminal") {
		t.Fatal("missing terminal hint")
	}
	for _, key := range []tea.KeyMsg{pickerTestKeyMsg("t"), pickerTestKeyMsg("T"), {Type: tea.KeyCtrlT}} {
		next, cmd := m.Update(key)
		if cmd == nil {
			t.Fatalf("%s did not launch", key)
		}
		s := next.(pickerModel).terminal.session
		if s == nil || !strings.Contains(ansi.Strip(next.View()), "TERMINAL") || !strings.Contains(ansi.Strip(next.View()), "app-00") {
			t.Fatalf("missing split view: %s", next.View())
		}
		next, _ = next.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
		if s.ctx.Err() == nil {
			t.Fatal("Ctrl+T did not close the shell")
		}
		next, cmd = next.Update(terminalClosed{session: s})
		got := next.(pickerModel)
		if cmd == nil || !got.inventoryBusy || !got.checked["app-00"] || got.index != 2 {
			t.Fatal("return should refresh inventory and keep selection")
		}
		m.helpVisible = true
		if _, cmd = m.Update(key); cmd != nil {
			t.Fatal("terminal opened through help")
		}
		m.helpVisible = false
		m.external = true
		if _, cmd = m.Update(key); cmd != nil || strings.Contains(ansi.Strip(m.View()), "T Terminal") {
			t.Fatal("external picker offered kubectl")
		}
		m.external = false
	}
	next, _ := m.Update(pickerTestKeyMsg("t"))
	next, cmd := next.Update(terminalClosed{next.(pickerModel).terminal.session, errors.New("missing context")})
	if cmd != nil || !strings.Contains(next.(pickerModel).note, "missing context") {
		t.Fatal("missing setup failure")
	}
}

func TestLogTerminalKeepsFilterAndPosition(t *testing.T) {
	input := textinput.New()
	input.SetValue("timeout")
	m := model{config: Config{KubeContext: "lab", Namespace: "orders", KubectlTerminal: true},
		input: input, state: core.NewFilterState(10), selected: 3, scroll: 2, width: 120}
	key := tea.KeyMsg{Type: tea.KeyCtrlT}
	next, cmd := m.Update(key)
	if cmd == nil || !strings.Contains(m.renderFooter(), "Ctrl+T terminal") {
		t.Fatal("missing terminal shortcut")
	}
	s := next.(model).terminal.session
	for _, k := range []tea.KeyMsg{{Type: tea.KeyCtrlC}, {Type: tea.KeyEsc}, {Type: tea.KeyF3}, pickerTestKeyMsg("q")} {
		next, cmd = next.Update(k)
		if cmd != nil || len(s.input) != 1 || (<-s.input).(tea.KeyMsg).Type != k.Type {
			t.Fatalf("key escaped the terminal: %s", k)
		}
	}
	next, _ = next.Update(terminalClosed{session: s})
	got := next.(model)
	if got.input.Value() != "timeout" || got.scroll != 2 || got.selected != 3 || got.followsLive {
		t.Fatal("log position or filter changed")
	}
	next, _ = next.Update(key)
	next, _ = next.Update(terminalClosed{s, errors.New("late close")})
	if next.(model).terminal.session == nil {
		t.Fatal("a stale exit closed the new session")
	}
	next, _ = next.Update(terminalClosed{next.(model).terminal.session, errors.New("cannot start shell")})
	if !strings.Contains(next.(model).notice, "cannot start shell") {
		t.Fatal("missing terminal error")
	}
	m.heartbeatOpen = true
	if _, cmd = m.Update(key); cmd != nil {
		t.Fatal("terminal opened behind a modal")
	}
	m.heartbeatOpen = false
	m.config.KubectlTerminal = false
	if _, cmd = m.Update(key); cmd != nil || strings.Contains(m.renderFooter(), "Ctrl+T") {
		t.Fatal("external log view offered kubectl")
	}
}

func TestEmbeddedTerminalContinuesLiveLogs(t *testing.T) {
	m := model{config: Config{KubectlTerminal: true, KubeContext: "lab", Namespace: "orders"}, heartbeat: &core.HeartbeatAnalyzer{}, state: core.NewFilterState(100), width: 90, height: 24, followsLive: true}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	s := next.(model).terminal.session
	defer s.cancel()
	next, _ = next.Update(terminalFrame{session: s, lines: []string{"shell output"}})
	next, _ = next.Update(updateOfferMsg{available: true})
	next, _ = next.Update(logBatchMsg{{Message: "incoming log entry", Pod: "worker", ObservedAt: time.Now()}})
	for _, size := range []tea.WindowSizeMsg{{Width: 90, Height: 24}, {Width: 46, Height: 15}} {
		next, _ = next.Update(size)
		if len(s.input) != 1 || <-s.input != size {
			t.Fatal("resize did not reach shell")
		}
		view := ansi.Strip(next.View())
		for _, label := range []string{"incoming log entry", "TERMINAL", "lab / orders", "shell output", "Ctrl+T close"} {
			if !strings.Contains(view, label) {
				t.Fatalf("missing %q in %s", label, view)
			}
		}
		lines := strings.Split(view, "\n")
		if len(lines) != size.Height {
			t.Fatalf("height: %d", len(lines))
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > size.Width {
				t.Fatalf("line overflow: %q", line)
			}
		}
	}
}

func TestTerminalEmulationAndScrollback(t *testing.T) {
	screen := vt.NewEmulator(40, 3)
	defer screen.Close()
	_, _ = screen.WriteString("first\r\nsecond\r\nthird\r\n\x1b[31mred\x1b[0m\x1b]52;c;ZXhhbXBsZQ==\a")
	lines := terminalLines(screen, 0)
	if !strings.Contains(lines[2], "red") || strings.Contains(lines[2], "52;") {
		t.Fatalf("unexpected terminal row %q", lines[2])
	}
	offset := terminalKey(screen, tea.KeyMsg{Type: tea.KeyPgUp}, 0)
	if offset != 1 || terminalLines(screen, offset)[0] != "first" {
		t.Fatal("scrollback did not show first line")
	}
	if terminalKey(screen, tea.KeyMsg{Type: tea.KeyPgDown}, offset) != 0 {
		t.Fatal("page down did not return to live output")
	}
	_, _ = screen.WriteString("\x1b[2J\x1b[Hreplaced")
	lines = terminalLines(screen, 0)
	if !strings.HasPrefix(lines[0], "replaced") || strings.Contains(strings.Join(lines, ""), "second") {
		t.Fatalf("clear and home failed %q", lines)
	}
}

// Exercise the real shell on a private PTY, including ConPTY on Windows.
// kubectl only reads this temporary config. No API server is contacted.
func TestEmbeddedTerminalShell(t *testing.T) {
	if _, err := exec.LookPath("kubectl"); err != nil {
		t.Skip("kubectl unavailable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	const config = `{"apiVersion":"v1","kind":"Config","current-context":"lab","clusters":[{"name":"example","cluster":{"server":"https://example.invalid"}}],"contexts":[{"name":"lab","context":{"cluster":"example","namespace":"original"}}]}`
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", path)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var panel terminalPanel
	panel.open(ctx, "lab", "orders", 110, 32, nil)
	s := panel.session
	done := make(chan error, 1)
	go func() { done <- s.run(110, 32) }()
	waitFor := func(want string) {
		t.Helper()
		var last string
		for {
			select {
			case frame := <-s.frames:
				last = ansi.Strip(strings.Join(frame.lines, "\n"))
				if strings.Contains(last, want) {
					return
				}
			case err := <-done:
				t.Fatalf("shell exited before %q: %v", want, err)
			case <-ctx.Done():
				t.Fatalf("missing %q in %q", want, last)
			}
		}
	}
	waitFor("[tailg lab/orders]")
	command := "echo ready-'inside'"
	if runtime.GOOS == "windows" {
		command = "Write-Output ('ready-' + 'inside')"
	}
	s.input <- tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(command)}
	s.input <- tea.KeyMsg{Type: tea.KeyEnter}
	waitFor("ready-inside")
	s.input <- tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("exit 0")}
	s.input <- tea.KeyMsg{Type: tea.KeyEnter}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("shell did not close")
	}
}
