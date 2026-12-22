package core

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	IssueActiveWindow           = 5 * time.Minute
	SlowRequestThreshold        = 250 * time.Millisecond
	DefaultSlowRequestThreshold = SlowRequestThreshold
	defaultIssueLimit           = 200
)

type IssueSeverity string

const (
	IssueError   IssueSeverity = "ERR"
	IssueWarning IssueSeverity = "WRN"
)

type Issue struct {
	Namespace, Cluster string
	Workload string
	Key      string
	Severity IssueSeverity
	Kind     string
	Summary  string
	// FullSummary contains the complete cleaned issue text. Summary remains a
	// compact form for stable reports and narrow displays.
	FullSummary string
	SearchTerm  string
	Service     string
	Pods        []string
	Count       int
	TotalCount  int
	FirstSeen   time.Time
	LastSeen    time.Time
	Increasing  bool
	New         bool
	MaxDuration time.Duration
	TraceID     string
	Endpoint    string
}

type IssueStats struct {
	Groups   int
	Events   int
	Errors   int
	Warnings int
	New      int
}

// ClassifyIssue returns the normalized issue represented by a log event. The
// returned key is stable for events that IssueRadar would group together.
func ClassifyIssue(event LogEvent) (Issue, bool) {
	if event.Started || event.Replayed {
		return Issue{}, false
	}
	fields := ParseLogFields(event)
	detected, ok := detectIssueFields(event, fields)
	service := issueService(event, fields)
	if IsSlowRequest(fields) {
		method := normalizeHTTPMethod(fields.Method)
		endpoint := normalizeEndpoint(fields.Path)
		severity := IssueWarning
		if ok && detected.severity == IssueError {
			severity = IssueError
		}
		key := workloadIssuePrefix(event) + service + "\x00SLOW REQUEST\x00" + method + "\x00" + endpointFingerprint(endpoint)
		summary := fmt.Sprintf("slow %s %s (>250ms)", method, endpoint)
		return Issue{
			Key: key, Workload: event.Workload, Namespace: event.Namespace, Cluster: event.Cluster, Severity: severity, Kind: "SLOW REQUEST", Summary: summary, FullSummary: summary,
			SearchTerm: slowSearchTerm(method, endpoint),
			Service:    service, MaxDuration: fields.Duration, TraceID: fields.TraceID, Endpoint: endpoint,
		}, true
	}
	if !ok {
		return Issue{}, false
	}
	key := workloadIssuePrefix(event) + service + "\x00" + detected.kind + "\x00" + issueFingerprint(detected.summary)
	return Issue{
		Key: key, Workload: event.Workload, Namespace: event.Namespace, Cluster: event.Cluster, Severity: detected.severity, Kind: detected.kind, Summary: detected.summary, FullSummary: detected.fullSummary,
		SearchTerm: detected.search, Service: service, MaxDuration: fields.Duration,
		TraceID: fields.TraceID, Endpoint: normalizeEndpoint(fields.Path),
	}, true
}

func slowSearchTerm(method, endpoint string) string {
	path := endpoint
	if strings.ContainsAny(path, " \t\"") {
		path = `"` + strings.ReplaceAll(path, `"`, `\"`) + `"`
	}
	return fmt.Sprintf("duration:>250ms method:%s path:%s", method, path)
}

// IsSlowRequest reports whether parsed fields identify an HTTP request whose
// duration strictly exceeds the default slow-request threshold.
func IsSlowRequest(fields LogFields) bool {
	return fields.HasDuration && fields.Duration > DefaultSlowRequestThreshold &&
		normalizeHTTPMethod(fields.Method) != "" && normalizeEndpoint(fields.Path) != ""
}

func workloadIssuePrefix(event LogEvent) string {
	prefix := ""
	if event.Namespace != "" || event.Cluster != "" {
		prefix = "\x00scope\x00" + event.Cluster + "\x00" + event.Namespace + "\x00"
	}
	if event.Workload != "" {
		prefix += event.Workload + "\x00"
	}
	return prefix
}

func issueService(event LogEvent, fields LogFields) string {
	service := strings.TrimSpace(fields.Service)
	if service == "" {
		service = strings.TrimSpace(event.Container)
	}
	if service == "" {
		service = "logs"
	}
	return service
}

