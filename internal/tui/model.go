package tui

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fernandocpaz/tailg/internal/ai"
	"github.com/fernandocpaz/tailg/internal/core"
	"github.com/fernandocpaz/tailg/internal/update"
)

type Config struct {
	InvestigationCluster, InvestigationSource string
	SaveInvestigation func(InvestigationRequest) (string, error)
	InvestigateDeployments func(context.Context, InvestigationRequest) ([]string,error)
	Investigate       func(context.Context, InvestigationRequest) (InvestigationResult, error)
    AppName string // optional branding; defaults to tailg
    ExclusionFile string // opt-in per-window display exclusions
    InitialFilter string // optional provider-supplied starting filter
    TraceMarkers bool
    CleanLogs bool
    TimeFile string
    DefaultLookback time.Duration
    TimeRecords func(context.Context,time.Time,time.Time,bool)(TimeResult,error)
	AI              *ai.Client
	AISettings      ai.Config
	AIProblem       string
	Updates         *update.Client
	ErrorLogs       func(context.Context, string) ([][]core.LogEvent, error)
	LogDetails      func(context.Context, core.LogEvent) ([]core.LogEvent, error)
	ExplainReplicas func(context.Context, string) (core.ReplicaExplanation, error)
	Version         string
	SearchRecords   func(context.Context, string) ([]core.LogRecord, error)
	Trace           func(context.Context, string) ([]core.LogRecord, error)
	Spans func(context.Context, string, time.Time) (SpanResult, error)
	RecordingPath   string
	Title           string
	Namespace       string
	KubeContext     string
	Target          string
	Items           []core.InventoryItem
	Formatter       core.Formatter
	CaptureLogs     func([][]core.LogRecord) error
	HeartbeatWindow time.Duration
	RefreshInterval time.Duration
	BufferLines     int
	FilterFile      string
	Stream          func(context.Context, core.InventoryItem, *core.LogCursor, chan<- core.LogEvent) error
	Inventory       func(context.Context) ([]core.InventoryItem, error)
	Search          func(context.Context, string) ([]string, error)
	MappedResources func(context.Context, string) ([]core.MappedResource, error)
	ResourceDetail  func(context.Context, core.MappedResource) (string, error)
}

type logMsg core.LogEvent
// logBatchMsg reduces terminal redraws during high-volume log bursts.
type logBatchMsg []core.LogEvent
type inventoryMsg struct {
	items []core.InventoryItem
	err   error
}
type searchMsg struct {
	records    []core.LogRecord
	structured bool
	generation int
	query      string
	lines      []string
	err        error
}
type resourceListMsg struct {
	resources []core.MappedResource
	err       error
}
type resourceDetailMsg struct {
	text string
	err  error
}
type sharedFilterTick time.Time

type model struct {
	investigation   investigationView
    exclusions exclusionState
	updates         updateState
	errorLogs       errorLogsState
	replicas        replicaViewState
	ctx             context.Context
	cancel          context.CancelFunc
	config          Config
	inventory       <-chan inventoryMsg
	events          <-chan core.LogEvent
	state           *core.FilterState
	captureErr      error
	heartbeat       *core.HeartbeatAnalyzer
	input           textinput.Model
	items           []core.InventoryItem
	width           int
	height          int
	selected        int
	scroll          int
	followsLive     bool
	generation      int
	notice          string
	detail          string
	detailOffset    int
	detailRecord    *core.LogRecord
	detailLoading   bool
	detailNotice    string
	detailGen       int
	detailSearches  *searchController
	detailLayout    *detailLayout
	securityView    bool
	securityText    string
	aiView          bool
	aiLoading       bool
	aiText          string
	aiGeneration    int
	aiCancel        context.CancelFunc
	aiSetup         *aiSetupWizard
	serviceRepoSetup *serviceRepoWizard
	heartbeatOpen   bool
	resourceOpen    bool
	resourceDetail  string
	resourceOffset  int
	resourceLayout  *detailLayout
	resourceMouseCapture bool
	resources       []core.MappedResource
	resourceIndex   int
	lastSharedText  string
	lastSharedMode  bool
	lastTextRev     sharedRevision
	lastModeRev     sharedRevision
	searches        *searchController
	searching       bool
	searchMatches   int
	searchLines     int
	reconnecting    map[string]struct{} // real kubectl transport failures
	reattaching     map[string]struct{} // clean EOF while pod remains active
	issues          *core.IssueRadar
	analytics       *core.RollingAnalytics
	analyticsOpen   bool
	analyticsWindowMinutes int
	analyticsMetric int
	analyticsGrid bool
	analyticsEndpointExpanded bool
	analyticsEndpointOffset int
	securityRadar    *core.SecurityRadar
	securityRadarOpen bool
	issueOpen       bool
	issueIndex      int
	issueLineOffset int
	freshness       map[string]streamFreshness
	freshnessOpen   bool
	freshnessIndex  int
	traceOpen       bool
	traceID         string
	traceState      *core.FilterState
	traceIndex      int
	traceLoading    bool
	traceGeneration int
	traceSearches   *searchController
	traceNotice     string
	spanState spanViewState
    timeState timeViewState
}

type searchController struct {
	mu     sync.Mutex
	cancel context.CancelFunc
}

func (s *searchController) start(parent context.Context) context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	return ctx
}

func (s *searchController) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

var (
	accentColor     lipgloss.TerminalColor = lipgloss.AdaptiveColor{Light: "#7A4E00", Dark: "#FFD166"}
	positiveColor   lipgloss.TerminalColor = lipgloss.AdaptiveColor{Light: "#176B3A", Dark: "#7EE787"}
	mutedColor      lipgloss.TerminalColor = lipgloss.AdaptiveColor{Light: "#62666D", Dark: "#A8ADB4"}
	infoColor       lipgloss.TerminalColor = lipgloss.AdaptiveColor{Light: "#70757D", Dark: "#8B949E"}
	debugColor      lipgloss.TerminalColor = lipgloss.AdaptiveColor{Light: "#858A91", Dark: "#6E7681"}
	selectionBG     lipgloss.TerminalColor = lipgloss.AdaptiveColor{Light: "#FFF4D6", Dark: "#302A1F"}
	selectionFG     lipgloss.TerminalColor = lipgloss.AdaptiveColor{Light: "#2A241A", Dark: "#FFF7E6"}
	modeBackground  lipgloss.TerminalColor = lipgloss.AdaptiveColor{Light: "#7A4E00", Dark: "#FFD166"}
	modeForeground  lipgloss.TerminalColor = lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#1B1B1B"}
	matchBackground lipgloss.TerminalColor = lipgloss.AdaptiveColor{Light: "#FFE8A3", Dark: "#FFE66D"}
	matchForeground lipgloss.TerminalColor = lipgloss.AdaptiveColor{Light: "#1B1B1B", Dark: "#1B1B1B"}
)

var (
	headerStyle      = lipgloss.NewStyle().Bold(true).Foreground(accentColor)
	selectedStyle    = lipgloss.NewStyle().Foreground(selectionFG).Background(selectionBG)
	matchStyle       = lipgloss.NewStyle().Bold(true).Foreground(matchForeground).Background(matchBackground)
	filterLabelStyle = lipgloss.NewStyle().Bold(true).Foreground(positiveColor)
	modeStyle        = lipgloss.NewStyle().Bold(true).Foreground(modeForeground).Background(modeBackground).Padding(0, 1)
	okStyle          = lipgloss.NewStyle().Bold(true).Foreground(positiveColor)
	warnStyle        = lipgloss.NewStyle().Bold(true).Foreground(accentColor)
	infoStyle        = lipgloss.NewStyle().Foreground(infoColor)
	debugStyle       = lipgloss.NewStyle().Foreground(debugColor)
	// Use a soft coral rather than a terminal theme's bright-red slot.
	alertStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.CompleteColor{
		TrueColor: "#FF6B6B", ANSI256: "203", ANSI: "1",
	})
	errorLineStyle   = lipgloss.NewStyle().Foreground(lipgloss.CompleteColor{TrueColor: "#FF7B72", ANSI256: "203", ANSI: "1"})
	warningLineStyle = lipgloss.NewStyle().Foreground(accentColor)
	infoLineStyle    = lipgloss.NewStyle().Foreground(infoColor)
	debugLineStyle   = lipgloss.NewStyle().Foreground(debugColor)
	dimStyle         = lipgloss.NewStyle().Foreground(mutedColor)
	keyStyle         = lipgloss.NewStyle().Bold(true)
)

var (
	bracketTimeLevelPattern = regexp.MustCompile(`^\[(\d{2}:\d{2}:\d{2}(?:\.\d+)?)\s+([[:alpha:]]+)\]\s*`)
	plainTimeLevelPattern   = regexp.MustCompile(`^(\d{2}:\d{2}:\d{2}(?:\.\d+)?)\s+\[([[:alpha:]]+)\]\s*`)
	levelBracketTimePattern = regexp.MustCompile(`(?i)^(ERR|ERROR|FTL|FATAL|CRIT|CRITICAL|WRN|WARN|WARNING|INF|INFO|INFORMATION|DBG|DEBUG|VRB|VERBOSE|TRACE|TRC)\s+\[(\d{2}:\d{2}:\d{2}(?:\.\d+)?)\]\s*`)
	leadingBracketPattern   = regexp.MustCompile(`^\[([^\]]+)\]\s*`)
)

