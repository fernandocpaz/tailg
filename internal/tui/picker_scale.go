package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/fernandocpaz/tailg/internal/core"
	"github.com/fernandocpaz/tailg/internal/kube"
)

type scaleDialog struct {
	target             core.ScaleTarget
	desired            int
	context, namespace string
	busy               bool
	message            string
}

type scaleResult struct{ err error }

func (m *pickerModel) openScale(target *core.ScaleTarget, key tea.KeyMsg) {
	if m.external {
		return
	}
	d := &scaleDialog{context: m.kubeContext, namespace: m.namespace}
	m.scale = d
	if target == nil || target.UID == "" || target.Version == "" || d.context == "" || d.namespace == "" {
		d.message = "No single verified Deployment or StatefulSet. For a mixed application, press P and choose a pod."
		return
	}
	d.target = *target
	d.desired = target.Desired + 1
	if key.String() == "-" {
		d.desired = target.Desired - 1
	}
	if d.desired < 0 {
		d.message = "Already scaled down to zero."
	}
}

func (m pickerModel) scaleView() (string, bool) {
	d := m.scale
	width, height := m.modalViewport()
	inner := max(1, min(84, width-6))
	rows := []string{"Scale workload", "Context: " + activityText(d.context), "Namespace: " + activityText(d.namespace)}
	if d.target.Name != "" {
		rows = append(rows, d.target.Kind+"/"+d.target.Name)
	}
	if d.message != "" {
		rows = append(rows, d.message, "Esc Back")
	} else {
		rows = append(rows, fmt.Sprintf("Desired replicas: %d → %d", d.target.Desired, d.desired))
		if d.desired == 0 {
			rows = append(rows, alertStyle.Render("This stops all replicas."))
		}
		rows = append(rows, "An autoscaler or GitOps may override this change.")
		if d.busy {
			rows = append(rows, "Submitting…")
		} else {
			rows = append(rows, "Y Confirm  ·  N / Esc Cancel")
		}
	}
	rows = pickerWrapLines(rows, inner)
	if width < 40 || len(rows)+2 > height {
		return "Resize to see scale details. Esc Back", false
	}
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accentColor).
		Foreground(modalForeground).Background(modalBackground).Padding(0, 1).Width(inner + 2).Render(strings.Join(rows, "\n")), true
}

func (m pickerModel) scaleKey(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	d := m.scale
	if d.busy {
		return m, nil
	}
	switch key.String() {
	case "esc", "q", "n", "N", "ctrl+c":
		m.scale = nil
	case "y", "Y":
		if _, visible := m.scaleView(); !visible || d.message != "" {
			return m, nil
		}
		d.busy = true
		ctx, cancel := m.selectionContext()
		runner := kube.NewRunner(d.namespace, d.context)
		target, desired := d.target, d.desired
		return m, func() tea.Msg {
			defer cancel()
			return scaleResult{runner.Scale(ctx, target, desired)}
		}
	}
	return m, nil
}

func (m *pickerModel) finishScale(result scaleResult) tea.Cmd {
	d := m.scale
	if d == nil || !d.busy {
		return nil
	}
	d.busy = false
	if result.err != nil {
		d.message = "Scale not confirmed. Check the refreshed count. " + activityText(pickerErrorSummary(result.err))
	} else {
		d.message = fmt.Sprintf("Requested %d → %d replicas.", d.target.Desired, d.desired)
	}
	// Ignore an inventory request that started before the write.
	m.inventoryBusy = false
	return m.refreshPickerInventory()
}

func podlessWorkload(app core.AppChoice) bool {
	return app.Workload != nil && len(app.Pods) == 0
}

func noLogsReason(app core.AppChoice) string {
	if podlessWorkload(app) {
		return "No pods to stream. Press D to describe the workload or + to scale up."
	}
	if app.CronJob != nil && len(app.Pods) == 0 {
		return "This CronJob has no retained pods. Press X to run it now."
	}
	return ""
}
