package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// InvestigationRequest carries structured anchors only, never log or SQL text.
type InvestigationRequest struct {
	Workload, Service, Cluster, Namespace, TraceID, Source string
	From, To, TraceAt                                      time.Time
}

type InvestigationRow struct {
	Label, Incident, Baseline, TraceID string
	TraceAt                            time.Time
}
type InvestigationResult struct {
	Rows    []InvestigationRow
	Notices []string
}
type investigationView struct {
	deploymentsOpen, deploymentsLoading bool
	bookmarkPending                     bool
	deploymentRows                      []string
	deploymentNotice                    string
	deploymentSearch                    *searchController
	open, loading, drilling             bool
	generation, selected                int
	request                             InvestigationRequest
	result                              InvestigationResult
	notice, copyNotice, drillTraceID    string
	search, drillSearch                 *searchController
	drill                               spanViewState
}
type investigationMsg struct {
	generation int
	result     InvestigationResult
	err        error
}
type investigationDeploymentsMsg struct {
	generation int
	rows       []string
	err        error
}
type investigationTraceMsg struct {
	generation int
	result     SpanResult
	err        error
}

func (m model) investigationFromIssue() bool {
	return m.issueOpen && m.detailRecord == nil && !m.traceOpen
}

func (m model) investigationAnchor() (InvestigationRequest, time.Time) {
	if m.traceOpen && m.detail == "" && m.spanState.open {
		rows := m.spanRows()
		if m.spanState.index >= 0 && m.spanState.index < len(rows) {
			span := rows[m.spanState.index].span
			return InvestigationRequest{Workload: span.WorkloadName, Service: span.ServiceName, Cluster: span.ClusterName, Namespace: span.NamespaceName, TraceID: m.traceID}, span.Start
		}
	}
	if m.investigationFromIssue() {
		issues := m.activeIssues()
		if m.issueIndex >= 0 && m.issueIndex < len(issues) {
			issue := issues[m.issueIndex]
			return InvestigationRequest{Workload: issue.Workload, Cluster: issue.Cluster, Namespace: issue.Namespace, TraceID: issue.TraceID}, issue.LastSeen
		}
		return InvestigationRequest{}, time.Time{}
	}
	var workload, trace string
	var at time.Time
	record, ok := m.state.SelectedRecord(m.selected)
	if m.detailRecord != nil {
		record, ok = *m.detailRecord, true
	} else if m.traceOpen {
		rows := m.traceRows()
		if m.traceIndex >= 0 && m.traceIndex < len(rows) {
			record, ok = rows[m.traceIndex], true
		} else {
			ok = false
		}
	}
	if ok {
		workload, trace, at = record.Event.Workload, record.Fields.TraceID, record.Event.ObservedAt
		return InvestigationRequest{Workload: workload, Namespace: record.Event.Namespace, Cluster: record.Event.Cluster, TraceID: trace}, at
	}
	return InvestigationRequest{}, at
}