func Run(parent context.Context, config Config) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	events := make(chan core.LogEvent, 1024)
	items := append([]core.InventoryItem(nil), config.Items...)
	inventory := make(chan inventoryMsg, 1)
	go manageStreams(ctx, config, events, inventory)

	input := textinput.New()
	input.Prompt = ""
	input.Focus()
	bufferLines := config.BufferLines
	if bufferLines <= 0 {
		bufferLines = core.DefaultBufferLines
	}
	state := core.NewFilterState(bufferLines)
    state.SetHideRoutineNoise(config.CleanLogs)
    exclusions:=newExclusionState(config.ExclusionFile)
    state.SetExclusions(exclusions.patterns)
	shared := readShared(config.FilterFile)
	if shared.textValid && shared.text != "" {
        input.SetValue(shared.text)
        state.SetFilter(shared.text)
    } else if strings.TrimSpace(config.InitialFilter)!="" {
        input.SetValue(config.InitialFilter)
        state.SetFilter(config.InitialFilter)
    }
	state.SetMatchesOnly(shared.modeValid && shared.mode)
	m := model{
		updates: updateState{client: config.Updates},
        exclusions:exclusions,
		ctx:     ctx, cancel: cancel, config: config, events: events, inventory: inventory, state: state,
		heartbeat: &core.HeartbeatAnalyzer{}, input: input, items: items,
		selected: -1, followsLive: true,
        notice:exclusions.notice,
		lastSharedText: shared.text, lastSharedMode: shared.mode,
		lastTextRev: shared.textRevision, lastModeRev: shared.modeRevision,
		searches:  &searchController{},
		searching: strings.TrimSpace(input.Value()) != "" && (config.Search != nil || config.SearchRecords != nil),
		issues:    core.NewIssueRadar(200),
		analytics: core.NewRollingAnalytics(),
		securityRadar: core.NewSecurityRadar(),
	}
	if config.TimeRecords!=nil{
        m.timeState.live=state
        m.timeState.selection=TimeRange{Lookback:defaultLookback(config.DefaultLookback)}
        from,_:=m.timeState.selection.Bounds(time.Now())
        state.SetTimeWindow(from,time.Time{},false)
        if selection,revision,ok:=readTimeRange(config.TimeFile);ok{
            m.timeState.revision=revision
            m.timeState.initial=m.applyTimeRange(selection,false)
        }
    }
	// Recording sessions capture clicks for the path link. Shift-drag retains
	// native terminal selection; other sessions keep mouse reporting opt-in.
	program := tea.NewProgram(m, tea.WithAltScreen())
	final, err := program.Run()
	if result, ok := final.(model); ok {
		if result.captureErr != nil {
			return result.captureErr
		}
		if result.updates.restart {
			return ErrRestart
		}
		if result.updates.quit {
			return ErrUpdateQuit
		}
	}
	return err
}

func (m model) Init() tea.Cmd {
	commands := []tea.Cmd{waitForLogBatch(m.events), waitForInventory(m.inventory), sharedTick(), m.updates.check(m.ctx),m.timeState.initial}
	if strings.TrimSpace(m.config.Title) != "" {
		commands = append(commands, tea.SetWindowTitle(m.config.Title))
	}
	if m.hasSearch() && strings.TrimSpace(m.input.Value()) != "" {
		commands = append(commands, m.searchCommand(m.generation, m.input.Value()))
	}
	return tea.Batch(commands...)
}

func (m model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	updated, cmd := m.update(message)
	if next, ok := updated.(model); ok && m.wantsMouse() != next.wantsMouse() {
		return next, tea.Sequence(cmd, next.defaultMouseCommand())
	}
	return updated, cmd
}

