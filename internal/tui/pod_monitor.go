package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fernandocpaz/tailg/internal/core"
	"github.com/fernandocpaz/tailg/internal/history"
	"github.com/fernandocpaz/tailg/internal/kube"
)

const (
	podMonitorInterval         = time.Minute
	podMonitorFlashInterval    = 550 * time.Millisecond
	podMonitorActivityMinimum  = 3
	podMonitorFlashErrors      = 5
	podMonitorTimeout          = 20 * time.Second
	podMonitorWorkers          = 4
	podMonitorSilentAfterError = 3 * time.Minute
)

type podHealthKind int

const (
	podHealthIdle podHealthKind = iota
	podHealthHealthy
	podHealthWarning
	podHealthError
	podHealthCritical
	podHealthUnknown
)

type podHealthSample struct {
	lines           int
	warnings        int
	errors          int
	err             error
	lastLogAt       time.Time
	lastRecordAt    time.Time
	hasRecord       bool
	lastRecordError bool
}

type podHealthDisplay struct {
	sample             podHealthSample
	kind               podHealthKind
	warningsIncreasing bool
	reason             string
}

type podHealthScanMsg struct {
	archiveErr error
	retention  time.Duration
	generation int
	samples    map[string]podHealthSample
	scannedAt  time.Time
}

type podMonitorPollMsg struct{ generation int }
type podMonitorFlashMsg struct{ generation int }

func podMonitorPollCmd(generation int) tea.Cmd {
	return tea.Tick(podMonitorInterval, func(time.Time) tea.Msg {
		return podMonitorPollMsg{generation: generation}
	})
}

func podMonitorFlashCmd(generation int) tea.Cmd {
	return tea.Tick(podMonitorFlashInterval, func(time.Time) tea.Msg {
		return podMonitorFlashMsg{generation: generation}
	})
}

func scanPodHealthCmd(parent context.Context, rows []podPickerRow, kubeContext, namespace string, generation int) tea.Cmd {
	pods := make([]string, 0, len(rows))
	targets := make(map[string]history.Pod, len(rows))
	for _, row := range rows {
		if _, ok := targets[row.pod.Name]; row.pod.Name != "" && !ok {
			p := row.pod
			targets[p.Name] = history.Pod{Name: p.Name, UID: p.UID, App: row.app, ImageTags: p.ImageTags, Phase: p.Phase, Started: p.StartedAt}
			pods = append(pods, row.pod.Name)
		}
	}

	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, podMonitorTimeout)
		defer cancel()

		runner := kube.NewRunner(namespace, kubeContext)
		store, archiveErr := history.Open(kubeContext, namespace)
		var retention time.Duration
		if archiveErr == nil {
			retention, archiveErr = store.Retention()
		}
		var archived []history.Sample
		budget := history.MaxScanBytes
		samples := make(map[string]podHealthSample, len(pods))
		var mu sync.Mutex
		jobs := make(chan string)

		workers := min(podMonitorWorkers, len(pods))
		if workers == 0 {
			if retention > 0 {
				archiveErr = store.Prune(time.Now())
			}
			return podHealthScanMsg{generation: generation, samples: samples, scannedAt: time.Now(), retention: retention, archiveErr: archiveErr}
		}

		var wg sync.WaitGroup
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			go func() {
				defer wg.Done()
				for pod := range jobs {
					sample, output := scanOnePod(ctx, runner, pod, retention > 0)
					mu.Lock()
					if retention > 0 {
						n := min(len(output), history.MaxPodBytes, budget)
						budget -= n
						archived = append(archived, history.Sample{
							Pod: targets[pod], Lines: sample.lines, Errors: sample.errors, Warnings: sample.warnings,
							Failed: sample.err != nil, Truncated: n < len(output), Text: strings.Clone(output[len(output)-n:]),
						})
					}
					samples[pod] = sample
					mu.Unlock()
				}
			}()
		}

	feed:
		for _, pod := range pods {
			select {
			case jobs <- pod:
			case <-ctx.Done():
				break feed
			}
		}
		close(jobs)
		wg.Wait()

		if ctx.Err() != nil {
			mu.Lock()
			for _, pod := range pods {
				if _, ok := samples[pod]; !ok {
					samples[pod] = podHealthSample{err: ctx.Err()}
					if retention > 0 {
						archived = append(archived, history.Sample{Pod: targets[pod], Failed: true})
					}
				}
			}
			mu.Unlock()
		}

		at := time.Now()
		if retention > 0 && parent.Err() == nil {
			archiveErr = store.Write(parent, at, archived)
		}
		return podHealthScanMsg{generation: generation, samples: samples, scannedAt: at, archiveErr: archiveErr, retention: retention}
	}
}

