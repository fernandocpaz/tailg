package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/fernandocpaz/tailg/internal/core"
)

func TestTerminalActionsKeepSelectedSource(t *testing.T) {
	m := model{config: Config{KubectlTerminal: true, Namespace: "orders", KubeContext: "lab"}, width: 100, height: 24, state: core.NewFilterState(10),
		items: []core.InventoryItem{{Pod: "other", Container: "web"}, {Pod: "worker-1", Container: "main"}, {Pod: "worker-1", Container: "proxy"}}}
	m.state.AppendRecords(core.LogRecord{Event: core.LogEvent{Pod: "worker-1", Container: "proxy"}, Text: "selected"})
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	opened := next.(model)
	s := opened.terminal.session
	defer s.cancel()
	opened.state.AppendRecords(core.LogRecord{Event: core.LogEvent{Pod: "other", Container: "web"}, Text: "newer"})
	opened.selected = 1
	view := ansi.Strip(opened.View())
	for _, hint := range []string{"Pod worker-1", "Container proxy", "F1 Exec sh", "F2 Exec bash", "F7 List pods"} {
		if !strings.Contains(view, hint) {
			t.Fatalf("missing %q in %s", hint, view)
		}
	}
	next, _ = opened.Update(tea.KeyMsg{Type: tea.KeyF1})
	if len(s.input) != 1 {
		t.Fatal("no exec command")
	}
	if got := string((<-s.input).(tea.KeyMsg).Runes); got != "kubectl exec -it worker-1 -c proxy -- sh\r" {
		t.Fatalf("exec command %q", got)
	}
	// The remote shell now owns F1–F7. Never send a second kubectl command.
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyF3})
	if len(s.input) != 1 || (<-s.input).(tea.KeyMsg).Type != tea.KeyF3 || next.(model).terminal.actions != nil {
		t.Fatal("shortcut escaped into a remote program")
	}
}

func TestTerminalActionsPickerTargets(t *testing.T) {
	apps := []core.AppChoice{{Name: "ignored", Pods: []string{"other"}}, {Name: "worker", PodChoices: []core.PodChoice{
		{Name: "worker-1", Phase: "Succeeded", Containers: []string{"old"}},
		{Name: "worker-2", Phase: "Running", Containers: []string{"main", "proxy"}},
		{Name: "worker-3", Phase: "Running", Containers: []string{"server"}},
	}}}
	m := newPickerModel(apps, len(apps), "lab", "orders", []string{"ignored"})
	m.index = 1
	next, _ := m.Update(pickerTestKeyMsg("t"))
	panel := next.(pickerModel).terminal
	defer panel.session.cancel()
	for _, step := range []struct {
		key            tea.KeyType
		pod, container string
	}{
		{tea.KeyTab, "worker-2", "proxy"}, {tea.KeyShiftTab, "worker-2", "main"},
		{tea.KeyRight, "worker-3", "server"}, {tea.KeyRight, "worker-1", "old"}, {tea.KeyLeft, "worker-3", "server"},
	} {
		panel.update(tea.KeyMsg{Type: step.key})
		pod, c := panel.actions.target()
		if pod.Name != step.pod || c != step.container || len(panel.session.input) > 0 {
			t.Fatalf("target: %s/%s", pod.Name, c)
		}
		if pod.Phase == "Succeeded" && panel.actions.command(tea.KeyMsg{Type: tea.KeyF1}) != "" {
			t.Fatal("exec offered for completed pod")
		}
	}
	for key, want := range map[tea.KeyType]string{
		tea.KeyF2: "kubectl exec -it worker-3 -c server -- bash",
		tea.KeyF3: "kubectl describe pod worker-3",
		tea.KeyF4: "kubectl get events --field-selector 'involvedObject.kind=Pod,involvedObject.name=worker-3' --sort-by=.metadata.creationTimestamp",
		tea.KeyF5: "kubectl logs worker-3 -c server --previous --tail=200 --timestamps",
		tea.KeyF6: "kubectl top pod worker-3 --containers",
		tea.KeyF7: "kubectl get pods -o wide",
	} {
		if got := panel.actions.command(tea.KeyMsg{Type: key}); got != want {
			t.Errorf("%s: %q", key, got)
		}
	}
}

func TestTerminalActionsPreserveShellInput(t *testing.T) {
	for _, key := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune("k")}, {Type: tea.KeyRunes, Paste: true, Runes: []rune("f1")}, {Type: tea.KeyF1, Alt: true}} {
		p := terminalPanel{}
		p.open(t.Context(), "lab", "orders", 80, 24, &terminalActions{pods: []core.PodChoice{{Name: "worker", Containers: []string{"app"}}}})
		p.update(key)
		if p.actions != nil || len(p.session.input) != 1 || (<-p.session.input).(tea.KeyMsg).String() != key.String() {
			t.Fatalf("input changed: %v", key)
		}
		p.session.cancel()
	}
}

func TestTerminalActionsRejectUnsafeOrMissingNames(t *testing.T) {
	for _, pod := range []core.PodChoice{{}, {Name: "-all"}, {Name: "bad;ls", Containers: []string{"main"}}, {Name: "worker", Containers: []string{"bad\ncommand"}}} {
		a := terminalActions{pods: []core.PodChoice{pod}}
		if a.command(tea.KeyMsg{Type: tea.KeyF1}) != "" || a.command(tea.KeyMsg{Type: tea.KeyF7}) == "" {
			t.Fatalf("wrong actions for %+v", pod)
		}
	}
}