func (m model) update(message tea.Msg) (tea.Model, tea.Cmd) {
    if m.exclusions.open {
        if key,ok:=message.(tea.KeyMsg);ok{return m.updateExclusions(key)}
    }
	if msg,ok:=message.(serviceCloneMsg);ok {
		return m.updateServiceClone(msg)
	}
	if msg,ok:=message.(tea.KeyMsg);ok && m.serviceRepoSetup!=nil {
		return m.updateServiceRepoWizardKey(msg)
	}
	if msg,ok:=message.(aiSetupTestMsg);ok {
		return m.updateAIWizardTest(msg)
	}
	if msg,ok:=message.(tea.KeyMsg);ok && m.aiSetup!=nil {
		return m.updateAIWizardKey(msg)
	}
	if m.updates.receive(message) {
		if m.updates.restart {
			return m, tea.Quit
		}
		return m, nil
	}
	if msg, ok := message.(tea.KeyMsg); ok && m.showUpdate() {
		if msg.String() == "ctrl+c" {
			m.updates.quit = true
			return m, tea.Quit
		}
		if m.width < 40 || m.height < 12 {
			if !m.updates.busy && (msg.String() == "esc" || msg.String() == "q") {
				m.updates.pending = false
				m.updates.client.Dismiss()
			}
			return m, nil
		}
		return m, m.updates.key(m.ctx, msg)
	}
	switch msg := message.(type) {
    case timeRangeMsg:
        return m.receiveTimeRange(msg),nil
	case errorLogsMsg:
		return m.updateErrorLogs(msg)
	case logDetailMsg:
		return m.updateLogDetail(msg)
	case aiExplanationMsg:
		return m.updateAIExplanation(msg)
	case replicaMsg:
		return m.updateReplicaResult(msg)
	case tea.WindowSizeMsg:
		// Preserve the end of a long mapped document when a resize causes
		// its lines to wrap differently. Otherwise retain the scroll position.
		resourceWasAtEnd := false
		if m.resourceOpen && m.resourceDetail != "" {
			oldLimit := max(0, len(m.mappedResourceLines())-m.mappedResourceHeight())
			resourceWasAtEnd = oldLimit > 0 && m.resourceOffset >= oldLimit
		}
		m.width, m.height = msg.Width, msg.Height
		if m.resourceOpen && m.resourceDetail != "" {
			newLimit := max(0, len(m.mappedResourceLines())-m.mappedResourceHeight())
			if resourceWasAtEnd {
				m.resourceOffset = newLimit
			} else {
				m.resourceOffset = min(max(0,m.resourceOffset),newLimit)
			}
		}
		inputWidth := msg.Width - 52
		if msg.Width < 80 {
			inputWidth = msg.Width - 30
		}
		m.input.Width = max(10, min(48, inputWidth))
		return m, nil
	case logMsg:
		// Keep the single-event message for older callers/tests.
		return m.Update(logBatchMsg{core.LogEvent(msg)})
	case logBatchMsg:
		if err := m.processLogBatch([]core.LogEvent(msg)); err != nil {
			m.captureErr = err
			return m, tea.Quit
		}
		return m, waitForLogBatch(m.events)
	case inventoryMsg:
		if msg.err != nil {
			m.notice = msg.err.Error()
		} else {
			m.items = msg.items
			m.pruneReconnects(msg.items)
			m.pruneFreshness(msg.items)
		}
		return m, waitForInventory(m.inventory)
	case searchMsg:
		if msg.generation != m.generation || strings.TrimSpace(msg.query) != strings.TrimSpace(m.input.Value()) {
			return m, nil
		}
		if msg.err != nil {
			m.searching = false
			m.searchMatches = 0
			m.searchLines = 0
			m.notice = "Full history search failed: " + msg.err.Error()
			return m, nil
		}
		accepted := false
		if msg.structured {
			accepted = m.state.SetSearchRecords(msg.query, msg.records)
		} else {
			accepted = m.state.SetSearchResults(msg.query, msg.lines)
		}
		if accepted {
			m.searching = false
			m.followsLive = false
			m.selected = m.state.MatchIndex()
			m.scrollToSelection()
			m.searchMatches = m.state.MatchCount()
			m.searchLines = m.state.VisibleCount()
			m.notice = ""
		}
		return m, nil
	case investigationBookmarkMsg:
        return m.receiveInvestigationBookmark(msg), nil
	case investigationMsg:
		return m.receiveInvestigation(msg), nil
	case investigationDeploymentsMsg:
		return m.receiveInvestigationDeployments(msg), nil
	case investigationTraceMsg:
		return m.receiveInvestigationTrace(msg), nil
	case traceMsg:
		return m.updateTraceResult(msg)
	case sqlHistoryMsg:
		return m.receiveSQLHistory(msg), nil
	case spanResultMsg:
		return m.receiveSpans(msg), nil
	case resourceListMsg:
		if msg.err != nil {
			m.notice = msg.err.Error()
			m.resourceOpen = false
		} else {
			m.resources = msg.resources
			m.resourceIndex = 0
			if len(msg.resources) == 0 {
				m.notice = "No mapped ConfigMaps or Secrets found"
			}
		}
		return m, nil
	case resourceDetailMsg:
		if msg.err != nil {
			m.notice = msg.err.Error()
		} else {
			// A newly loaded resource starts in native selection mode even
			// if the previous resource had opted into mouse navigation.
			wasCaptured := m.resourceMouseCapture
			m.resourceMouseCapture = false
			m.resourceDetail = msg.text
			m.resourceOffset = 0
			m.resourceLayout = &detailLayout{}
			if wasCaptured {
				return m, m.defaultMouseCommand()
			}
		}
		return m, nil
	case sharedFilterTick:
		shared := readShared(m.config.FilterFile)
		var commands []tea.Cmd
        if command:=m.syncTimeRange(time.Time(msg));command!=nil{commands=append(commands,command)}
		if shared.textValid && shared.textRevision.newerThan(m.lastTextRev) {
			m.lastTextRev = shared.textRevision
			if shared.text != m.lastSharedText {
				m.lastSharedText = shared.text
				m.input.SetValue(shared.text)
				m.state.SetFilter(shared.text)
				m.generation++
				m.cancelSearch()
				m.searching = strings.TrimSpace(shared.text) != "" && m.hasSearch()
				m.searchMatches = 0
				m.searchLines = 0
				m.selected = m.state.VisibleCount() - 1
				m.followsLive = true
				m.scroll = 0
				if strings.TrimSpace(shared.text) != "" {
					commands = append(commands, m.searchCommand(m.generation, shared.text))
				}
			}
		}
		if shared.modeValid && shared.modeRevision.newerThan(m.lastModeRev) {
			m.lastModeRev = shared.modeRevision
			if shared.mode != m.lastSharedMode {
				m.lastSharedMode = shared.mode
				m.state.SetMatchesOnly(shared.mode)
				if strings.TrimSpace(m.input.Value()) != "" {
					m.followsLive = false
					m.selected = m.state.MatchIndex()
					m.scrollToSelection()
				}
			}
		}
		if cmd := m.ensureReplicaLookup(time.Now()); cmd != nil {
			commands = append(commands, cmd)
		}
		commands = append(commands, sharedTick())
		return m, tea.Batch(commands...)
	case recordingPathCopiedMsg:
		m.notice = string(msg)
		return m, nil
	case tea.MouseMsg:
		if m.investigation.open { return m, nil }
		if m.recordingLinkHit(msg) {
			return m, m.copyRecordingPath()
		}
        if m.exclusionTimeline(){m.selectExclusionText(msg);return m,nil}
		if m.resourceMouseCapture && m.resourceOpen && m.resourceDetail != "" && m.aiSetup == nil && !m.showUpdate() {
			m.scrollMappedResourceMouse(msg)
		}
		return m, nil
	case tea.KeyMsg:
		// Some terminals emit unmarked runs of pasted characters. Mark these
		// as text so a literal such as "enter" cannot match a key binding.
		if msg.Type == tea.KeyRunes && !msg.Alt && len(msg.Runes) > 1 {
			msg.Paste = true
		}
		key := msg.String()
        if m.investigation.open && key!="ctrl+c" && key!="ctrl+q" {
           if msg.Paste { return m, nil }; return m.investigationKey(key)
        }
        if key=="alt+i" && !msg.Paste && m.config.Investigate!=nil && !m.timeState.dialog.open &&
           !m.exclusions.open && !m.showUpdate() && m.aiSetup==nil && m.serviceRepoSetup==nil &&
           !m.aiView && !m.securityView && !m.errorLogs.open && !m.replicas.open && !m.freshnessOpen &&
           !m.heartbeatOpen && !m.securityRadarOpen && !m.analyticsOpen && !m.resourceOpen {
           return m.openInvestigation()
        }
        if m.exclusionTimeline()&&(key=="alt+e"||((key=="E"||key=="e")&&selectedExclusion(m.exclusions.selection)!="")){return m.openExclusions()}
        if m.exclusions.selection!=nil{m.exclusions.selection=nil}
		if key == "ctrl+y" && m.recordingVisible() {
			return m, m.copyRecordingPath()
		}
		if key == "ctrl+c" || key == "ctrl+q" {
			m.cancel()
			return m, tea.Quit
		}
        if m.timeState.dialog.open{return m.updateTimeDialog(msg)}
		if key == "esc" {
			if m.resourceOpen && m.resourceDetail != "" {
				return m.updateResourceKey("esc")
			}
			if m.replicas.open {
				m.replicas.open = false
				return m, nil
			}
			if m.detail != "" {
				if m.securityView {
					m.closeSecurityAssessment()
				} else if m.aiView {
					m.closeAIView()
				} else {
					m.closeDetail()
				}
			} else if m.errorLogs.open {
				m.closeErrorLogs()
			} else if m.traceOpen {
                if m.spanState.detail {m.spanState.detail=false;return m,nil}
				m.closeTrace()
			} else if m.securityRadarOpen {
				m.securityRadarOpen = false
			} else if m.analyticsOpen {
				m.analyticsOpen = false
			} else if m.issueOpen {
				m.issueOpen = false
			} else if m.freshnessOpen {
				m.freshnessOpen = false
			} else if m.heartbeatOpen {
				m.heartbeatOpen = false
			} else if m.resourceDetail != "" {
				m.closeResourceDetail()
			} else if m.resourceOpen {
				m.resourceOpen = false
			}
			return m, nil
		}
		if m.errorLogs.open {
			return m.updateErrorLogsKey(key)
		}
		if m.replicas.open {
			return m.updateReplicaKey(key)
		}
		if m.traceOpen {
			return m.updateTraceKey(key)
		}
		if m.freshnessOpen {
			return m.updateFreshnessKey(key)
		}
		if m.heartbeatOpen {
			if key == "f5" {
				m.heartbeatOpen = false
			}
			return m, nil
		}
		if m.issueOpen {
			return m.updateIssueKey(key)
		}
		if m.securityRadarOpen {
			if key == "f10" {
				m.securityRadarOpen = false
			}
			return m, nil
		}
		if m.analyticsOpen {
			return m.updateAnalyticsKey(key)
		}
		if m.resourceOpen {
			return m.updateResourceKey(key)
		}
		if m.detail != "" {
			return m.updateLogDetailKey(key)
		}
		switch key {
        case "f12":
            if m.config.TimeRecords!=nil{m.openTimeDialog()}
            return m,nil
        case "alt+left","alt+right":
            if m.config.TimeRecords!=nil{direction:=-1;if key=="alt+right"{direction=1};cmd:=m.applyTimeRange(m.timeState.selection.Shift(time.Now(),direction),true);return m,cmd}
            return m,nil
		case "alt+s":
			record, ok := m.state.SelectedRecord(m.selected)
			if !ok {
				m.notice = "No selected log entry to evaluate"
				return m, nil
			}
			cmd := m.openRecordDetail(record)
			m.showSecurityAssessment()
			return m, cmd
		case "f1":
			if strings.TrimSpace(m.input.Value()) == "" {
				m.notice = "Type a filter before using F1 matches-only mode"
				return m, nil
			}
			mode := m.state.ToggleMatchesOnly()
			revision, err := writeSharedMode(m.config.FilterFile, mode, m.lastModeRev)
			if err != nil {
				m.notice = "Filter mode sync failed: " + err.Error()
			} else {
				m.lastSharedMode = mode
				m.lastModeRev = revision
				m.notice = ""
			}
			m.followsLive = false
			m.selected = m.state.MatchIndex()
			m.scrollToSelection()
			return m, nil
		case "f2":
			m.resourceOpen = true
			m.resourceDetail = ""
			m.resources = nil
			m.resourceIndex = 0
			pod := ""
			if len(m.items) > 0 {
				pod = m.items[0].Pod
			}
			if pod == "" || m.config.MappedResources == nil {
				m.notice = "No pod resources are available"
				m.resourceOpen = false
				return m, nil
			}
			return m, m.loadResources(pod)
		case "f3":
			cmd := m.openErrorLogs("")
			return m, cmd
		case "f8":
			m.issueOpen = true
			m.issueIndex = 0
			m.issueLineOffset = 0
			m.notice = ""
			return m, nil
		case "f9":
			m.analyticsOpen = true
			m.analyticsWindowMinutes=15
			m.analyticsGrid=true
			m.analyticsMetric=0
			m.analyticsEndpointExpanded=false
			m.analyticsEndpointOffset=0
			return m, nil
		case "f11":
            if m.config.CleanLogs {
                m.state.SetHideRoutineNoise(!m.state.HideRoutineNoise())
                m.selected=-1
                m.scroll=0
                m.followsLive=true
            }
            return m,nil
		case "f10":
			m.securityRadarOpen = true
			return m, nil
		case "f7":
			cmd := m.openReplicaExplanation()
			return m, cmd
		case "f6":
			return m, m.openSelectedTrace()
		case "f4":
			m.freshnessOpen = true
			m.freshnessIndex = 0
			return m, nil
		case "f5":
			m.heartbeatOpen = true
			return m, nil
		case "up":
			m.moveSelection(-1)
			return m, nil
		case "down":
			m.moveSelection(1)
			return m, nil
		case "pgup":
			m.moveSelection(-m.logHeight())
			return m, nil
		case "pgdown":
			m.moveSelection(m.logHeight())
			return m, nil
		case "home":
			m.selected = 0
			m.followsLive = false
			m.scrollToSelection()
			return m, nil
		case "end":
			// Leave historical results and reject any search still in flight.
			m.generation++
			m.cancelSearch()
			m.searching = false
			m.searchMatches = 0
			m.searchLines = 0
			m.state.SetFilter(m.input.Value())
			m.selected = m.state.VisibleCount() - 1
			m.followsLive = true
			m.scroll = 0
			return m, nil
		case "enter":
			selected := m.state.Selected(m.selected)
			if selected == "" {
				m.notice = "No selected log line"
			} else {
				if record, ok := m.state.SelectedRecord(m.selected); ok {
					cmd := m.openRecordDetail(record)
					return m, cmd
				}
				m.openDetail(selected)
			}
			return m, nil
		}
		return m.updateFilter(msg)
	}
	// Ctrl+V delivers clipboard contents asynchronously to the input.
	if !m.timeState.dialog.open && !m.exclusions.open && !m.showUpdate() &&
		m.aiSetup == nil && m.serviceRepoSetup == nil && !m.errorLogs.open &&
		!m.replicas.open && !m.traceOpen && !m.freshnessOpen && !m.heartbeatOpen &&
		!m.issueOpen && !m.securityRadarOpen && !m.analyticsOpen && !m.resourceOpen && m.detail == "" {
		return m.updateFilter(message)
	}
	return m, nil
}

func (m model) updateFilter(message tea.Msg) (tea.Model, tea.Cmd) {
	before := m.input.Value()
	var command tea.Cmd
	m.input, command = m.input.Update(message)
	after := m.input.Value()
	if before != after {
		m.state.SetFilter(after)
		m.generation++
		m.cancelSearch()
		m.searching = strings.TrimSpace(after) != "" && m.hasSearch()
		m.searchMatches = 0
		m.searchLines = 0
		m.selected = m.state.VisibleCount() - 1
		m.followsLive = true
		m.scroll = 0
		revision, err := writeSharedText(m.config.FilterFile, after, m.lastTextRev)
		if err != nil {
			m.notice = "Filter sync failed: " + err.Error()
		} else {
			m.lastSharedText = after
			m.lastTextRev = revision
		}
		if strings.TrimSpace(after) != "" {
			return m, tea.Batch(command, m.searchCommand(m.generation, after))
		}
	}
	return m, command
}

