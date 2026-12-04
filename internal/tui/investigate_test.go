package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/fernandocpaz/tailg/internal/core"
)

func TestInvestigateUsesStructuredAnchorAndReturnsToOriginalFilter(t *testing.T) {
	now := time.Now().UTC()
	traceID := "123456789012345678901234567890ab"
	var requested InvestigationRequest
	var traceAt time.Time
	m := model{ctx: context.Background(), width: 110, height: 30, state: core.NewFilterState(50),
		config: Config{Namespace: "ns", InvestigationCluster: "selected-cluster",
			Investigate: func(ctx context.Context, r InvestigationRequest) (InvestigationResult, error) {
				requested = r
				return InvestigationResult{Rows: []InvestigationRow{{Label: "Overall", Incident: "20 / 5% / 20ms", TraceID: traceID, TraceAt: now}}}, nil
			},
			Spans: func(ctx context.Context, id string, at time.Time) (SpanResult, error) {
				traceAt = at
				return SpanResult{Spans: []Span{{ID: "span", Name: "representative", Start: now, End: now.Add(time.Second)}}}, nil
			},
		},
	}
	m.state.SetFilter("test filter")
	event := core.LogEvent{ObservedAt: now, Message: "test filter with private payload", Workload: "checkout", Namespace: "ns", Cluster: "cluster"}
	records := core.RecordsForEvent(core.Formatter{}, event, true)
	if len(records) == 0 {
		t.Fatal("fixture contains no records")
	}
	m.state.AppendRecords(records...)
	modelNext, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Alt: true, Runes: []rune{'i'}})
	if cmd == nil {
		t.Fatalf("Investigate did not open: %#v", modelNext.(model).investigation)
	}
	current := modelNext.(model).receiveInvestigation(cmd().(investigationMsg))
	if requested.Cluster != "cluster" || requested.Namespace != "ns" || requested.Workload != "checkout" {
		t.Fatalf("wrong request: %#v", requested)
	}
	if !strings.Contains(current.View(), "20 / 5% / 20ms") {
		t.Fatalf("summary not visible: %s", current.View())
	}
	next, drill := current.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if drill == nil {
		t.Fatal("trace drill-down not started")
	}
	current = next.(model).receiveInvestigationTrace(drill().(investigationTraceMsg))
	if !traceAt.Equal(now) || !strings.Contains(current.View(), traceID) {
		t.Fatal("trace drill-down did not retain the observed trace timestamp and ID")
	}
	next, _ = current.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if !next.(model).investigation.open || next.(model).investigation.drilling {
		t.Fatal("Esc did not return to comparison")
	}
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyEsc})
	final := next.(model)
	if final.investigation.open || final.selected != m.selected || final.state.Filter() != m.state.Filter() {
		t.Fatal("Esc did not preserve the original log selection and filter")
	}
}

func TestInvestigationBoundsPinHistoricalAnchorsAndFixedWindows(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	anchor := now.Add(-3 * time.Hour)
	from, to := investigationBounds(TimeRange{Lookback: 30 * time.Minute}, 0, anchor, now)
	if !to.Equal(anchor.Add(15*time.Minute)) || to.Sub(from) != 30*time.Minute {
		t.Fatalf("%s to %s", from, to)
	}
	f, w := investigationBounds(TimeRange{Start: from, End: to}, 0, now, now)
	if !f.Equal(from) || !w.Equal(to) {
		t.Fatal("fixed window shifted")
	}
}

func TestInvestigationDeploymentOverlayDoesNotReplaceComparison(t *testing.T) {
	m := model{ctx: context.Background(), width: 100, height: 30,
		investigation: investigationView{open: true, result: InvestigationResult{Rows: []InvestigationRow{{Label: "Original"}}}},
		config: Config{InvestigateDeployments: func(context.Context, InvestigationRequest) ([]string, error) {
			return []string{"Recorded test deployment"}, nil
		}},
	}
	next, cmd := m.investigationKey("d")
	if cmd == nil {
		t.Fatal("deployment load did not start")
	}
	current := next.(model).receiveInvestigationDeployments(cmd().(investigationDeploymentsMsg))
	if !strings.Contains(current.View(), "Recorded test deployment") {
		t.Fatal("deployment marker not shown")
	}
	next, _ = current.investigationKey("esc")
	if !strings.Contains(next.View(), "Original") {
		t.Fatal("did not restore incident comparison")
	}
}
