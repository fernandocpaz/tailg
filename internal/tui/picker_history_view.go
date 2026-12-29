package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/fernandocpaz/tailg/internal/core"
	"github.com/fernandocpaz/tailg/internal/history"
)

func historyRows(height int) int { return max(1, height-9) }

func scanSummary(s history.Snapshot) string {
	label := fmt.Sprintf("%s  %6d lines  %d ERR  %d WRN", s.At.Format("2006-01-02 15:04:05"), s.Lines, s.Errors, s.Warnings)
	if s.Failed {
		return s.At.Format("2006-01-02 15:04:05") + "  SCAN FAILED"
	}
	if s.Truncated {
		return "PARTIAL  " + label
	}
	return label
}

func (m pickerModel) historyStatus(p history.Pod) string {
	for _, app := range m.allApps {
		for _, pod := range app.PodChoices {
			if p.Name != pod.Name {
				continue
			}
			if p.UID != "" && pod.UID != "" && p.UID != pod.UID {
				return "Replaced"
			}
			return pod.Phase
		}
	}
	if m.loadError != "" {
		return "Unknown"
	}
	return "Absent"
}

func (m pickerModel) historyView() string {
	w, h := m.modalViewport()
	if w < 60 || h < 13 {
		return ansi.Hardwrap("Resize to 60 × 13 for Historical Pods. Esc returns.", max(1, w), true)
	}
	a := m.archive
	page := historyRows(h)
	flatten := strings.NewReplacer("\n", " ", "\t", " ")
	clean := func(s string) string {
		return ansi.Truncate(flatten.Replace(activityText(s)), w-1, "…")
	}
	mode := "paused"
	if m.monitorEnabled {
		mode = "monitoring"
	}
	title := headerStyle.Render(clean("Historical Pods · " + m.kubeContext + " / " + m.namespace))
	status := fmt.Sprintf("Local %s · %s · %d pods · sampled every 1m", retentionLabel(m.retention), mode, len(a.records))
	sub := "  Last scan       Current     Pod"
	help := "1 24h  2 7d  3 30d  0 Clear/off  M Monitor  R Refresh"
	nav := "↑↓ PgUp/PgDn  Enter Scans  Esc Back"
	note := "Choose 1–3 to save unencrypted logs for this scope."
	if m.retention > 0 {
		note = "Snapshots can have gaps. Absent means missing from current inventory."
	}
	var body []string
	if a.busy {
		body = append(body, "Loading history…")
	} else if len(a.records) == 0 {
		if m.retention > 0 && m.monitorBusy {
			body = append(body, "Waiting for the first monitor scan…")
		} else {
			body = append(body, "No saved samples. Press B to browse Dynatrace.")
		}
	} else {
		rec := a.records[a.pod]
		selected, count := a.pod, len(a.records)
		note = rec.App + " · " + rec.ImageTags + " · " + rec.Name + " · UID " + rec.UID
		if a.page != archivePods {
			selected, count = a.scan, len(rec.Scans)
			sub = rec.Name + " · " + rec.ImageTags
			help = "Newest first · local scan times · 1m samples"
			nav = "↑↓ PgUp/PgDn Home/End  Enter Logs  Esc Back"
			note = fmt.Sprintf("Scan %d/%d · Last observed phase %s · %s", a.scan+1, count, rec.Phase, rec.App)
		}
		if a.page == archiveLogs {
			snap := rec.Scans[a.scan]
			selected, count = a.scroll, len(a.lines)
			help = "← Older scan  → Newer scan  ↑↓ PgUp/PgDn Home/End"
			nav = "Esc Back"
			status = scanSummary(snap)
			note = fmt.Sprintf("Scan %d/%d · Display rows %d–%d of %d", a.scan+1, len(rec.Scans), min(count, a.scroll+1), min(count, a.scroll+page), count)
			if count == 0 {
				body = append(body, "No lines stored for this scan.")
			}
		}
		start := max(0, min(selected-page/2, count-page))
		if a.page == archiveLogs {
			start = selected
		}
		for i := start; i < min(count, start+page); i++ {
			var line string
			switch a.page {
			case archivePods:
				r := a.records[i]
				line = fmt.Sprintf("%s  %-10s  %s", r.Scans[0].At.Format("01-02 15:04:05"), m.historyStatus(r.Pod), compactPodLabel(r.Name, w-32))
			case archiveScans:
				line = scanSummary(rec.Scans[i])
			case archiveLogs:
				line = a.lines[i]
				if style, ok := logLineStyle(core.ParseLogFields(core.LogEvent{Message: line}).Level); ok {
					line = style.Render(line)
				}
				body = append(body, line)
				continue
			}
			if i == selected {
				body = append(body, headerStyle.Render(clean("› "+line)))
			} else {
				body = append(body, "  "+ansi.Truncate(clean(line), w-3, "…"))
			}
		}
	}
	for len(body) < page {
		body = append(body, "")
	}
	if a.page == archivePods && m.retention > 0 && !m.monitorEnabled {
		help = "M Resume  1 24h  2 7d  3 30d  0 Clear/off  R Refresh"
	}
	if m.archiveError != nil {
		note = "Capture error · " + pickerErrorSummary(m.archiveError)
	}
	if a.notice != "" {
		note = a.notice
	}
	if a.confirm {
		note = "Erase ALL saved scans in this scope and disable? Y / N"
	}
	dynar := "D DynaR pod  B Browse namespace  W Window " + retentionLabel(historyWindows[a.window])
	lines := []string{title, clean(status), dimStyle.Render(clean(sub))}
	lines = append(lines, body...)
	lines = append(lines, warnStyle.Render(clean(note)), clean(nav), clean(help), clean(dynar), dimStyle.Render(clean("Dynatrace cluster · "+dynarCluster(m.kubeContext))))
	return strings.Join(lines, "\n")
}