func (m model) View() string {
    if m.exclusions.open&&m.width>0&&m.height>0{
        background:=m; background.exclusions.open=false
        return overlayModal(background.View(),m.exclusionDialog(),m.width,m.height)
    }
	if m.serviceRepoSetup!=nil && m.width>0 && m.height>0 {
		return m.renderServiceRepoWizard()
	}
	if m.aiSetup!=nil && m.width>0 && m.height>0{
		return m.renderAIWizard()
	}
	if m.showUpdate() && m.width > 0 && m.height > 0 {
		background := m
		background.updates.pending = false
		return overlayModal(background.View(), m.updates.view(m.width, m.height), m.width, m.height)
	}
	if m.width <= 0 || m.height <= 0 {
		return "starting tailg..."
	}
	if m.investigation.open { return m.renderInvestigation() }
	if m.timeState.dialog.open{return m.renderTimeDialog()}
	if m.errorLogs.open {
		return m.renderErrorLogs()
	}
	if m.replicas.open {
		return m.renderReplicaExplanation()
	}
	if m.traceOpen && m.detail == "" {
		return m.renderTrace()
	}
	if m.freshnessOpen {
		return m.renderFreshness(time.Now())
	}
	if m.heartbeatOpen {
		return m.panel("Heartbeat health", core.HeartbeatReport(m.heartbeat.Intervals(m.config.HeartbeatWindow, time.Now())), "F5/Esc closes")
	}
	if m.issueOpen {
		return m.renderIssueRadar()
	}
	if m.analyticsOpen {
		return m.renderAnalytics()
	}
	if m.securityRadarOpen {
		return m.renderSecurityRadar()
	}
	if m.resourceOpen {
		if m.resourceDetail != "" {
			return m.renderResourceDetail()
		}
		var lines []string
		for index, resource := range m.resources {
			prefix := "  "
			if index == m.resourceIndex {
				prefix = "> "
			}
			lines = append(lines, fmt.Sprintf("%s%s %s | %s", prefix, resource.Kind, resource.Name, strings.Join(resource.Sources, ", ")))
		}
		if len(lines) == 0 {
			lines = []string{"Loading mapped resources..."}
		}
		return m.panel("Mapped pod resources", strings.Join(lines, "\n"), "Up/Down select | Enter opens | F2/Esc closes")
	}
	if m.detail != "" {
		return m.renderDetail()
	}
	height := m.logHeight()
	highlight := m.state.Highlight()
	visible := m.state.RenderRecords(func(records core.LogRecordView) []string {
		return renderLogTimelineRows(records, highlight, m.selected, height, m.width, m.config.Formatter.ShowPod, m.config.Formatter.Color, m.followsLive, time.Now(), m.config.TraceMarkers)
	})
	for len(visible) < height {
		visible = append(visible, "")
	}
    prefix:=strings.Join([]string{m.renderHeader(),m.renderRecordingSource()+m.renderTimeBar(),renderRule(m.width,m.config.Formatter.Color)},"\n")
    visible=m.exclusionRows(visible,strings.Count(prefix,"\n")+1)
    return strings.Join([]string{prefix,strings.Join(visible,"\n"),renderRule(m.width,m.config.Formatter.Color),m.renderFilterBar(),m.renderFooter()},"\n")
}