func scanOnePod(ctx context.Context, runner kube.Runner, pod string, capture bool) (podHealthSample, string) {
	args := []string{"logs", "pod/" + pod, "--all-containers=true", "--since=1m", "--tail=-1", "--timestamps=true"}
	if capture {
		args = append(args, "--prefix=true")
	}
	output, err := runner.Run(ctx, args...)
	if err != nil {
		return podHealthSample{err: err}, ""
	}
	return parsePodHealthSample(pod, output), output
}

func parsePodHealthSample(pod, output string) podHealthSample {
	var sample podHealthSample
	// Keep container labels on disk. Strip kubectl's prefix before parsing
	// timestamps, continuation lines and severity for the live UI.
	prefix := "[pod/" + pod + "/"
	for line := range strings.SplitSeq(output, "\n") {
		if strings.HasPrefix(line, prefix) {
			if _, rest, ok := strings.Cut(line, "] "); ok {
				line = rest
			}
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		message, at := kube.SplitTimestamp(line)
		sample.lines++
		if at.After(sample.lastLogAt) {
			sample.lastLogAt = at
		}
		fields := core.ParseLogFields(core.LogEvent{Pod: pod, Message: message})
		// Exception continuations belong to the preceding error; they are not
		// evidence of a new, non-error log entry. Timestamp order also handles
		// kubectl concatenating container streams in a different order.
		if !core.IsLogContinuation(message) && (!sample.hasRecord || at.IsZero() || at.After(sample.lastRecordAt) || (at.Equal(sample.lastRecordAt) && fields.Level == "ERR")) {
			sample.hasRecord, sample.lastRecordAt, sample.lastRecordError = true, at, fields.Level == "ERR"
		}
		switch fields.Level {
		case "ERR":
			sample.errors++
		case "WRN":
			sample.warnings++
		}
	}
	return sample
}

func classifyPodHealth(current podHealthSample, previous podHealthSample) podHealthDisplay {
	display := podHealthDisplay{sample: current}
	if current.err != nil {
		display.kind = podHealthIdle
		return display
	}
	if current.errors >= podMonitorFlashErrors {
		display.kind = podHealthCritical
		return display
	}
	if current.errors > 0 {
		display.kind = podHealthError
		return display
	}
	if current.warnings > 0 {
		display.kind = podHealthWarning
		display.warningsIncreasing = current.warnings > previous.warnings
		return display
	}
	if current.lines < podMonitorActivityMinimum {
		display.kind = podHealthIdle
		return display
	}
	display.kind = podHealthHealthy
	return display
}

func renderMonitoredPodName(name string, health podHealthDisplay, flashOn bool) string {
	switch health.kind {
	case podHealthUnknown:
		width := lipgloss.Width(name)
		if width <= 0 {
			return name
		}
		marked := "?"
		if width > 1 {
			marked = "? " + truncatePickerCell(strings.TrimRight(name, " "), width-2)
		}
		return warnStyle.Underline(true).Render(pickerCell(marked, width))
	case podHealthCritical:
		if !flashOn {
			return dimStyle.Render(name)
		}
		return alertStyle.Render(name)
	case podHealthError:
		return alertStyle.Render(name)
	case podHealthWarning:
		return warnStyle.Render(name)
	case podHealthHealthy:
		return okStyle.Render(name)
	default:
		return dimStyle.Render(name)
	}
}

func podMonitorSummary(enabled, busy bool, last time.Time, monitorErr string) string {
	if !enabled {
		return "Monitor: OFF"
	}
	status := "Monitor: ON · every 1m"
	if busy {
		status += " · scanning"
	} else if !last.IsZero() {
		status += " · last " + last.Format("15:04:05")
	}
	if monitorErr != "" {
		status += " · " + monitorErr
	}
	return status
}

func podMonitorLegend() string {
	return fmt.Sprintf("green healthy · gray quiet · orange warnings · red errors · flashing red >= %d errors/min · ? underlined amber unknown / possibly unhealthy after 3m silence following an error", podMonitorFlashErrors)
}