func normalizeHTTPMethod(method string) string {
	return strings.ToUpper(strings.TrimSpace(method))
}

// normalizeEndpoint keeps a usable route sample while removing query values.
// endpointFingerprint additionally replaces obvious path IDs for grouping.
func normalizeEndpoint(path string) string {
	path = strings.TrimSpace(path)
	if index := strings.IndexAny(path, "?#"); index >= 0 {
		path = path[:index]
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if index := strings.Index(path, "://"); index >= 0 {
		path = path[index+3:]
		if slash := strings.IndexByte(path, '/'); slash >= 0 {
			path = path[slash:]
		} else {
			path = "/"
		}
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path
}

var (
	issuePathUUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	issuePathHex  = regexp.MustCompile(`(?i)^[0-9a-f]{16,}$`)
	issuePathNum  = regexp.MustCompile(`^[0-9]+$`)
)

func endpointFingerprint(endpoint string) string {
	parts := strings.Split(endpoint, "/")
	for index, part := range parts {
		if issuePathNum.MatchString(part) || issuePathUUID.MatchString(part) || issuePathHex.MatchString(part) {
			parts[index] = "{id}"
		}
	}
	return strings.Join(parts, "/")
}

type issueRecord struct {
	issue   Issue
	buckets map[int64]*issueBucket
}

type issueBucket struct {
	count int
	pods  map[string]struct{}
}

type IssueRadar struct {
	mu        sync.RWMutex
	maxGroups int
	groups    map[string]*issueRecord
	baseline  time.Time
}

type detectedIssue struct {
	severity    IssueSeverity
	kind        string
	summary     string
	fullSummary string
	search      string
}

const issueTimeLevel = LogTimePattern + `\s+` + LogLevelPattern

// Try the timestamp before the optional pod so a second prefix stays in the message.
var issueLogPrefix = regexp.MustCompile(`(?i)^(?:\[[^\]]+\]\s*)??(?:\[` + issueTimeLevel + `\]|` + issueTimeLevel + `\b)\s*`)

var (
	issueHTTP5xxPattern = regexp.MustCompile(`(?i)\b(http(/[0-9.]+)?\s+|status(\s+code)?\s*[=:]?\s*|responded\s+)(5\d\d)\b`)
	issueException      = regexp.MustCompile(`(?i)\b[A-Za-z_][A-Za-z0-9_.]*(Exception|Error)\b`)
	issueTimeout        = regexp.MustCompile(`(?i)\b(timeout|timed\s+out|deadline\s+exceeded)\b`)
	issueConnection     = regexp.MustCompile(`(?i)\b(connection|socket)\s+(refused|reset|failed|closed|aborted|unavailable)\b`)
	issuePanic          = regexp.MustCompile(`(?i)\b(panic|fatal|critical|unhandled)\b`)
	issueResource       = regexp.MustCompile(`(?i)\b(deadlock|out\s+of\s+memory|oomkilled|crashloopbackoff)\b`)
	issueFailure        = regexp.MustCompile(`(?i)\b(errors?|failed|failure|faulted|unavailable)\b`)
	issueRetry          = regexp.MustCompile(`(?i)\b(retry|retrying|backoff|throttled|throttling|rate\s+limit(ed)?)\b`)
	issueZeroCounter    = regexp.MustCompile(`(?i)\b(errors?|failed|failures?|faults?|dlq)\s*[=:]\s*0\b`)
	issueNegation       = regexp.MustCompile(`(?i)\bno\s+(errors?|failures?|faults?)\b`)
	issueLeadingLevel   = regexp.MustCompile(`(?i)^\s*(ERR|ERROR|FATAL|CRIT|CRITICAL|WRN|WARN|WARNING)(\s+|:\s*|$)`)
	issueGUID           = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	issueLongHex        = regexp.MustCompile(`(?i)\b[0-9a-f]{12,}\b`)
	issueNumber         = regexp.MustCompile(`\b\d+(\.\d+)?\b`)
	issueWhitespace     = regexp.MustCompile(`\s+`)
)

func NewIssueRadar(maxGroups int) *IssueRadar {
	if maxGroups <= 0 {
		maxGroups = defaultIssueLimit
	}
	return &IssueRadar{maxGroups: maxGroups, groups: map[string]*issueRecord{}, baseline: time.Now().UTC()}
}

// SetBaseline marks all currently known issue groups as recurring. A group is
// NEW only when its first observed event has a non-zero ObservedAt timestamp
// strictly after this baseline. This deliberately uses source event time, so
// historical records loaded after the session starts remain recurring.
func (r *IssueRadar) SetBaseline(now time.Time) {
	if r == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.baseline = now.UTC()
	for _, record := range r.groups {
		record.issue.New = false
	}
}

func (r *IssueRadar) Observe(event LogEvent) bool {
	if r == nil {
		return false
	}
	if event.Started || event.Replayed {
		return false
	}
	classified, ok := ClassifyIssue(event)
	if !ok {
		return false
	}
	observed := event.ObservedAt
	if observed.IsZero() {
		observed = time.Now()
	}
	key := classified.Key
	hasObservedAt := !event.ObservedAt.IsZero()

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.groups == nil {
		r.groups = map[string]*issueRecord{}
	}
	record := r.groups[key]
	if record == nil {
		if len(r.groups) >= r.maxGroups {
			r.evictOldestLocked()
		}
		record = &issueRecord{
			issue: Issue{
				Workload:    classified.Workload,
				Namespace: classified.Namespace,
				Cluster: classified.Cluster,
				Key:         key,
				Severity:    classified.Severity,
				Kind:        classified.Kind,
				Summary:     classified.Summary,
				FullSummary: classified.FullSummary,
				SearchTerm:  classified.SearchTerm,
				Service:     classified.Service,
				FirstSeen:   observed,
				New:         hasObservedAt && !r.baseline.IsZero() && event.ObservedAt.After(r.baseline),
				MaxDuration: classified.MaxDuration,
				TraceID:     classified.TraceID,
				Endpoint:    classified.Endpoint,
			},
			buckets: map[int64]*issueBucket{},
		}
		r.groups[key] = record
	}
	if classified.Severity == IssueError {
		record.issue.Severity = IssueError
	}
	// Out-of-order historical delivery can reveal that a group existed before
	// the session baseline. In that case it is recurring even if a newer event
	// created the group first.
	if record.issue.New && hasObservedAt && !r.baseline.IsZero() && !event.ObservedAt.After(r.baseline) {
		record.issue.New = false
	}
	if classified.MaxDuration > record.issue.MaxDuration {
		record.issue.MaxDuration = classified.MaxDuration
		record.issue.TraceID = classified.TraceID
		record.issue.Endpoint = classified.Endpoint
		if classified.Kind == "SLOW REQUEST" {
			record.issue.Summary = classified.Summary
			record.issue.FullSummary = classified.FullSummary
			record.issue.SearchTerm = classified.SearchTerm
		}
	}
	if record.issue.TraceID == "" && classified.TraceID != "" && classified.MaxDuration >= record.issue.MaxDuration {
		record.issue.TraceID = classified.TraceID
	}
	if record.issue.Endpoint == "" && classified.Endpoint != "" {
		record.issue.Endpoint = classified.Endpoint
	}
	record.issue.TotalCount++
	if observed.Before(record.issue.FirstSeen) {
		record.issue.FirstSeen = observed
	}
	if record.issue.LastSeen.IsZero() || observed.After(record.issue.LastSeen) {
		record.issue.LastSeen = observed
	}
	r.pruneBucketsLocked(record)
	second := observed.Unix()
	if second >= record.issue.LastSeen.Add(-IssueActiveWindow).Unix() {
		bucket := record.buckets[second]
		if bucket == nil {
			bucket = &issueBucket{pods: map[string]struct{}{}}
			record.buckets[second] = bucket
		}
		bucket.count++
		if event.Pod != "" {
			bucket.pods[event.Pod] = struct{}{}
		}
	}
	return true
}

func (r *IssueRadar) Issues(now time.Time, window time.Duration) []Issue {
	if r == nil {
		return nil
	}
	if window <= 0 {
		window = IssueActiveWindow
	}
	if window > IssueActiveWindow {
		window = IssueActiveWindow
	}
	cutoff := now.Add(-window).Unix()
	nowSecond := now.Unix()
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]Issue, 0, len(r.groups))
	for _, record := range r.groups {
		count := 0
		activePods := map[string]struct{}{}
		for second, bucket := range record.buckets {
			if second < cutoff || second > nowSecond {
				continue
			}
			count += bucket.count
			for pod := range bucket.pods {
				activePods[pod] = struct{}{}
			}
		}
		if count == 0 {
			continue
		}
		issue := record.issue
		issue.Count = count
		issue.Pods = issuePods(activePods)
		issue.Increasing = issueIncreasing(record.buckets, now)
		result = append(result, issue)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Severity != result[j].Severity {
			return result[i].Severity == IssueError
		}
		if result[i].Increasing != result[j].Increasing {
			return result[i].Increasing
		}
		if result[i].Count != result[j].Count {
			return result[i].Count > result[j].Count
		}
		return result[i].LastSeen.After(result[j].LastSeen)
	})
	return result
}