func (m model) panel(title, body, footer string) string {
	height := max(1, m.height-3)
	lines := strings.Split(body, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	header := renderWithColor(headerStyle, m.brandName(), m.config.Formatter.Color) + "  " + title
	return strings.Join([]string{truncate(header, m.width), renderRule(m.width, m.config.Formatter.Color), strings.Join(lines, "\n"), truncate(renderWithColor(dimStyle, footer, m.config.Formatter.Color), m.width)}, "\n")
}

func (m *model) openDetail(value string) {
	m.closeDetail()
	m.detail = value
	m.detailOffset = 0
	m.detailLayout = &detailLayout{}
}

func (m *model) closeDetail() {
	if m.serviceRepoSetup!=nil{m.serviceRepoSetup.stop();m.serviceRepoSetup=nil}
	if m.aiSetup!=nil{m.aiSetup.stop();m.aiSetup=nil}
	m.cancelAI()
	m.aiView, m.aiLoading, m.aiText = false, false, ""
	m.securityView, m.securityText = false, ""
	if m.detailSearches != nil {
		m.detailSearches.stop()
	}
	m.detailGen++
	m.detail = ""
	m.detailOffset = 0
	m.detailRecord = nil
	m.detailLoading = false
	m.detailNotice = ""
	m.detailLayout = nil
}

func (m model) detailLines() []string {
	if m.detail == "" {
		return nil
	}
	return m.wrappedDetailLines()
}

func (m model) detailHeight() int {
	return max(1, m.height-3)
}

func (m *model) updateDetailScroll(key string) bool {
	lines := m.detailLines()
	height := m.detailHeight()
	limit := max(0, len(lines)-height)
	m.detailOffset = min(max(0, m.detailOffset), limit)
	step := max(1, height-1)
	switch key {
	case "up", "k":
		m.detailOffset--
	case "down", "j":
		m.detailOffset++
	case "pgup":
		m.detailOffset -= step
	case "pgdown":
		m.detailOffset += step
	case "home":
		m.detailOffset = 0
	case "end":
		m.detailOffset = limit
	default:
		return false
	}
	m.detailOffset = min(max(0, m.detailOffset), limit)
	return true
}

func (m model) renderDetail() string {
	height := m.detailHeight()
	allLines := m.detailLines()
	limit := max(0, len(allLines)-height)
	start := min(max(0, m.detailOffset), limit)
	end := min(len(allLines), start+height)
	lines := append([]string(nil), allLines[start:end]...)
	for len(lines) < height {
		lines = append(lines, "")
	}

	position := "0/0"
	if len(allLines) > 0 {
		position = fmt.Sprintf("%d-%d/%d", start+1, end, len(allLines))
	}
	footer := position + " | Up/Down PgUp/PgDn Home/End | Enter copy | R reload | F6 trace | A AI | P repos | S security | O setup | Esc close"
	if m.config.Investigate != nil { footer = "Alt+I investigate | " + footer }
	header := renderWithColor(headerStyle, m.brandName(), m.config.Formatter.Color) + "  Full log entry"
	if m.securityView {
		footer = position + " | Up/Down PgUp/PgDn Home/End | Enter copy report | S/Esc back to log"
		header = renderWithColor(headerStyle, m.brandName(), m.config.Formatter.Color) + "  Security assessment"
	} else if m.aiView {
		footer = position + " | Up/Down PgUp/PgDn Home/End | A/Esc back to log"
		header = renderWithColor(headerStyle, m.brandName(), m.config.Formatter.Color) + "  AI error explanation"
	}
	if m.detailLoading {
		header += " | " + loadingLabel("Loading...")
	} else if m.detailNotice != "" {
		header += " | BUFFERED ONLY"
	}
	return strings.Join([]string{
		truncate(header, m.width),
		renderRule(m.width, m.config.Formatter.Color),
		strings.Join(lines, "\n"),
		truncate(renderWithColor(dimStyle, footer, m.config.Formatter.Color), m.width),
	}, "\n")
}
func (m model) logHeight() int {
	extra:=0;if m.config.TimeRecords!=nil{extra=1}
    return max(1, m.height-6-len(strings.Split(m.renderRecordingSource(), "\n"))-extra)
}

func(m model) brandName()string {
    if m.config.AppName!="" {return m.config.AppName}
    return "tailg"
}
func (m model) renderHeader() string {
	services := strings.Join(core.ServiceNames(m.items), ",")
	if services == "" {
		services = "logs"
	}
	namespace := m.config.Namespace
	if namespace == "" {
		namespace = "default"
	}
	podCount := len(core.UniquePods(m.items))
	podLabel := fmt.Sprintf("%d pods", podCount)
	if podCount == 1 {
		podLabel = "1 pod"
	}
	headerParts := []string{renderWithColor(headerStyle, m.brandName(), m.config.Formatter.Color)}
    if m.config.ExclusionFile!=""{headerParts=append(headerParts,m.exclusionPill())}
	if m.config.KubeContext != "" {
		// Keep context near the front so it remains visible when split panes are narrow.
		label:="context"
        if m.config.AppName!="" && m.config.AppName!="tailg"{label="source"}
        headerParts = append(headerParts, renderWithColor(dimStyle,label+" "+m.config.KubeContext,m.config.Formatter.Color))
	}
	headerParts = append(headerParts,
		truncate(services, 32),
		renderWithColor(dimStyle, namespace, m.config.Formatter.Color),
		renderWithColor(dimStyle, podLabel, m.config.Formatter.Color),
	)
	left := strings.Join(headerParts, "  ")

	state := "● LIVE"
	stateStyle := okStyle
	if m.allStreamsCompleted() {
		state = "✓ COMPLETED"
	} else if m.isReconnecting() {
		state = "↻ RECONNECTING"
		stateStyle = warnStyle
	} else if m.isReattaching() {
		state = "↻ REATTACHING LOGS"
		stateStyle = dimStyle
	} else if !m.followsLive {
		state = fmt.Sprintf("Ⅱ PAUSED -%d", m.scroll)
		stateStyle = warnStyle
	}
	if m.followsLive && !m.isReconnecting() && !m.isReattaching() && m.waitingStreams() > 0 {
		state = fmt.Sprintf("WAITING %d", m.waitingStreams())
		stateStyle = warnStyle
	}
	if m.width >= 80 {
		state += m.freshnessSummary(time.Now())
	}
	right := renderWithColor(stateStyle, state, m.config.Formatter.Color)
	stats := m.issueStats()
	if stats.Groups > 0 {
		issueStyle := warnStyle
		if stats.Errors > 0 {
			issueStyle = alertStyle
		}
		badge := fmt.Sprintf("⚠ %d ISSUES", stats.Groups)
		if stats.Groups == 1 {
			badge = "⚠ 1 ISSUE"
		}
		right = renderWithColor(issueStyle, badge, m.config.Formatter.Color) + "  " + right
	}
	return joinSides(left, right, m.width)
}

func (m model) renderFilterBar() string {
	mode := "CONTEXT"
	if m.state.MatchesOnly() {
		mode = "MATCHES ONLY"
	}
	modeLabel := "[" + mode + "]"
	if m.config.Formatter.Color {
		modeLabel = modeStyle.Render(mode)
	}
	left := renderWithColor(filterLabelStyle, "FILTER", m.config.Formatter.Color) + "  " + m.input.View() + "  " + modeLabel
    if m.config.CleanLogs {label:="RAW";if m.state.HideRoutineNoise(){label="CLEAN";if strings.TrimSpace(m.input.Value())!=""{label="SEARCH"}};left+="  "+label+" F11"}
	right := ""
	if m.width >= 80 {
		right = m.searchStatus()
	}
	return joinSides(left, renderWithColor(dimStyle, right, m.config.Formatter.Color), m.width)
}

func (m model) searchStatus() string {
	if err := m.state.FilterError(); err != nil {
		return "Invalid filter: " + err.Error()
	}
	if strings.TrimSpace(m.input.Value()) == "" {
		return ""
	}
	if m.timeState.active{return fmt.Sprintf("%d matches • %d lines",m.state.MatchCount(),m.state.VisibleCount())}
	if m.searching {
		return loadingLabel("searching history...")
	}
	return fmt.Sprintf("%d matches • %d lines", m.searchMatches, m.searchLines)
}

func (m model) renderFooter() string {
	if err := m.state.FilterError(); err != nil {
		return truncate(renderWithColor(warnStyle, "Invalid filter: "+err.Error(), m.config.Formatter.Color), m.width)
	}
	if m.notice != "" {
		return truncate(renderWithColor(alertStyle, m.notice, m.config.Formatter.Color), m.width)
	}
	if m.width < 80 && m.searchStatus() != "" {
		return truncate(renderWithColor(dimStyle, m.searchStatus(), m.config.Formatter.Color), m.width)
	}
	shortcuts := []string{}
	if m.config.Investigate!=nil{shortcuts=append(shortcuts,renderKey("Alt+I","investigate",m.config.Formatter.Color))}
    if m.config.ExclusionFile!=""{shortcuts=append(shortcuts,renderKey("Alt+E","exclusions",m.config.Formatter.Color))}
    if m.config.TimeRecords!=nil{shortcuts=append(shortcuts,renderKey("F12","time (all windows)",m.config.Formatter.Color))}
    if m.config.TraceMarkers{shortcuts=append(shortcuts,renderKey("F6","[T] trace [TS] span [S] span-only",m.config.Formatter.Color))}
    if m.config.CleanLogs{shortcuts=append(shortcuts,renderKey("F11","clean/raw",m.config.Formatter.Color))}
    shortcuts=append(shortcuts,[]string{
		renderKey("F1", "mode", m.config.Formatter.Color),
		renderKey("F2", "resources", m.config.Formatter.Color),
		renderKey("F3", "errors", m.config.Formatter.Color),
		m.renderIssueKey(),
		renderKey("F9", "analytics", m.config.Formatter.Color),
		renderKey("F10", "security radar", m.config.Formatter.Color),
		renderKey("F4", "streams", m.config.Formatter.Color),
		m.renderHeartbeatKey(),
		renderKey("F6", "trace", m.config.Formatter.Color),
		renderKey("F7", "replicas", m.config.Formatter.Color),
		renderKey("Enter", "inspect", m.config.Formatter.Color),
		renderKey("Alt+S", "security", m.config.Formatter.Color),
		renderKey("Ctrl+Q", "quit", m.config.Formatter.Color),
	}...)
	return truncate(strings.Join(shortcuts, "  "), m.width)
}

func (m model) renderIssueKey() string {
	stats := m.issueStats()
	key := "F8"
	if m.config.Formatter.Color && stats.Groups > 0 {
		style := warnStyle
		if stats.Errors > 0 {
			style = alertStyle
		}
		key = style.Render(key)
	}
	label := "issues"
	if stats.Groups > 0 {
		label += fmt.Sprintf(" [%d]", stats.Groups)
	}
	return key + " " + renderWithColor(dimStyle, label, m.config.Formatter.Color)
}

func (m model) issueStats() core.IssueStats {
	if m.issues == nil {
		return core.IssueStats{}
	}
	return m.issues.Stats(time.Now(), core.IssueActiveWindow)
}

func (m model) activeIssues() []core.Issue {
	if m.issues == nil {
		return nil
	}
	return m.issues.Issues(time.Now(), core.IssueActiveWindow)
}

func (m model) renderIssueRadar() string {
	issues := m.activeIssues()
	stats := m.issueStats()
	header := renderWithColor(headerStyle, m.brandName(), m.config.Formatter.Color) + "  Issue radar"
	status := "No active issues"
	if stats.Groups > 0 {
		status = fmt.Sprintf("%d active • %d events • %d new", stats.Groups, stats.Events, stats.New)
	}
	header = joinSides(header, renderWithColor(dimStyle, status, m.config.Formatter.Color), m.width)

	footer := m.issueRadarFooter()
	height := m.issueRadarHeight()
	selected := min(max(0, m.issueIndex), max(0, len(issues)-1))
	var rows []string
	selectedStart, selectedEnd := 0, 0
	now := time.Now()
	for index, issue := range issues {
		if index == selected {
			selectedStart = len(rows)
		}
		rows = append(rows, strings.Split(renderIssueRow(issue, index == selected, m.width, m.config.Formatter.Color, now), "\n")...)
		if index == selected {
			selectedEnd = len(rows)
		}
	}
	start := max(0, selectedEnd-height)
	if selectedEnd-selectedStart > height {
		start = selectedStart + min(max(0, m.issueLineOffset), selectedEnd-selectedStart-height)
	}
	end := min(len(rows), start+height)
	lines := append([]string(nil), rows[start:end]...)
	if len(rows) == 0 {
		lines = strings.Split(ansi.Wrap(renderWithColor(okStyle, "✓ No errors or warnings detected in the active window", m.config.Formatter.Color), max(1, m.width), ""), "\n")
		lines = lines[:min(len(lines), height)]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join([]string{header, renderRule(m.width, m.config.Formatter.Color), strings.Join(lines, "\n"), footer}, "\n")
}

func (m model) issueRadarFooter() string {
	footer := "Up/Down select | PgUp/PgDn scroll issue | Enter loads context | F3 pod errors | F6 trace | B baseline | C clear | F8/Esc closes"
	if m.config.Investigate!=nil { footer = "Alt+I investigate | " + footer }
	if m.notice != "" {
		footer = m.notice + " | F8/Esc closes"
	}
	lines := strings.Split(ansi.Wrap(renderWithColor(dimStyle, footer, m.config.Formatter.Color), max(1, m.width), ""), "\n")
	return strings.Join(lines[:min(len(lines), max(1, m.height-3))], "\n")
}

func (m model) issueRadarHeight() int {
	return max(1, m.height-2-len(strings.Split(m.issueRadarFooter(), "\n")))
}

func renderIssueRow(issue core.Issue, selected bool, width int, color bool, now time.Time) string {
	gutter := "  "
	if selected {
		gutter = "> "
		if color {
			gutter = headerStyle.Render("▌ ")
		}
	}
	severityStyle := warnStyle
	if issue.Severity == core.IssueError {
		severityStyle = alertStyle
	}
	badge := "KNOWN"
	if issue.New {
		badge = "NEW"
	}
	source := issue.Service
	if len(issue.Pods) > 1 {
		source += fmt.Sprintf(" (%d pods)", len(issue.Pods))
	}
	age := issueAge(now.Sub(issue.LastSeen))
	if issue.Increasing {
		age = "↑ " + age
	}
	metadata := []string{
		renderWithColor(severityStyle, string(issue.Severity), color),
		renderWithColor(warnStyle, badge, color),
		renderWithColor(keyStyle, fmt.Sprintf("%d×", issue.Count), color),
		renderWithColor(dimStyle, source, color),
	}
	if issue.MaxDuration > 0 {
		metadata = append(metadata, "max "+issue.MaxDuration.String())
	}
	metadata = append(metadata, renderWithColor(dimStyle, age, color))
	summary := issue.FullSummary
	if summary == "" {
		summary = issue.Summary
	}
	// Wrap the complete text, including long service names and unbroken IDs.
	// Every continuation carries the selection marker when the issue is selected.
	content := strings.Join(metadata, " · ") + "\n" + summary
	if width <= 2 {
		return ansi.Wrap(content, max(1, width), "")
	}
	lines := strings.Split(ansi.Wrap(content, width-2, ""), "\n")
	for index := range lines {
		lines[index] = gutter + lines[index]
	}
	return strings.Join(lines, "\n")
}

func issueAge(age time.Duration) string {
	if age < 0 {
		age = 0
	}
	switch {
	case age < time.Minute:
		return fmt.Sprintf("%ds", int(age.Seconds()))
	case age < time.Hour:
		return fmt.Sprintf("%dm", int(age.Minutes()))
	case age < 24*time.Hour:
		return fmt.Sprintf("%dh", int(age.Hours()))
	default:
		return fmt.Sprintf("%dd", int(age.Hours()/24))
	}
}

func (m model) updateIssueKey(key string) (tea.Model, tea.Cmd) {
	if key == "up" || key == "p" || key == "k" || key == "down" || key == "n" || key == "j" || key == "c" {
		m.issueLineOffset = 0
	}
	issues := m.activeIssues()
	if len(issues) == 0 {
		m.issueIndex = 0
	} else {
		m.issueIndex = min(max(0, m.issueIndex), len(issues)-1)
	}
	switch key {
	case "f8", "esc":
		m.issueOpen = false
	case "f3":
		pod := ""
		if len(issues) > 0 && len(issues[m.issueIndex].Pods) > 0 {
			pod = issues[m.issueIndex].Pods[0]
		}
		cmd := m.openErrorLogs(pod)
		return m, cmd
	case "up", "p", "k":
		m.issueIndex = max(0, m.issueIndex-1)
	case "down", "n", "j":
		m.issueIndex = min(max(0, len(issues)-1), m.issueIndex+1)
	case "pgup", "pgdown":
		if len(issues) > 0 {
			height := m.issueRadarHeight()
			rowHeight := len(strings.Split(renderIssueRow(issues[m.issueIndex], true, m.width, m.config.Formatter.Color, time.Now()), "\n"))
			limit := max(0, rowHeight-height)
			m.issueLineOffset = min(max(0, m.issueLineOffset), limit)
			step := max(1, height-1)
			if key == "pgup" {
				m.issueLineOffset = max(0, m.issueLineOffset-step)
			} else {
				m.issueLineOffset = min(limit, m.issueLineOffset+step)
			}
		}
	case "b":
		if m.issues != nil {
			m.issues.SetBaseline(time.Now())
		}
	case "f6":
		if len(issues) > 0 && issues[m.issueIndex].TraceID != "" {
			return m, m.openTrace(issues[m.issueIndex].TraceID)
		}
		m.notice = "Selected issue has no trace ID in retained logs"
	case "c":
		if m.issues != nil {
			m.issues.Clear()
		}
		m.issueIndex = 0
	case "enter":
		if len(issues) == 0 {
			return m, nil
		}
		issue := issues[m.issueIndex]
		m.issueOpen = false
		if issue.Kind == "STREAM" {
			m.notice = "Stream issue: " + issue.Summary
			return m, nil
		}
		return m, m.applyIssueFilter(issue.SearchTerm)
	}
	return m, nil
}

func (m *model) applyIssueFilter(filter string) tea.Cmd {
	filter = strings.TrimSpace(filter)
	m.input.SetValue(filter)
	m.state.SetFilter(filter)
	m.state.SetMatchesOnly(false)
	m.generation++
	m.cancelSearch()
	m.searching = filter != "" && m.hasSearch()
	m.searchMatches = 0
	m.searchLines = 0
	m.selected = m.state.MatchIndex()
	m.followsLive = false
	m.scrollToSelection()

	modeRevision, modeErr := writeSharedMode(m.config.FilterFile, false, m.lastModeRev)
	if modeErr != nil {
		m.notice = "Filter mode sync failed: " + modeErr.Error()
	} else {
		m.lastSharedMode = false
		m.lastModeRev = modeRevision
	}
	revision, err := writeSharedText(m.config.FilterFile, filter, m.lastTextRev)
	if err != nil {
		m.notice = "Filter sync failed: " + err.Error()
	} else {
		m.lastSharedText = filter
		m.lastTextRev = revision
	}
	if filter == "" {
		return nil
	}
	return m.searchCommand(m.generation, filter)
}

func (m model) renderHeartbeatKey() string {
	severity := "UNKNOWN"
	if m.heartbeat != nil {
		severity = m.heartbeat.Severity(m.config.HeartbeatWindow)
	}
	key := "F5"
	if m.config.Formatter.Color {
		key = styleSeverity(severity).Render(key)
	}
	return key + " " + renderWithColor(dimStyle, "heartbeat ["+severity+"]", m.config.Formatter.Color)
}

type logColumns struct {
    traceMarker string
	time    string
	level   string
	pod     string
	message string
}

func parseLogColumns(value string, showPod bool) logColumns {
	remaining := strings.TrimSpace(core.StripANSI(value))
	columns := logColumns{}
	if showPod {
		if match := leadingBracketPattern.FindStringSubmatchIndex(remaining); len(match) == 4 {
			columns.pod = remaining[match[2]:match[3]]
			remaining = strings.TrimSpace(remaining[match[1]:])
		}
	}
	if match := bracketTimeLevelPattern.FindStringSubmatchIndex(remaining); len(match) == 6 {
		columns.time = remaining[match[2]:match[3]]
		columns.level = normalizeLevel(remaining[match[4]:match[5]])
		remaining = strings.TrimSpace(remaining[match[1]:])
	} else if match := plainTimeLevelPattern.FindStringSubmatchIndex(remaining); len(match) == 6 {
		columns.time = remaining[match[2]:match[3]]
		columns.level = normalizeLevel(remaining[match[4]:match[5]])
		remaining = strings.TrimSpace(remaining[match[1]:])
	} else if match := levelBracketTimePattern.FindStringSubmatchIndex(remaining); len(match) == 6 {
		columns.level = normalizeLevel(remaining[match[2]:match[3]])
		columns.time = remaining[match[4]:match[5]]
		remaining = strings.TrimSpace(remaining[match[1]:])
	}
	columns.message = remaining
	return columns
}

func normalizeLevel(level string) string {
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "ERROR", "FTL", "FATAL", "CRIT", "CRITICAL":
		return "ERR"
	case "WARN", "WARNING":
		return "WRN"
	case "INFO", "INFORMATION":
		return "INF"
	case "DEBUG":
		return "DBG"
	case "VERBOSE":
		return "VRB"
	case "TRACE":
		return "TRC"
	default:
		return strings.ToUpper(strings.TrimSpace(level))
	}
}

func renderLogRow(value, query string, selected bool, width int, showPod, color bool) string {
	columns := parseLogColumns(value, showPod)
	return renderLogColumns(columns, value, query, selected, width, showPod, color)
}

func renderLogColumns(columns logColumns, value, query string, selected bool, width int, showPod, color bool) string {
	return renderLogColumnsAged(columns, value, query, selected, width, showPod, color, false)
}

func renderLogColumnsAged(columns logColumns, value, query string, selected bool, width int, showPod, color, historical bool) string {
	gutter := "  "
	if selected {
		gutter = "> "
		if color {
			gutter = headerStyle.Render("▌ ")
		}
	}
	lineStyle, hasLineStyle := logLineStyle(columns.level)
	prefix := gutter
	if width >= 60 {
		prefix += renderCell(columns.time, 13, dimStyle.Faint(historical), color && !selected)
		prefix += renderCell(columns.level, 5, levelRenderStyle(columns.level).Faint(historical), color && !selected)
	}
	if columns.traceMarker!="" && width>=12 {
        prefix += renderWithColor(okStyle.Faint(historical),columns.traceMarker,color&&!selected)+" "
    }
	if showPod && width >= 48 {
		columnWidth := min(48, max(12, width/3))
		podStyle := headerStyle
		if hasLineStyle {
			podStyle = lineStyle
		}
		prefix += renderCell(compactPodLabel(columns.pod, columnWidth-1), columnWidth, podStyle.Faint(historical), color && !selected)
	}
	messageWidth := max(1, width-lipgloss.Width(prefix))
	message := truncatePlain(columns.message, messageWidth)
	errorLine := (strings.Contains(value, "\x1b[31m") || (adaptiveErrorCode != "" && strings.Contains(value, adaptiveErrorCode))) && columns.level == ""
	if errorLine {
		lineStyle, hasLineStyle = errorLineStyle, true
	}
	if historical {
		lineStyle, hasLineStyle = lineStyle.Faint(true), true
	}
	renderedMessage := highlightTextStyled(message, query, color && !selected, lineStyle, hasLineStyle)
	row := prefix + renderedMessage
	if selected && color {
		row = selectedStyle.Width(max(1, width)).Render(core.StripANSI(row))
	}
	return truncate(row, width)
}

func renderCell(value string, width int, style lipgloss.Style, color bool) string {
	plain := truncatePlain(value, max(1, width-1))
	rendered := renderWithColor(style, plain, color)
	return rendered + strings.Repeat(" ", max(1, width-lipgloss.Width(plain)))
}

func levelRenderStyle(level string) lipgloss.Style {
	switch normalizeLevel(level) {
	case "ERR":
		return alertStyle
	case "WRN":
		return warnStyle
	case "INF":
		return infoStyle
	default:
		return debugStyle
	}
}

func logLineStyle(level string) (lipgloss.Style, bool) {
	switch normalizeLevel(level) {
	case "ERR":
		return errorLineStyle, true
	case "WRN":
		return warningLineStyle, true
	case "INF":
		return infoLineStyle, true
	case "DBG", "VRB", "TRC":
		return debugLineStyle, true
	default:
		return lipgloss.NewStyle(), false
	}
}

func highlightText(value, query string, color, errorLine bool) string {
	style := lipgloss.NewStyle()
	applyStyle := false
	if errorLine {
		style = errorLineStyle
		applyStyle = true
	}
	return highlightTextStyled(value, query, color, style, applyStyle)
}

func highlightTextStyled(value, query string, color bool, baseStyle lipgloss.Style, applyBase bool) string {
	query = strings.TrimSpace(query)
	if query == "" || !color {
		if color && applyBase {
			return baseStyle.Render(value)
		}
		return value
	}
	matches := regexp.MustCompile(`(?i)`+regexp.QuoteMeta(query)).FindAllStringIndex(value, -1)
	if len(matches) == 0 {
		if applyBase {
			return baseStyle.Render(value)
		}
		return value
	}
	var builder strings.Builder
	start := 0
	for _, match := range matches {
		before := value[start:match[0]]
		if applyBase {
			before = baseStyle.Render(before)
		}
		builder.WriteString(before)
		builder.WriteString(matchStyle.Render(value[match[0]:match[1]]))
		start = match[1]
	}
	remaining := value[start:]
	if applyBase {
		remaining = baseStyle.Render(remaining)
	}
	builder.WriteString(remaining)
	return builder.String()
}

func streamKey(pod, container string) string {
	return core.InventoryItem{Pod: pod, Container: container}.Key()
}

func (m *model) markReconnecting(pod, container string) {
	if m.reconnecting == nil {
		m.reconnecting = map[string]struct{}{}
	}
	key := streamKey(pod, container)
	delete(m.reattaching, key)
	m.reconnecting[key] = struct{}{}
}

// A clean kubectl EOF is not a transport error or evidence of a failed pod.
// Keep reattaching in the background until the pod has completed or changed.
func (m *model) markReattaching(pod, container string) {
	if m.reattaching == nil {
		m.reattaching = map[string]struct{}{}
	}
	key := streamKey(pod, container)
	delete(m.reconnecting, key)
	m.reattaching[key] = struct{}{}
}

func (m *model) markConnected(pod, container string) {
	key := streamKey(pod, container)
	delete(m.reconnecting, key)
	delete(m.reattaching, key)
}

func (m model) isReconnecting() bool {
	return len(m.reconnecting) > 0
}

func (m model) isReattaching() bool {
	return len(m.reattaching) > 0
}

// Kubernetes pod phase, not log content or the absence of new lines,
// establishes whether a Job completed successfully.
func (m model) streamCompleted(pod, container string) bool {
	key := streamKey(pod, container)
	for _, item := range m.items {
		if item.Key() == key {
			return item.Completed
		}
	}
	return false
}

func (m model) allStreamsCompleted() bool {
	if len(m.items) == 0 {
		return false
	}
	for _, item := range m.items {
		if !item.Completed {
			return false
		}
	}
	return true
}

func (m *model) pruneReconnects(items []core.InventoryItem) {
	wanted := make(map[string]struct{}, len(items))
	for _, item := range items {
		if !item.Completed {
			wanted[item.Key()] = struct{}{}
		}
	}
	for key := range m.reconnecting {
		if _, ok := wanted[key]; !ok {
			delete(m.reconnecting, key)
		}
	}
	for key := range m.reattaching {
		if _, ok := wanted[key]; !ok {
			delete(m.reattaching, key)
		}
	}
	if !m.isReconnecting() && strings.HasSuffix(m.notice, "; reconnecting...") {
		m.notice = ""
	}
}

func renderKey(key, label string, color bool) string {
	return renderWithColor(keyStyle, key, color) + " " + renderWithColor(dimStyle, label, color)
}

func renderRule(width int, color bool) string {
	return renderWithColor(dimStyle, strings.Repeat("─", max(1, width)), color)
}

func renderWithColor(style lipgloss.Style, value string, color bool) string {
	if !color {
		return value
	}
	return style.Render(value)
}

func joinSides(left, right string, width int) string {
	if right == "" {
		return truncate(left, width)
	}
	leftWidth := lipgloss.Width(left)
	rightWidth := lipgloss.Width(right)
	if leftWidth+rightWidth+1 > width {
		left = truncate(left, max(1, width-rightWidth-1))
		leftWidth = lipgloss.Width(left)
	}
	spaces := max(1, width-leftWidth-rightWidth)
	return truncate(left+strings.Repeat(" ", spaces)+right, width)
}

func truncatePlain(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) <= width {
		return value
	}
	runes := []rune(value)
	if width == 1 {
		return "…"
	}
	if len(runes) > width-1 {
		runes = runes[:width-1]
	}
	return string(runes) + "…"
}
func (m *model) moveSelection(delta int) {
	count := m.state.VisibleCount()
	if count == 0 {
		m.selected = -1
		return
	}
	if m.selected < 0 {
		m.selected = count - 1
	} else {
		m.selected = min(max(0, m.selected+delta), count-1)
	}
	m.followsLive = false
	m.scrollToSelection()
}
func (m *model) scrollToSelection() {
	count := m.state.VisibleCount()
	height := m.logHeight()
	if m.selected < 0 || count == 0 {
		m.scroll = 0
		return
	}
	desiredStart := max(0, m.selected-core.SearchContextLines)
	desiredEnd := min(count, desiredStart+height)
	m.scroll = max(0, count-desiredEnd)
}
func (m model) updateResourceKey(key string) (tea.Model, tea.Cmd) {
	if key == "f2" {
		mouseCaptured := m.resourceMouseCapture
		m.closeResourceDetail()
		m.resourceOpen = false
		if mouseCaptured {
			return m, m.defaultMouseCommand()
		}
		return m, nil
	}
	if key == "esc" {
		if m.resourceDetail != "" {
			mouseCaptured := m.resourceMouseCapture
			m.closeResourceDetail()
			if mouseCaptured {
				return m, m.defaultMouseCommand()
			}
		} else {
			m.resourceOpen = false
		}
		return m, nil
	}
	if m.resourceDetail != "" {
		switch key {
		case "m":
			m.resourceMouseCapture = !m.resourceMouseCapture
			if m.resourceMouseCapture {
				return m, tea.EnableMouseCellMotion
			}
			return m, m.defaultMouseCommand()
		case "enter":
			mouseCaptured := m.resourceMouseCapture
			m.notice = copyText(m.resourceDetail)
			m.closeResourceDetail()
			if mouseCaptured {
				return m, m.defaultMouseCommand()
			}
		default:
			m.scrollMappedResource(key)
		}
		return m, nil
	}
	switch key {
	case "up":
		m.resourceIndex = max(0, m.resourceIndex-1)
	case "down":
		m.resourceIndex = min(max(0, len(m.resources)-1), m.resourceIndex+1)
	case "enter":
		if len(m.resources) > 0 && m.config.ResourceDetail != nil {
			return m, m.loadResourceDetail(m.resources[m.resourceIndex])
		}
	}
	return m, nil
}
func (m *model) cancelSearch() {
	if m.searches != nil {
		m.searches.stop()
	}
}
func (m *model) searchCommand(generation int, query string) tea.Cmd {
	if !m.hasSearch() {
		return nil
	}
	if _, err := core.CompileLogQuery(query); err != nil {
		m.searching = false
		return nil
	}
	if m.searches == nil {
		m.searches = &searchController{}
	}
	searchCtx := m.searches.start(m.ctx)
	return func() tea.Msg {
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-searchCtx.Done():
			return nil
		case <-timer.C:
		}
		if m.config.SearchRecords != nil {
			records, err := m.config.SearchRecords(searchCtx, query)
			if searchCtx.Err() != nil {
				return nil
			}
			return searchMsg{generation: generation, query: query, records: records, structured: true, err: err}
		}
		lines, err := m.config.Search(searchCtx, query)
		if searchCtx.Err() != nil {
			return nil
		}
		return searchMsg{generation: generation, query: query, lines: lines, err: err}
	}
}
func (m model) loadResources(pod string) tea.Cmd {
	return func() tea.Msg {
		resources, err := m.config.MappedResources(m.ctx, pod)
		return resourceListMsg{resources, err}
	}
}
func (m model) loadResourceDetail(resource core.MappedResource) tea.Cmd {
	return func() tea.Msg {
		text, err := m.config.ResourceDetail(m.ctx, resource)
		return resourceDetailMsg{text, err}
	}
}
const (
	logBatchMaxEvents = 128
	logBatchWindow    = 35 * time.Millisecond
)

