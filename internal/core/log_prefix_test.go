package core

import (
	"strings"
	"testing"
	"time"
)

func TestCleanIssueLogPrefix(t *testing.T) {
	if got := cleanIssueSummary("13:02:47 ERR Warning from [orders]"); got != "Warning from [orders]" {
		t.Errorf("first message word misread as level: %q", got)
	}
	for _, level := range strings.Fields("ERR ERROR FTL FATAL CRIT CRITICAL WRN WARN WARNING INF INFO INFORMATION DBG DEBUG VRB VERBOSE TRC TRACE") {
		line := "[pod] [2026-12-22 13:02:47.254 EST " + level + "] msg"
		if got := cleanIssueSummary(line); got != "msg" {
			t.Errorf("cleanIssueSummary(%q) = %q, want msg", line, got)
		}
	}
	for _, prefix := range []string{
		"[13:02:47 INF]", "13:02:47 ERROR", "[13:02:47 UTC ERR]",
		"[2026-12-22 13:02:47 ERR]", "[2026-12-22T13:02:47Z ERR]",
		"[2026-12-22 13:02:47.254 Z ERR]", "[2026-12-22T13:02:47.254-05:00 ERR]",
		"[2026-12-22 13:02:47 -05:00 ERR]", "[2026-12-22 13:02:47 UTC ERR]",
	} {
		const body = "[orders] due 2026-12-23 [confirmed]"
		if got := cleanIssueSummary(prefix + " " + body); got != body {
			t.Errorf("prefix %q left summary %q, want %q", prefix, got, body)
		}
	}
}

func TestIssueRadarIgnoresLogDateAndZone(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 3, 0, 0, time.UTC)
	for _, body := range []string{
		"OrderWorker: The database is not available.",
		"[2026-12-21 11:22:33 UTC INF] copied from [orders]",
	} {
		radar := NewIssueRadar(10)
		lines := []string{
			"[2026-12-22 13:02:47.254 EST ERR] " + body,
			"[pod] [2026-12-22 12:01:02.345 EDT ERR] " + body,
		}
		for i, line := range lines {
			radar.Observe(LogEvent{Pod: "pod", Container: "worker", Message: line, ObservedAt: now.Add(time.Duration(i) * time.Second)})
		}
		issues := radar.Issues(now.Add(time.Second), IssueActiveWindow)
		if len(issues) != 1 || issues[0].Count != 2 {
			t.Fatalf("want one issue with two occurrences, got %+v", issues)
		}
		issue := issues[0]
		if issue.Kind != "ERROR" || issue.Summary != body || issue.FullSummary != body || issue.SearchTerm != body {
			t.Fatalf("want general error with body %q, got %+v", body, issue)
		}
		if !issue.FirstSeen.Equal(now) || !issue.LastSeen.Equal(now.Add(time.Second)) {
			t.Fatalf("expected Kubernetes event times, got %+v", issue)
		}
		query, err := CompileLogQuery(issue.SearchTerm)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range lines {
			if !query.Matches(LogRecord{Text: line}) {
				t.Errorf("search %q missed %q", issue.SearchTerm, line)
			}
		}
	}
}

func TestHeartbeatLogClock(t *testing.T) {
	observed := time.Date(2026, 12, 22, 13, 3, 0, 0, time.UTC)
	for _, prefix := range []string{
		"[pod] [2026-12-22 13:02:47.254 EST INF]", "[2026-12-22T13:02:47Z INF]",
		"[2026-12-22 13:02:47 -05:00 INF]", "[13:02:47 INF]", "INFO [13:02:47]",
	} {
		sample, ok := ParseHeartbeat("pod", "worker", prefix+" Heartbeat: ok=3", observed)
		if !ok || !sample.Timestamp.Equal(observed.Add(-13*time.Second)) || sample.OK != 3 {
			t.Errorf("heartbeat with %q = %+v, ok=%v", prefix, sample, ok)
		}
	}
}
