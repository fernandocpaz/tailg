package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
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
		next, cmd = next.Update(terminalClosed{})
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
	next, cmd := m.Update(terminalClosed{errors.New("missing context")})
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
	next, _ = next.Update(terminalClosed{})
	got := next.(model)
	if got.input.Value() != "timeout" || got.scroll != 2 || got.selected != 3 || got.followsLive {
		t.Fatal("log position or filter changed")
	}
	next, _ = next.Update(terminalClosed{errors.New("cannot start shell")})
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