// waitForLogBatch coalesces multiple channel deliveries into one TUI update.
// A bounded batch keeps the UI responsive during sustained log bursts.
func waitForLogBatch(events <-chan core.LogEvent) tea.Cmd {
	return func() tea.Msg {
		first, ok := <-events
		if !ok {
			return nil
		}
		batch := make([]core.LogEvent, 1, logBatchMaxEvents)
		batch[0] = first
		timer := time.NewTimer(logBatchWindow)
		defer timer.Stop()
		for len(batch) < logBatchMaxEvents {
			select {
			case event, ok := <-events:
				if !ok {
					return logBatchMsg(batch)
				}
				batch = append(batch, event)
			case <-timer.C:
				return logBatchMsg(batch)
			}
		}
		return logBatchMsg(batch)
	}
}

// processLogBatch updates the live buffer once per batch, not once per line.
// Freshness and issue tracking still observe every underlying Kubernetes event.
func (m *model) processLogBatch(events []core.LogEvent) error {
	if m.issues == nil {
		m.issues = core.NewIssueRadar(200)
	}
	if m.analytics == nil {
		m.analytics = core.NewRollingAnalytics()
	}
	if m.securityRadar == nil {
		m.securityRadar = core.NewSecurityRadar()
	}
	previousCount := 0
	if !m.followsLive {
		previousCount = m.state.VisibleCount()
	}
	records := make([]core.LogRecord, 0, len(events))
	var capturedEvents [][]core.LogRecord
	var traceRecords []core.LogRecord
	for _, event := range events {
		m.recordFreshness(event)
		if event.Started {
			m.markConnected(event.Pod, event.Container)
			if !m.isReconnecting() && strings.HasSuffix(m.notice, "; reconnecting...") {
				m.notice = ""
			}
			continue
		}
		if event.Err != nil {
			m.notice = event.Err.Error()
		}
		if event.Closed {
			if m.streamCompleted(event.Pod, event.Container) {
				// Job completed: a normal EOF is expected and needs no retry.
				m.markConnected(event.Pod, event.Container)
				if event.Err == nil {
					if !m.isReconnecting() && strings.HasSuffix(m.notice, "; reconnecting...") {
						m.notice = ""
					}
					continue
				}
			} else if event.Err == nil {
				// Active Deployment pods can return clean EOF. The background
				// manager reattaches, but EOF does not imply a failed connection.
				m.markReattaching(event.Pod, event.Container)
				if !m.isReconnecting() && strings.HasSuffix(m.notice, "; reconnecting...") {
					m.notice = ""
				}
				continue
			} else {
				m.notice += "; reconnecting..."
				m.markReconnecting(event.Pod, event.Container)
			}
			// Actual stream errors remain reportable, even for completed pods.
			m.issues.Observe(event)
			continue
		}
		wasReconnecting := m.isReconnecting()
		m.markConnected(event.Pod, event.Container)
		if wasReconnecting && !m.isReconnecting() && strings.HasSuffix(m.notice, "; reconnecting...") {
			m.notice = ""
		}
		if event.Replayed {
			continue
		}
		m.heartbeat.Add(event.Pod, event.Container, event.Message, event.ObservedAt)
		formatted := core.RecordsForEvent(m.config.Formatter, event, true)
		if len(formatted) > 0 {
			m.issues.Observe(event)
			m.analytics.Observe(event)
			m.securityRadar.ObserveRecord(formatted[0], time.Now())
			records = append(records, formatted...)
			if m.config.CaptureLogs != nil {
				capturedEvents = append(capturedEvents, formatted)
			}
			if m.traceOpen && m.traceState != nil {
				for _, record := range formatted {
					if record.Fields.TraceID == m.traceID {
						traceRecords = append(traceRecords, record)
					}
				}
			}
		}
	}
	if m.timeState.active && m.timeState.live!=nil && m.timeState.live!=m.state {
        m.timeState.live.AppendRecords(records...)
        records=filterTimeRecords(records,m.timeState.selection,time.Now())
        used,capacity:=m.state.BufferUsage()
        if capacity>0&&used+len(records)>capacity{
            m.timeState.complete=false
            if m.timeState.warning==""{m.timeState.warning=fmt.Sprintf("Display limited to newest %d rows",capacity)}
        }
    }
	added := m.state.AppendRecords(records...)
	if len(traceRecords) > 0 {
		m.traceState.AppendRecords(traceRecords...)
	}
	if m.followsLive && added > 0 {
		m.selected = m.state.VisibleCount() - 1
		m.scroll = 0
	} else if !m.followsLive {
		m.scroll += max(0, m.state.VisibleCount()-previousCount)
	}
	if len(capturedEvents) > 0 {
		return m.config.CaptureLogs(capturedEvents)
	}
	return nil
}

