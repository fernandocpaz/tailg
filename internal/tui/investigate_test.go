package tui

import (
	"context"
	"errors"
	"fmt"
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

func TestInvestigationMissingScopeDoesNotQuery(t *testing.T) {
	m := model{ctx:context.Background(), state:core.NewFilterState(20), config:Config{
		Namespace:"default", InvestigationCluster:"default",
		Investigate:func(context.Context, InvestigationRequest)(InvestigationResult,error){t.Fatal("unverified scope queried");return InvestigationResult{},nil},
	}}
	m.state.AppendRecords(core.RecordsForEvent(core.Formatter{},core.LogEvent{ObservedAt:time.Now(),Workload:"checkout",Message:"test"},true)...)
	next, cmd := m.openInvestigation()
	if cmd != nil || !strings.Contains(next.(model).investigation.notice,"verified cluster") {t.Fatal("missing scope was not rejected")}
}

func TestInvestigationDisabledWithoutProvider(t *testing.T) {
	m := model{state:core.NewFilterState(20),width:100,height:30}
	next,_ := m.Update(tea.KeyMsg{Type:tea.KeyRunes,Alt:true,Runes:[]rune{'i'}})
	if next.(model).investigation.open || strings.Contains(next.View(),"Alt+I") {t.Fatal("provider-less viewer exposes investigation")}
}

func TestInvestigationStaleMessagesAndPartialResults(t *testing.T) {
	m := model{width:100,height:30,investigation:investigationView{open:true,loading:true,generation:3}}
	m = m.receiveInvestigation(investigationMsg{generation:2,result:InvestigationResult{Rows:[]InvestigationRow{{Label:"stale"}}}})
	if !m.investigation.loading || len(m.investigation.result.Rows)!=0 {t.Fatal("stale message accepted")}
	m = m.receiveInvestigation(investigationMsg{generation:3,result:InvestigationResult{Rows:[]InvestigationRow{{Label:"partial",TraceID:"trace",TraceAt:time.Now()}}},err:errors.New("timeout")})
	if m.investigation.loading || !strings.Contains(m.View(),"partial") || !strings.Contains(m.View(),"incomplete") {t.Fatal("partial result not shown")}
	m.config.Spans = func(context.Context,string,time.Time)(SpanResult,error){t.Fatal("partial trace opened");return SpanResult{},nil}
	_,cmd := m.investigationKey("enter")
	if cmd != nil {t.Fatal("partial result allowed drill-down")}
	next,_ := m.investigationKey("esc")
	closed := next.(model).receiveInvestigation(investigationMsg{generation:3})
	if closed.investigation.open {t.Fatal("closed view reopened")}
}

func TestInvestigationDeploymentScrollingAndPartialEvidence(t *testing.T) {
	m := model{width:100,height:12,investigation:investigationView{open:true,deploymentsOpen:true,deploymentNotice:"timeout"}}
	for i:=0;i<30;i++ {m.investigation.deploymentRows=append(m.investigation.deploymentRows,fmt.Sprintf("deployment-%02d",i))}
	next,_ := m.investigationKey("end")
	if !strings.Contains(next.View(),"deployment-29") || !strings.Contains(next.View(),"incomplete") {t.Fatal("last deployment or partial warning not visible")}
}

func TestInvestigationScopeSeparatesIssueGroups(t *testing.T) {
	now:=time.Now()
	radar:=core.NewIssueRadar(20)
	for _,cluster:=range []string{"cluster-a","cluster-b"} {
		radar.Observe(core.LogEvent{ObservedAt:now,Workload:"checkout",Namespace:"test",Cluster:cluster,Message:"ERROR checkout failed",Level:"ERROR"})
	}
	groups:=radar.Issues(now,core.IssueActiveWindow)
	if len(groups)!=2 || groups[0].Cluster==groups[1].Cluster {t.Fatalf("scope merged or lost: %#v",groups)}
	for _,g:=range groups {if g.Namespace!="test" {t.Fatalf("namespace lost: %#v",g)}}
}

func TestInvestigationClipboardContainsOnlyMetadata(t *testing.T) {
	s:=investigationContext(InvestigationRequest{Source:"provider\x1b[31m",Cluster:"cluster",Namespace:"test",Workload:"checkout",From:time.Unix(1,0),To:time.Unix(2,0)},"trace")
	if strings.Contains(s,"\x1b") || !strings.Contains(s,"Cluster: cluster") || !strings.Contains(s,"Trace: trace") {t.Fatal("invalid clipboard context")}
}
