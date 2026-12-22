package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/fernandocpaz/tailg/internal/core"
)

// InvestigationRequest carries structured anchors only, never log or SQL text.
type InvestigationRequest struct {
	Workload, Service, Cluster, Namespace, TraceID, Source string
	From, To                                               time.Time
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
	deploymentRows                      []string
	deploymentNotice                    string
	deploymentOffset int
	originRecord core.LogRecord
	originRecordValid, originFollowsLive bool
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

func (m model) investigationAnchor() (InvestigationRequest, time.Time) {
	if m.traceOpen && m.detail == "" && m.spanState.open {
		rows := m.spanRows()
		if m.spanState.index >= 0 && m.spanState.index < len(rows) {
			span := rows[m.spanState.index].span
			return InvestigationRequest{Workload: span.WorkloadName, Service: span.ServiceName, Cluster: span.ClusterName, Namespace: span.NamespaceName, TraceID: m.traceID}, span.Start
		}
	}
	if m.issueOpen && m.detailRecord == nil && !m.traceOpen {
		issues := m.activeIssues()
		if m.issueIndex >= 0 && m.issueIndex < len(issues) {
			issue := issues[m.issueIndex]
			return InvestigationRequest{Workload: issue.Workload, Namespace: issue.Namespace, Cluster: issue.Cluster, TraceID: issue.TraceID}, issue.LastSeen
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
	// Scope must come from the selected evidence, not a potentially broader pane default.
	req.Cluster = strings.TrimSpace(req.Cluster)
	req.Namespace = strings.TrimSpace(req.Namespace)
	req.From, req.To = investigationBounds(m.timeState.selection, m.config.DefaultLookback, at, time.Now())
	gen := m.investigation.generation + 1
	m.investigation = investigationView{open: true, generation: gen, request: req}
	if req.Workload == "" && req.Service == "" {
		m.investigation.notice = "Select a log, issue, or span with a known workload or service."
		return m, nil
	}
	if req.Cluster == "" || req.Namespace == "" {
		m.investigation.notice = "Investigation requires a verified cluster and namespace on the selected evidence."
		return m, nil
	}
	if m.detail == "" && !m.issueOpen && !m.traceOpen {
		m.investigation.originRecord, m.investigation.originRecordValid = m.state.SelectedRecord(m.selected)
		m.investigation.originFollowsLive = m.followsLive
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
		s.notice = "Investigation incomplete: " + msg.err.Error()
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
		s.drill.notice = "Trace incomplete or unavailable: " + cleanSpanText(msg.err.Error())
		if len(s.drill.result.Spans) > 0 {
			if s.drill.result.Warning != "" { s.drill.result.Warning += " | " }
			s.drill.result.Warning += s.drill.notice
		}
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
	s.deploymentsOpen, s.deploymentsLoading = true, true
	s.deploymentRows, s.deploymentNotice = nil, ""
	s.deploymentOffset = 0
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
	return fmt.Sprintf("Incident investigation\nSource: %s\nCluster: %s\nNamespace: %s\nTarget: %s\nIncident (UTC): %s to %s\nTrace: %s", cleanSpanText(scope.Source), cleanSpanText(scope.Cluster), cleanSpanText(scope.Namespace), cleanSpanText(investigationTarget(scope)), scope.From.UTC().Format(time.RFC3339), scope.To.UTC().Format(time.RFC3339), cleanSpanText(traceID))
}

func (m model) investigationKey(key string) (tea.Model, tea.Cmd) {
	s := &m.investigation
	if s.deploymentsOpen {
		switch key {
		case "up": s.deploymentOffset = max(0, s.deploymentOffset-1)
		case "down": s.deploymentOffset = min(max(0, len(s.deploymentRows)-1), s.deploymentOffset+1)
		case "pgup": s.deploymentOffset = max(0, s.deploymentOffset-max(1,m.height-5))
		case "pgdown": s.deploymentOffset = min(max(0,len(s.deploymentRows)-1),s.deploymentOffset+max(1,m.height-5))
		case "home": s.deploymentOffset = 0
		case "end": s.deploymentOffset = max(0,len(s.deploymentRows)-1)
		}
		if key == "esc" || key == "d" {
			if s.deploymentSearch != nil {
				s.deploymentSearch.stop()
			}
			s.deploymentsOpen = false
			s.generation++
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
		if s.originRecordValid {
			found := false
			for i, record := range m.state.Records() {
				if record.ID == s.originRecord.ID {
					m.selected = i
					m.scrollToSelection()
					found = true
					break
				}
			}
			if !found {
				m.selected = min(max(0,m.selected),max(0,m.state.VisibleCount()-1))
				m.scrollToSelection()
				m.notice = "Original log is no longer visible in the current buffer or filter."
			}
			m.followsLive = s.originFollowsLive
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
	case "enter":
		if s.loading || s.notice != "" || m.config.Spans == nil || s.selected >= len(s.result.Rows) {
			return m, nil
		}
		row := s.result.Rows[s.selected]
		if row.TraceID == "" || row.TraceAt.IsZero() {
			return m, nil
		}
		s.drilling = true
		s.drillTraceID = row.TraceID
		s.generation++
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
			result, err := query(deadline, row.TraceID, row.TraceAt)
			if ctx.Err() != nil {
				return nil
			}
			return investigationTraceMsg{gen, result, err}
		}
	}
	return m, nil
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
			return m.panel("Recorded deployments", loadingLabel("Loading deployment events…"), "Esc back")
		}
		lines := []string{"Recorded for this scope; timing does not prove causation."}
		if s.deploymentNotice != "" {
			lines = append(lines, truncate("Deployment evidence incomplete: "+cleanSpanText(s.deploymentNotice), max(1,m.width-2)))
		}
		if len(s.deploymentRows) == 0 && s.deploymentNotice == "" {
			lines = append(lines, "No recorded deployments in this time window.")
		}
		height := max(1,m.height-len(lines)-4)
		first := min(s.deploymentOffset,max(0,len(s.deploymentRows)-height))
		for _, row := range s.deploymentRows[first:min(len(s.deploymentRows),first+height)] {
			lines = append(lines, truncate(cleanSpanText(row), max(1, m.width-2)))
		}
		return m.panel("Recorded deployments", strings.Join(lines, "\n"), "↑↓ PgUp/PgDn scroll | Esc back")
	}
	if s.drilling {
		if s.drill.loading {
			return m.panel("Representative trace", loadingLabel("Loading spans…"), "Esc back")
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
		lines = append(lines, loadingLabel("Comparing retained requests…"))
	}
	if s.notice != "" {
		lines = append(lines, cleanSpanText(s.notice))
	}
	for _, notice := range s.result.Notices {
		lines = append(lines, cleanSpanText(notice))
	}
	if !s.loading && s.notice == "" && len(s.result.Rows) == 0 {
		lines = append(lines,"No retained comparison evidence in this time window.")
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
	if s.copyNotice != "" {
		footer = s.copyNotice + " | " + footer
	}
	return m.panel("Investigate", strings.Join(lines, "\n"), footer)
}