func sharedTick() tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(t time.Time) tea.Msg { return sharedFilterTick(t) })
}

func manageStreams(ctx context.Context, config Config, events chan<- core.LogEvent, updates chan inventoryMsg) {
	if updates != nil {
		defer close(updates)
	}
	core.FollowStreams(ctx, core.StreamConfig{
		Items: config.Items, RefreshInterval: config.RefreshInterval,
		Stream: config.Stream, Inventory: config.Inventory,
		Updated: func(items []core.InventoryItem, err error) {
			if updates == nil {
				return
			}
			select {
			case <-updates:
			default:
			}
			select {
			case updates <- inventoryMsg{items: append([]core.InventoryItem(nil), items...), err: err}:
			case <-ctx.Done():
			}
		},
	}, events)
}

const (
	sharedFilterPrefix = "tailg-filter-v2:"
	sharedModePrefix   = "tailg-mode-v2:"
)

type sharedRevision struct {
	timestamp int64
	writer    int
}

func (r sharedRevision) newerThan(other sharedRevision) bool {
	return r.timestamp > other.timestamp || (r.timestamp == other.timestamp && r.writer > other.writer)
}

func nextSharedRevision(last sharedRevision) sharedRevision {
	timestamp := time.Now().UnixNano()
	if timestamp <= last.timestamp {
		timestamp = last.timestamp + 1
	}
	return sharedRevision{timestamp: timestamp, writer: os.Getpid()}
}

