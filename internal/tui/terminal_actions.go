package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/fernandocpaz/tailg/internal/core"
)

// Snapshot the target at open. Live records and picker rows can move while
// the user is deciding which command to run.
type terminalActions struct {
	pods           []core.PodChoice
	pod, container int
}

func (m pickerModel) pickerTerminalActions() *terminalActions {
	a := &terminalActions{}
	if m.index < 0 || m.index >= len(m.apps) {
		return a
	}
	for _, row := range preparePodPickerRows(m.apps[m.index : m.index+1]) {
		a.pods = append(a.pods, row.pod)
	}
	for i, pod := range a.pods {
		if pod.Phase == "Running" {
			a.pod = i
			break
		}
	}
	return a
}

func (m model) logTerminalActions() *terminalActions {
	a := &terminalActions{}
	index := map[string]int{}
	add := func(pod, container string, completed bool) {
		if pod == "" {
			return
		}
		i, ok := index[pod]
		if !ok {
			i = len(a.pods)
			index[pod] = i
			a.pods = append(a.pods, core.PodChoice{Name: pod})
		}
		p := &a.pods[i]
		if completed {
			p.Phase = "Succeeded"
		}
		if container != "" && !slices.Contains(p.Containers, container) {
			p.Containers = append(p.Containers, container)
		}
	}
	// The selected record wins even when a rollout has changed the inventory.
	if m.state != nil {
		if record, ok := m.state.SelectedRecord(m.selected); ok {
			add(record.Event.Pod, record.Event.Container, false)
		}
	}
	for _, item := range m.items {
		add(item.Pod, item.Container, item.Completed)
	}
	return a
}

func (a *terminalActions) target() (core.PodChoice, string) {
	if len(a.pods) == 0 {
		return core.PodChoice{}, ""
	}
	pod := a.pods[a.pod]
	if len(pod.Containers) == 0 {
		return pod, ""
	}
	return pod, pod.Containers[a.container]
}

func (a *terminalActions) navigate(k tea.KeyMsg) bool {
	if k.Paste || k.Alt {
		return false
	}
	pod, _ := a.target()
	switch {
	case len(a.pods) > 1 && (k.Type == tea.KeyLeft || k.Type == tea.KeyRight):
		step := 1
		if k.Type == tea.KeyLeft {
			step = -1
		}
		a.pod = (a.pod + step + len(a.pods)) % len(a.pods)
		a.container = 0
	case len(pod.Containers) > 1 && (k.Type == tea.KeyTab || k.Type == tea.KeyShiftTab):
		step := 1
		if k.Type == tea.KeyShiftTab {
			step = -1
		}
		a.container = (a.container + step + len(pod.Containers)) % len(pod.Containers)
	default:
		return false
	}
	return true
}

// Commands go into the initial PowerShell or POSIX prompt. Interpolate only
// Kubernetes names, never log text, context names or arbitrary shell syntax.
var terminalName = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

type terminalAction struct {
	key            tea.KeyType
	label, command string
}

func (a *terminalActions) options() []terminalAction {
	pod, container := a.target()
	var actions []terminalAction
	if terminalName.MatchString(pod.Name) && len(pod.Name) <= 253 {
		name := pod.Name
		validContainer := terminalName.MatchString(container) && len(container) <= 63
		if validContainer && pod.Phase != "Succeeded" && pod.Phase != "Failed" {
			exec := "kubectl exec -it " + name + " -c " + container + " -- "
			actions = append(actions, terminalAction{tea.KeyF1, "Exec sh", exec + "sh"}, terminalAction{tea.KeyF2, "Exec bash", exec + "bash"})
		}
		actions = append(actions,
			terminalAction{tea.KeyF3, "Describe", "kubectl describe pod " + name},
			terminalAction{tea.KeyF4, "Events", "kubectl get events --field-selector 'involvedObject.kind=Pod,involvedObject.name=" + name + "' --sort-by=.metadata.creationTimestamp"})
		if validContainer {
			actions = append(actions, terminalAction{tea.KeyF5, "Previous logs", "kubectl logs " + name + " -c " + container + " --previous --tail=200 --timestamps"})
		}
		actions = append(actions, terminalAction{tea.KeyF6, "CPU/memory", "kubectl top pod " + name + " --containers"})
	}
	return append(actions, terminalAction{tea.KeyF7, "List pods", "kubectl get pods -o wide"})
}

func (a *terminalActions) command(k tea.KeyMsg) string {
	if !k.Paste && !k.Alt && k.Type <= tea.KeyF1 && k.Type >= tea.KeyF7 {
		for _, action := range a.options() {
			if k.Type == action.key {
				return action.command
			}
		}
	}
	return ""
}

func (a *terminalActions) lines(width int) []string {
	pod, container := a.target()
	var lines []string
	if pod.Name != "" {
		target := "Pod " + pod.Name
		if len(a.pods) > 1 {
			target += fmt.Sprintf("  ←→ %d/%d", a.pod+1, len(a.pods))
		}
		if container != "" {
			target += "   Container " + container
			if len(pod.Containers) > 1 {
				target += fmt.Sprintf("  Tab %d/%d", a.container+1, len(pod.Containers))
			}
		}
		if pod.Phase != "" && pod.Phase != "Running" {
			target += "   " + pod.Phase
		}
		lines = append(lines, pickerWrapLines([]string{headerStyle.Render(target)}, width)...)
	}
	var row string
	for _, option := range a.options() {
		key := strings.ToUpper(tea.KeyMsg{Type: option.key}.String())
		item := renderKey(key, option.label, true)
		if row != "" && lipgloss.Width(row)+3+lipgloss.Width(item) > width {
			lines = append(lines, row)
			row = ""
		}
		if row != "" {
			row += "   "
		}
		row += item
	}
	return append(lines, row)
}
