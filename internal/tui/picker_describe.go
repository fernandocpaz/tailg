package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/fernandocpaz/tailg/internal/kube"
)

// Keep the target pinned while the picker refreshes its inventory underneath.
type podDescription struct {
	kind   string
	pod    string
	busy   bool
	failed bool
	text   string
	lines  []string
	scroll int
}

type podDescriptionResult struct {
	request int
	text    string
	err     error
}

func (m *pickerModel) describePod(name string) tea.Cmd {
	return m.describeResource("pod", name)
}

func (m *pickerModel) describeResource(kind, name string) tea.Cmd {
	if kind != "pod" && kind != "deployment" && kind != "statefulset" {
		return nil
	}
	if m.external || !terminalName.MatchString(name) || len(name) > 253 {
		return nil
	}
	if m.selection == nil {
		m.selection = &pickerSelectionModal{kind: "workload"}
	}
	ctx, cancel := m.selectionContext()
	m.selection.cancel = cancel
	m.selectionRequest++
	request := m.selectionRequest
	m.selection.describe = &podDescription{kind: kind, pod: name, busy: true}
	runner := kube.NewRunner(m.namespace, m.kubeContext)
	return func() tea.Msg {
		defer cancel()
		// Resource/name prevents kubectl falling back to prefix matches for a deleted pod.
		text, err := runner.Run(ctx, "describe", kind+"/"+name)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return podDescriptionResult{request, text, err}
	}
}

func (d *podDescription) receive(msg podDescriptionResult, width, height int) {
	d.busy = false
	text := msg.text
	if msg.err != nil {
		text = pickerErrorSummary(msg.err)
	}
	d.text = strings.TrimRight(strings.ReplaceAll(activityText(text), "\t", "    "), "\n")
	d.failed = msg.err != nil
	if strings.TrimSpace(d.text) == "" {
		d.failed = true
		d.text = "kubectl returned no resource description."
	}
	d.resize(width, height)
}

func descriptionStyle(line string) lipgloss.Style {
	trimmed := strings.TrimSpace(line)
	key, value, _ := strings.Cut(trimmed, ":")
	value = strings.TrimSpace(value)
	switch {
	case strings.HasPrefix(trimmed, "Warning "):
		return alertStyle
	case key == "Restart Count" && value != "" && value != "0":
		return warnStyle
	case key == "Ready" || key == "State" || key == "Status" || key == "Reason":
		switch value {
		case "Running", "True", "Succeeded", "Completed":
			return okStyle
		case "False", "Failed", "Error", "OOMKilled", "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "Evicted":
			return alertStyle
		case "Waiting", "Pending", "Terminating":
			return warnStyle
		}
	case strings.HasSuffix(trimmed, ":"):
		return headerStyle
	}
	return lipgloss.NewStyle()
}

func descriptionLayout(width, height int) (int, int, []string) {
	inner := max(1, min(128, width-6))
	footer := []string{"↑↓ PgUp/PgDn Home/End · R Refresh · Esc Back"}
	if inner < lipgloss.Width(footer[0]) {
		footer = []string{"↑↓ PgUp/PgDn Home/End", "R Refresh · Esc Back"}
	}
	// Reserve two outer rows, borders, two header rows and a line counter.
	return inner, max(1, height-7-len(footer)), footer
}

// Wrap on load and resize only. Apply styles to each physical line so that
// scrolling into the middle of a long event preserves its severity.
func (d *podDescription) resize(width, height int) {
	if d.busy || width < 40 || height < 12 {
		return
	}
	inner, page, _ := descriptionLayout(width, height)
	d.lines = nil
	for _, line := range strings.Split(d.text, "\n") {
		style := descriptionStyle(line)
		if d.failed {
			style = alertStyle
		}
		for _, part := range pickerWrapLines([]string{line}, inner) {
			d.lines = append(d.lines, style.Render(part))
		}
	}
	d.scroll = min(d.scroll, max(0, len(d.lines)-page))
}

func (m *pickerModel) descriptionKey(msg tea.KeyMsg) tea.Cmd {
	d := m.selection.describe
	width, height := m.modalViewport()
	_, page, _ := descriptionLayout(width, height)
	maximum := max(0, len(d.lines)-page)
	switch msg.String() {
	case "esc", "q", "Q", "d", "D":
		m.selection.cancel()
		m.selection.cancel = nil
		m.selection.describe = nil
		if m.selection.kind == "workload" {
			m.closePickerSelection()
		}
	case "r", "R":
		if !d.busy {
			return m.describeResource(d.kind, d.pod)
		}
	case "up", "k":
		d.scroll = max(0, d.scroll-1)
	case "down", "j":
		d.scroll = min(maximum, d.scroll+1)
	case "pgup":
		d.scroll = max(0, d.scroll-page)
	case "pgdown":
		d.scroll = min(maximum, d.scroll+page)
	case "home":
		d.scroll = 0
	case "end":
		d.scroll = maximum
	}
	return nil
}

func (m pickerModel) descriptionView(width, height int) string {
	d := m.selection.describe
	inner, page, footer := descriptionLayout(width, height)
	title := "Describe " + d.kind + " · "
	lines := []string{
		headerStyle.Render(title + compactPodLabel(d.pod, inner-lipgloss.Width(title))),
		truncatePickerCell(m.kubeContext+" / "+m.namespace, inner),
	}
	if d.busy {
		lines = append(lines, "Loading "+d.kind+" description…")
	} else {
		end := min(len(d.lines), d.scroll+page)
		lines = append(lines, d.lines[d.scroll:end]...)
		lines = append(lines, dimStyle.Render(fmt.Sprintf("Lines %d–%d of %d", d.scroll+1, end, len(d.lines))))
	}
	lines = append(lines, footer...)
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accentColor).
		Foreground(modalForeground).Background(modalBackground).Padding(0, 1).Width(inner + 2).Render(strings.Join(lines, "\n"))
}