func (r *IssueRadar) Stats(now time.Time, window time.Duration) IssueStats {
	issues := r.Issues(now, window)
	stats := IssueStats{Groups: len(issues)}
	for _, issue := range issues {
		stats.Events += issue.Count
		if issue.Severity == IssueError {
			stats.Errors++
		} else {
			stats.Warnings++
		}
		if issue.New {
			stats.New++
		}
	}
	return stats
}

func (r *IssueRadar) Clear() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.groups = map[string]*issueRecord{}
}

func (r *IssueRadar) evictOldestLocked() {
	oldestKey := ""
	var oldest time.Time
	for key, record := range r.groups {
		if oldestKey == "" || record.issue.LastSeen.Before(oldest) {
			oldestKey = key
			oldest = record.issue.LastSeen
		}
	}
	delete(r.groups, oldestKey)
}

func (r *IssueRadar) pruneBucketsLocked(record *issueRecord) {
	cutoff := record.issue.LastSeen.Add(-IssueActiveWindow).Unix()
	for second := range record.buckets {
		if second < cutoff {
			delete(record.buckets, second)
		}
	}
}

func detectIssue(event LogEvent) (detectedIssue, bool) {
	return detectIssueFields(event, ParseLogFields(event))
}

func detectIssueFields(event LogEvent, fields LogFields) (detectedIssue, bool) {
	if event.Closed {
		// A successful kubectl exit can be normal for a completed Job/CronJob.
		// The stream manager handles reconnecting active pods separately.
		if event.Err == nil {
			return detectedIssue{}, false
		}
		summary := strings.TrimSpace(event.Err.Error())
		fullSummary := cleanIssueSummary(summary)
		return detectedIssue{severity: IssueError, kind: "STREAM", summary: truncateIssueSummary(fullSummary), fullSummary: fullSummary, search: issueSearchTerm(fullSummary, "STREAM")}, true
	}
	message := strings.TrimSpace(StripANSI(event.Message))
	if message == "" || IsHeartbeat(message) {
		return detectedIssue{}, false
	}

	level := fields.Level
	summary := message
	var object map[string]any
	if strings.HasPrefix(message, "{") && json.Unmarshal([]byte(message), &object) == nil && object != nil {
		if rendered := firstString(object, "msg", "message", "RenderedMessage", "@m"); rendered != "" {
			summary = rendered
		}
		if exception := firstString(object, "exception", "Exception", "@x", "error", "Error"); exception != "" {
			if firstLine := strings.SplitN(exception, "\n", 2)[0]; !strings.Contains(summary, firstLine) {
				summary += " " + firstLine
			}
		}
		if status := firstString(object, "status", "statusCode", "StatusCode", "status_code", "http.status_code"); status != "" {
			summary += " status " + status
		}
	}
	if level == "" {
		if match := bracketedLevel.FindStringSubmatch(message); len(match) > 1 {
			level = match[1]
		} else if match := issueLeadingLevel.FindStringSubmatch(message); len(match) > 1 {
			level = match[1]
		}
	}
	summary = cleanIssueSummary(summary)
	signal := issueNegation.ReplaceAllString(issueZeroCounter.ReplaceAllString(summary, ""), "")

	severity, kind := IssueSeverity(""), ""
	switch normalizeIssueLevel(level) {
	case "ERR":
		severity, kind = IssueError, "ERROR"
	case "WRN":
		severity, kind = IssueWarning, "WARNING"
	}
	if (fields.StatusCode >= 500 && fields.StatusCode <= 599) || issueHTTP5xxPattern.MatchString(signal) {
		severity, kind = IssueError, "HTTP 5XX"
	} else if issuePanic.MatchString(signal) {
		severity, kind = IssueError, "PANIC"
	} else if issueException.MatchString(signal) {
		severity, kind = IssueError, "EXCEPTION"
	} else if issueTimeout.MatchString(signal) {
		severity, kind = IssueError, "TIMEOUT"
	} else if issueConnection.MatchString(signal) {
		severity, kind = IssueError, "CONNECTION"
	} else if issueResource.MatchString(signal) {
		severity, kind = IssueError, "RESOURCE"
	} else if issueFailure.MatchString(signal) {
		severity, kind = IssueError, "FAILURE"
	} else if issueRetry.MatchString(signal) {
		severity, kind = IssueWarning, "RETRY"
	}
	if severity == "" {
		return detectedIssue{}, false
	}
	search := issueSearchTerm(summary, kind)
	if kind == "HTTP 5XX" && fields.StatusCode >= 500 && !issueHTTP5xxPattern.MatchString(signal) {
		search = fmt.Sprintf("status:%d", fields.StatusCode)
	}
	return detectedIssue{severity: severity, kind: kind, summary: truncateIssueSummary(summary), fullSummary: summary, search: search}, true
}