type sharedSnapshot struct {
	text         string
	textRevision sharedRevision
	textValid    bool
	mode         bool
	modeRevision sharedRevision
	modeValid    bool
}

func InitializeSharedFilter(path string) error {
	return InitializeSharedFilterWithText(path, "")
}

func InitializeSharedFilterWithText(path, text string) error {
	if _, err := writeSharedText(path, text, sharedRevision{}); err != nil {
		return err
	}
	_, err := writeSharedMode(path, false, sharedRevision{})
	return err
}

func readShared(path string) sharedSnapshot {
	if path == "" {
		return sharedSnapshot{}
	}
	var snapshot sharedSnapshot
	textBytes, textErr := os.ReadFile(path)
	modeBytes, modeErr := os.ReadFile(path + ".mode")
	if textErr == nil {
		snapshot.text, snapshot.textRevision, snapshot.textValid = decodeSharedText(textBytes)
	}
	if modeErr == nil {
		snapshot.mode, snapshot.modeRevision, snapshot.modeValid = decodeSharedMode(modeBytes)
	}
	return snapshot
}
func writeSharedText(path, text string, last sharedRevision) (sharedRevision, error) {
	if path == "" {
		return nextSharedRevision(last), nil
	}
	var revision sharedRevision
	err := withSharedFileLock(path, func() error {
		current := last
		if data, readErr := os.ReadFile(path); readErr == nil {
			_, diskRevision, valid := decodeSharedText(data)
			if valid && diskRevision.newerThan(current) {
				current = diskRevision
			}
		} else if !os.IsNotExist(readErr) {
			return readErr
		}
		revision = nextSharedRevision(current)
		return os.WriteFile(path, encodeSharedText(text, revision), 0o600)
	})
	return revision, err
}
func writeSharedMode(path string, enabled bool, last sharedRevision) (sharedRevision, error) {
	if path == "" {
		return nextSharedRevision(last), nil
	}
	modePath := path + ".mode"
	var revision sharedRevision
	err := withSharedFileLock(modePath, func() error {
		current := last
		if data, readErr := os.ReadFile(modePath); readErr == nil {
			_, diskRevision, valid := decodeSharedMode(data)
			if valid && diskRevision.newerThan(current) {
				current = diskRevision
			}
		} else if !os.IsNotExist(readErr) {
			return readErr
		}
		revision = nextSharedRevision(current)
		return os.WriteFile(modePath, encodeSharedMode(enabled, revision), 0o600)
	})
	return revision, err
}
func withSharedFileLock(path string, action func() error) error {
	lockPath := path + ".lock"
	deadline := time.Now().Add(time.Second)
	for {
		lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			if closeErr := lock.Close(); closeErr != nil {
				_ = os.Remove(lockPath)
				return closeErr
			}
			actionErr := action()
			removeErr := os.Remove(lockPath)
			if actionErr != nil {
				return actionErr
			}
			return removeErr
		}
		// Windows can report access denied while another writer's lock file
		// is pending deletion. Retry within the same bounded deadline rather
		// than failing an otherwise valid concurrent filter update.
		if !os.IsExist(err) && !(runtime.GOOS == "windows" && os.IsPermission(err)) {
			return err
		}
		if info, statErr := os.Stat(lockPath); statErr == nil && time.Since(info.ModTime()) > 5*time.Second {
			_ = os.Remove(lockPath)
			continue
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for shared filter lock: %w", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func encodeSharedText(text string, revision sharedRevision) []byte {
	return encodeSharedValue(sharedFilterPrefix, base64.StdEncoding.EncodeToString([]byte(text)), revision)
}
func decodeSharedText(data []byte) (string, sharedRevision, bool) {
	payload, revision, valid := decodeSharedValue(sharedFilterPrefix, data)
	if !valid {
		return "", sharedRevision{}, false
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	return string(decoded), revision, err == nil
}
func encodeSharedMode(enabled bool, revision sharedRevision) []byte {
	mode := "context"
	if enabled {
		mode = "matches"
	}
	return encodeSharedValue(sharedModePrefix, mode, revision)
}
func decodeSharedMode(data []byte) (bool, sharedRevision, bool) {
	payload, revision, valid := decodeSharedValue(sharedModePrefix, data)
	if !valid {
		return false, sharedRevision{}, false
	}
	switch payload {
	case "context":
		return false, revision, true
	case "matches":
		return true, revision, true
	default:
		return false, sharedRevision{}, false
	}
}
func encodeSharedValue(prefix, payload string, revision sharedRevision) []byte {
	return []byte(fmt.Sprintf("%s%d:%d:%s\n", prefix, revision.timestamp, revision.writer, payload))
}
func decodeSharedValue(prefix string, data []byte) (string, sharedRevision, bool) {
	value := string(data)
	if !strings.HasPrefix(value, prefix) || !strings.HasSuffix(value, "\n") {
		return "", sharedRevision{}, false
	}
	parts := strings.SplitN(strings.TrimSuffix(strings.TrimPrefix(value, prefix), "\n"), ":", 3)
	if len(parts) != 3 {
		return "", sharedRevision{}, false
	}
	timestamp, timestampErr := strconv.ParseInt(parts[0], 10, 64)
	writer, writerErr := strconv.Atoi(parts[1])
	if timestampErr != nil || writerErr != nil || timestamp <= 0 || writer <= 0 {
		return "", sharedRevision{}, false
	}
	return parts[2], sharedRevision{timestamp: timestamp, writer: writer}, true
}
func copyText(text string) string {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("clip")
	case "darwin":
		command = exec.Command("pbcopy")
	default:
		if _, err := exec.LookPath("clip.exe"); err == nil {
			command = exec.Command("clip.exe")
		} else if _, err := exec.LookPath("wl-copy"); err == nil {
			command = exec.Command("wl-copy")
		} else if _, err := exec.LookPath("xclip"); err == nil {
			command = exec.Command("xclip", "-selection", "clipboard")
		}
	}
	if command == nil {
		return "Clipboard command not found"
	}
	command.Stdin = strings.NewReader(text)
	if err := command.Run(); err != nil {
		return "Copy failed: " + err.Error()
	}
	return fmt.Sprintf("Copied %d line(s)", len(strings.Split(text, "\n")))
}
func truncate(value string, width int) string {
	plain := core.StripANSI(value)
	if lipgloss.Width(plain) <= width {
		return value
	}
	runes := []rune(plain)
	if width <= 1 {
		return ""
	}
	if len(runes) > width-1 {
		runes = runes[:width-1]
	}
	return string(runes) + "…"
}
func styleSeverity(severity string) lipgloss.Style {
	switch severity {
	case "OK":
		return okStyle
	case "WARN":
		return warnStyle
	case "ALERT":
		return alertStyle
	default:
		return dimStyle
	}
}