func investigationBounds(r TimeRange, fallback time.Duration, anchor, now time.Time) (time.Time, time.Time) {
	if !r.Valid() {
		r = TimeRange{Lookback: defaultLookback(fallback)}
	}
	from, to := r.Bounds(now)
	if r.Lookback > 0 && !anchor.IsZero() && anchor.Before(from) {
		to = minTime(now, anchor.Add(r.Lookback/2))
		from = to.Add(-r.Lookback)
	}
	return from, to
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (m model) openInvestigation() (tea.Model, tea.Cmd) {
	req, at := m.investigationAnchor()
	req.Source = m.config.InvestigationSource
	// Issue rows must be queried in their original scope, never the pane's.
	if m.investigationFromIssue() {
		req.Cluster = strings.TrimSpace(req.Cluster)
		req.Namespace = strings.TrimSpace(req.Namespace)
	} else {
		if req.Cluster == "" {
			req.Cluster = m.config.InvestigationCluster
		}
		if req.Namespace == "" {
			req.Namespace = m.config.Namespace
		}
	}
	req.From, req.To = investigationBounds(m.timeState.selection, m.config.DefaultLookback, at, time.Now())
	if req.TraceID != "" {
		req.TraceAt = at
	}
	return m.startInvestigation(req)
}

func (m model) startInvestigation(req InvestigationRequest) (tea.Model, tea.Cmd) {
	gen := m.investigation.generation + 1
	m.investigation = investigationView{open: true, generation: gen, request: req}
	if req.Workload == "" && req.Service == "" {
		m.investigation.notice = "Select a log, issue, or span with a known workload or service."
		return m, nil
	}
	if m.investigationFromIssue() && (req.Cluster == "" || req.Namespace == "") {
		m.investigation.notice = "This issue has no verified cluster and namespace. Open Investigate from a matching log line with both."
		return m, nil
	}
	if m.detail == "" && !m.issueOpen && !m.traceOpen {
		m.followsLive = false
	}
	c := &searchController{}
	m.investigation.search = c
	m.investigation.loading = true
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = c.start(ctx)
	query := m.config.Investigate
	return m, func() tea.Msg {
		timeout, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		result, err := query(timeout, req)
		if ctx.Err() != nil {
			return nil
		}
		return investigationMsg{gen, result, err}
	}
}

func (m model) receiveInvestigation(msg investigationMsg) model {
	s := &m.investigation
	if !s.open || msg.generation != s.generation {
		return m
	}
	s.loading = false
	s.result = msg.result
	if msg.err != nil {
		s.notice = msg.err.Error()
	}
	return m
}

func (m model) receiveInvestigationTrace(msg investigationTraceMsg) model {
	s := &m.investigation
	if !s.drilling || msg.generation != s.generation {
		return m
	}
	s.drill.loading = false
	s.drill.result = msg.result
	s.drill.result.SQLHistory = nil
	if msg.err != nil {
		s.drill.notice = "Could not load the trace from Dynatrace."
	}
	return m
}

func (m model) receiveInvestigationDeployments(msg investigationDeploymentsMsg) model {
	s := &m.investigation
	if !s.deploymentsOpen || msg.generation != s.generation {
		return m
	}
	s.deploymentsLoading = false
	s.deploymentRows = msg.rows
	if msg.err != nil {
		s.deploymentNotice = msg.err.Error()
	}
	return m
}

func (m model) openInvestigationDeployments() (tea.Model, tea.Cmd) {
	s := &m.investigation
	query := m.config.InvestigateDeployments
	if query == nil || s.loading || s.notice != "" {
		return m, nil
	}
	s.generation++
	s.bookmarkPending = false
	s.deploymentsOpen, s.deploymentsLoading = true, true
	s.deploymentRows, s.deploymentNotice = nil, ""
	s.deploymentSearch = &searchController{}
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = s.deploymentSearch.start(ctx)
	gen, req := s.generation, s.request
	return m, func() tea.Msg {
		timeout, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		rows, err := query(timeout, req)
		if ctx.Err() != nil {
			return nil
		}
		return investigationDeploymentsMsg{gen, rows, err}
	}
}

func investigationContext(scope InvestigationRequest, traceID string) string {
	return fmt.Sprintf("Dynatrace investigation\nSource: %s\nCluster: %s\nNamespace: %s\nTarget: %s\nIncident (UTC): %s to %s\nTrace: %s", cleanSpanText(scope.Source), cleanSpanText(scope.Cluster), cleanSpanText(scope.Namespace), cleanSpanText(investigationTarget(scope)), scope.From.UTC().Format(time.RFC3339), scope.To.UTC().Format(time.RFC3339), cleanSpanText(traceID))
}

func (m model) investigationKey(key string) (tea.Model, tea.Cmd) {
	s := &m.investigation
	if s.deploymentsOpen {
		if key == "esc" || key == "d" {
			if s.deploymentSearch != nil {
				s.deploymentSearch.stop()
			}
			s.deploymentsOpen = false
			s.generation++
			s.bookmarkPending = false
		}
		return m, nil
	}
	if s.drilling {
		switch key {
		case "esc":
			if s.drill.detail {
				s.drill.detail = false
				return m, nil
			}
			if s.drillSearch != nil {
				s.drillSearch.stop()
			}
			s.drilling = false
			s.generation++
			s.bookmarkPending = false
		case "up", "down", "space", " ", "enter", "backspace", "pgup", "pgdown":
			// Use the same waterfall navigation and detail view without changing the originating trace.
			previous := m.spanState
			m.spanState = s.drill
			next, _ := m.updateSpanKey(key)
			m.spanState = previous
			s.drill = next.(model).spanState
		}
		return m, nil
	}
	switch key {
	case "esc", "alt+i":
		if s.search != nil {
			s.search.stop()
		}
		m.investigation = investigationView{generation: s.generation + 1}
	case "up":
		s.selected = max(0, s.selected-1)
	case "down":
		s.selected = min(max(0, len(s.result.Rows)-1), s.selected+1)
	case "d":
		return m.openInvestigationDeployments()
	case "c":
		if s.loading || s.notice != "" {
			return m, nil
		}
		rowTrace := s.request.TraceID
		if s.selected < len(s.result.Rows) && s.result.Rows[s.selected].TraceID != "" {
			rowTrace = s.result.Rows[s.selected].TraceID
		}
		scope := s.request
		s.copyNotice = copyText(investigationContext(scope, rowTrace))
	case "b", "B":
		if save := m.config.SaveInvestigation; save != nil {
			req := s.request
			if s.selected >= 0 && s.selected < len(s.result.Rows) {
				if row := s.result.Rows[s.selected]; row.TraceID != "" && !row.TraceAt.IsZero() {
					req.TraceID, req.TraceAt = row.TraceID, row.TraceAt
				}
			}
			return m.saveIncident(req)
		}
	case "t", "T":
		if m.config.Spans != nil && s.request.TraceID != "" && !s.request.TraceAt.IsZero() && !s.loading {
			return m.drillInvestigationTrace(s.request.TraceID, s.request.TraceAt)
		}
	case "enter":
		if m.config.Spans == nil || s.selected >= len(s.result.Rows) {
			return m, nil
		}
		row := s.result.Rows[s.selected]
		if row.TraceID == "" || row.TraceAt.IsZero() {
			return m, nil
		}
		return m.drillInvestigationTrace(row.TraceID, row.TraceAt)
	}
	return m, nil
}

func (m model) saveIncident(req InvestigationRequest) (tea.Model, tea.Cmd) {
	s := &m.investigation
	if s.loading || s.bookmarkPending || m.config.SaveInvestigation == nil || req.Cluster == "" || req.Namespace == "" ||
		(req.Workload == "" && req.Service == "") {
		return m, nil
	}
	s.bookmarkPending = true
	gen, save := s.generation, m.config.SaveInvestigation
	return m, func() tea.Msg {
		id, err := save(req)
		return investigationBookmarkMsg{gen, id, err}
	}
}

type investigationBookmarkMsg struct {
	generation int
	id         string
	err        error
}

func (m model) receiveInvestigationBookmark(msg investigationBookmarkMsg) model {
	s := &m.investigation
	if s.open && s.generation == msg.generation {
		s.bookmarkPending = false
		s.copyNotice = "Saved bookmark " + msg.id
		if msg.err != nil {
			s.copyNotice = "Bookmark not saved: " + msg.err.Error()
		}
	}
	return m
}

func (m model) drillInvestigationTrace(id string, at time.Time) (tea.Model, tea.Cmd) {
	s := &m.investigation
	s.drilling = true
	s.drillTraceID = id
	s.generation++
	s.bookmarkPending = false
	s.drill = spanViewState{open: true, loading: true}
	s.drillSearch = &searchController{}
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = s.drillSearch.start(ctx)
	query, gen := m.config.Spans, s.generation
	return m, func() tea.Msg {
		deadline, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		result, err := query(deadline, id, at)
		if ctx.Err() != nil {
			return nil
		}
		return investigationTraceMsg{gen, result, err}
	}
}

func investigationTarget(r InvestigationRequest) string {
	if r.Service != "" {
		return r.Service
	}
	return r.Workload
}

func (m model) renderInvestigation() string {
	s := m.investigation
	if s.deploymentsOpen {
		if s.deploymentsLoading {
			return m.panel("Recorded deployments", loadingLabel("Loading Dynatrace deployment events…"), "Esc back")
		}
		if s.deploymentNotice != "" {
			return m.panel("Recorded deployments", cleanSpanText(s.deploymentNotice), "Esc back")
		}
		lines := []string{"Recorded in Grail for this scope; timing does not prove causation."}
		for _, row := range s.deploymentRows {
			lines = append(lines, truncate(cleanSpanText(row), max(1, m.width-2)))
		}
		return m.panel("Recorded deployments", strings.Join(lines, "\n"), "Esc back")
	}
	if s.drilling {
		if s.drill.loading {
			return m.panel("Representative trace", loadingLabel("Loading Dynatrace spans…"), "Esc back")
		}
		if len(s.drill.result.Spans) == 0 {
			notice := s.drill.notice
			if notice == "" {
				notice = "No retained or accessible spans for this trace."
			}
			return m.panel("Representative trace", notice, "Esc back")
		}
		m.spanState = s.drill
		m.traceID = s.drillTraceID
		return m.renderSpans()
	}
	r := s.request
	clock := func(t time.Time) string { return t.UTC().Format("Jan 02 15:04:05") }
	lines := []string{
		cleanSpanText(strings.Join([]string{r.Cluster, r.Namespace, investigationTarget(r)}, " / ")),
		fmt.Sprintf("Incident  %s–%s UTC", clock(r.From), clock(r.To)),
		fmt.Sprintf("Baseline  %s–%s UTC", clock(r.From.Add(-r.To.Sub(r.From))), clock(r.From)),
	}
	if s.loading {
		lines = append(lines, loadingLabel("Comparing retained Dynatrace requests…"))
	}
	if s.notice != "" {
		lines = append(lines, cleanSpanText(s.notice))
	}
	for _, notice := range s.result.Notices {
		lines = append(lines, cleanSpanText(notice))
	}
	if len(s.result.Rows) > 0 {
		lines = append(lines, "Incident → Baseline: observed requests / failed % / p95")
		height := max(1, m.height-len(lines)-4)
		first := max(0, s.selected-height+1)
		for i := first; i < min(len(s.result.Rows), first+height); i++ {
			row := s.result.Rows[i]
			marker := "  "
			if i == s.selected {
				marker = "> "
			}
			kind := " "
			if row.TraceID != "" {
				kind = "*"
			}
			lines = append(lines, truncate(fmt.Sprintf("%s%s → %s  %s %s", marker, cleanSpanText(row.Incident), cleanSpanText(row.Baseline), kind, cleanSpanText(row.Label)), max(1, m.width-2)))
		}
	}
	footer := "↑↓ select | Enter trace (*) | C copy context | Esc back"
	if m.config.InvestigateDeployments != nil {
		footer = "D deployments | " + footer
	}
	if m.config.SaveInvestigation != nil {
		footer = "B bookmark | " + footer
	}
	if r.TraceID != "" && !r.TraceAt.IsZero() && m.config.Spans != nil {
		footer = "T original trace | " + footer
	}
	if s.copyNotice != "" {
		lines = append([]string{cleanSpanText(s.copyNotice)}, lines...)
	}
	return m.panel("Investigate", strings.Join(lines, "\n"), footer)
}
