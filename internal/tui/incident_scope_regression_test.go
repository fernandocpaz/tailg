package tui

import (
	"context"
	"github.com/fernandocpaz/tailg/internal/core"
	"testing"
	"time"
)

func TestReleasedIssueBookmarkScope(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct{ name, cluster, namespace string }{
		{"selected", "fixture-cluster-a", "fixture-team-a"},
		{"unknown", "", "fixture-team-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var queried, saved InvestigationRequest
			m := model{ctx: context.Background(), issues: core.NewIssueRadar(20), issueOpen: true, config: Config{
				Namespace: "pane-team", InvestigationCluster: "pane-cluster", InvestigationSource: "example",
				Investigate: func(_ context.Context, r InvestigationRequest) (InvestigationResult, error) {
					queried = r
					return InvestigationResult{}, nil
				},
				SaveInvestigation: func(r InvestigationRequest) (string, error) { saved = r; return "fictional", nil },
			}}
			m.issues.Observe(core.LogEvent{ObservedAt: now, Cluster: tc.cluster, Namespace: tc.namespace, Workload: "checkout", Message: "ERROR checkout failed", Level: "ERROR"})
			if len(m.activeIssues()) != 1 {
				t.Fatal("fixture did not produce an issue")
			}
			next, cmd := m.openInvestigation()
			if tc.cluster == "" {
				if _, save := next.(model).investigationKey("b"); save != nil {
					t.Fatal("unverified scope was saved")
				}
				if cmd != nil {
					cmd()
					t.Errorf("unverified evidence queried %s/%s", queried.Cluster, queried.Namespace)
				}
				return
			}
			if cmd == nil {
				t.Fatal("selected issue did not load")
			}
			m = next.(model).receiveInvestigation(cmd().(investigationMsg))
			next, save := m.investigationKey("b")
			if save == nil {
				t.Fatal("bookmark action did not run")
			}
			next.(model).receiveInvestigationBookmark(save().(investigationBookmarkMsg))
			if queried.Cluster != tc.cluster || queried.Namespace != tc.namespace || saved != queried {
				t.Errorf("query %s/%s, saved %s/%s, want %s/%s", queried.Cluster, queried.Namespace, saved.Cluster, saved.Namespace, tc.cluster, tc.namespace)
			}
		})
	}
}

func TestReleasedIssueGroupingScope(t *testing.T) {
	now := time.Now()
	radar := core.NewIssueRadar(20)
	for _, ns := range []string{"fixture-a", "fixture-b"} {
		radar.Observe(core.LogEvent{ObservedAt: now, Cluster: "fixture", Namespace: ns, Workload: "checkout", Message: "ERROR checkout failed", Level: "ERROR"})
	}
	if n := len(radar.Issues(now, core.IssueActiveWindow)); n != 2 {
		t.Errorf("want separate issues by namespace, observed %d", n)
	}
}
