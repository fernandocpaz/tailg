package tui

import (
	"context"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestInvestigationBookmarkUsesPinnedRequestAndSelectedTrace(t *testing.T) {
	at := time.Date(2026, 1, 20, 14, 0, 0, 0, time.UTC)
	anchor := InvestigationRequest{Source: "example", Cluster: "c1", Namespace: "demo-shop", Service: "orders",
		From: at, To: at.Add(time.Minute)}
	var saved InvestigationRequest
	m := model{
		investigation: investigationView{open: true, request: anchor, result: InvestigationResult{
			Rows: []InvestigationRow{{Label: "example", TraceID: "selected", TraceAt: at.Add(time.Second)}},
		}},
		config: Config{SaveInvestigation: func(req InvestigationRequest) (string, error) { saved = req; return "abcdef123456", nil }},
	}
	next, cmd := m.investigationKey("b")
	if cmd == nil {
		t.Fatal("B did not save")
	}
	m = next.(model)
	if _, duplicate := m.investigationKey("b"); duplicate != nil {
		t.Fatal("duplicate in-flight save")
	}
	m = m.receiveInvestigationBookmark(cmd().(investigationBookmarkMsg))
	if saved.Source != anchor.Source || saved.Service != anchor.Service || saved.From != anchor.From ||
		saved.To != anchor.To || saved.TraceID != "selected" || saved.TraceAt != at.Add(time.Second) ||
		m.investigation.copyNotice != "Saved bookmark abcdef123456" {
		t.Fatalf("saved %+v, notice %s", saved, m.investigation.copyNotice)
	}
}

func TestPinnedInvestigationOpensExactBookmarkAndOriginalTrace(t *testing.T) {
	at := time.Date(2026, 1, 20, 14, 0, 0, 0, time.UTC)
	anchor := InvestigationRequest{Source: "example", Cluster: "c1", Namespace: "demo-shop", Service: "orders",
		From: at, To: at.Add(time.Minute), TraceID: "original", TraceAt: at.Add(time.Second)}
	var requested InvestigationRequest
	var traceID string
	var traceAt time.Time
	m := model{config: Config{
		Investigate: func(_ context.Context, req InvestigationRequest) (InvestigationResult, error) {
			requested = req
			return InvestigationResult{}, nil
		},
		Spans: func(_ context.Context, id string, at time.Time) (SpanResult, error) {
			traceID, traceAt = id, at
			return SpanResult{}, nil
		},
	}}
	next, cmd := m.startInvestigation(anchor)
	session := investigationSession{next.(model), cmd}
	updated, _ := session.Update(session.Init()())
	updated, drill := updated.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	if drill == nil {
		t.Fatal("saved trace was not available")
	}
	updated, _ = updated.Update(drill())
	if requested != anchor || traceID != anchor.TraceID || traceAt != anchor.TraceAt || !updated.(investigationSession).panel.investigation.drilling {
		t.Fatalf("comparison %+v or trace %s at %s changed", requested, traceID, traceAt)
	}
}