func cleanIssueSummary(message string) string {
	message = StripTrailingStructuredProperties(message)
	message = issueLogPrefix.ReplaceAllString(strings.TrimSpace(message), "")
	return issueWhitespace.ReplaceAllString(strings.TrimSpace(message), " ")
}

// Truncation, search and fingerprinting consume an already cleaned summary.
func truncateIssueSummary(message string) string {
	runes := []rune(message)
	if len(runes) > 110 {
		return string(runes[:109]) + "…"
	}
	return message
}

func issueSearchTerm(summary, kind string) string {
	switch kind {
	case "HTTP 5XX":
		if match := issueHTTP5xxPattern.FindString(summary); match != "" {
			return match
		}
	case "PANIC":
		if match := issuePanic.FindString(summary); match != "" {
			return match
		}
	case "EXCEPTION":
		if match := issueException.FindString(summary); match != "" {
			return match
		}
	case "TIMEOUT":
		if match := issueTimeout.FindString(summary); match != "" {
			return match
		}
	case "CONNECTION":
		if match := issueConnection.FindString(summary); match != "" {
			return match
		}
	case "RESOURCE":
		if match := issueResource.FindString(summary); match != "" {
			return match
		}
	case "RETRY":
		if match := issueRetry.FindString(summary); match != "" {
			return match
		}
	}
	runes := []rune(summary)
	if len(runes) > 72 {
		runes = runes[:72]
	}
	return strings.TrimSpace(string(runes))
}

func issueFingerprint(summary string) string {
	value := strings.ToLower(summary)
	value = issueGUID.ReplaceAllString(value, "{id}")
	value = issueLongHex.ReplaceAllString(value, "{id}")
	value = issueNumber.ReplaceAllString(value, "#")
	return issueWhitespace.ReplaceAllString(strings.TrimSpace(value), " ")
}

func normalizeIssueLevel(level string) string {
	label, _ := levelStyle(level)
	return label
}

func issuePods(values map[string]struct{}) []string {
	result := make([]string, 0, len(values))
	for pod := range values {
		result = append(result, pod)
	}
	sort.Strings(result)
	return result
}

func issueIncreasing(buckets map[int64]*issueBucket, now time.Time) bool {
	recentStart := now.Add(-30 * time.Second).Unix()
	previousStart := now.Add(-60 * time.Second).Unix()
	nowSecond := now.Unix()
	recent, previous := 0, 0
	for second, bucket := range buckets {
		switch {
		case second >= recentStart && second <= nowSecond:
			recent += bucket.count
		case second >= previousStart && second < recentStart:
			previous += bucket.count
		}
	}
	return recent >= 3 && recent > previous*2
}
