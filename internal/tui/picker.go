package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fernandocpaz/tailg/internal/core"
	"github.com/fernandocpaz/tailg/internal/update"
)

const maxPickerApps = 20

type pickerModel struct {
	terminal terminalPanel
	scale    *scaleDialog
	archive        *archiveView
	archiveRequest int
    externalInventory ExternalInventory
    externalInventoryBusy bool
    inventoryNote string
    external bool // external log providers must never invoke Kubernetes API commands
    providerName string
    externalMonitor ExternalMonitor
    externalSamples map[string]ExternalWorkloadSample
    externalMonitorOnStart bool
    externalScope ExternalScopeDiscovery
    externalResource ExternalResourceOpen
    resourceOpening bool
    resourceRequest int
    scopeDialog *externalScopeDialog
    scopeRequest int
	refreshContext    context.Context
	apps              []core.AppChoice
	allApps           []core.AppChoice
	selection         *pickerSelectionModal
	selectionRequest  int
	usage             PickerUsage
	inventoryRequest  int
	inventoryBusy     bool
	totalApps         int
	index             int
	checked           map[string]bool
	note              string
	result            PickerResult
	kubeContext       string
	namespace         string
	loadError         string
	width             int
	height            int
	helpVisible       bool
	introActive       bool
	introFrame        int
	helpScroll        int
	confirmRun        *core.AppChoice
	confirmRunFocused bool
	confirmRunScroll  int
	podMonitorState
	monitorApps           map[string]podHealthDisplay
	deploymentInventory   map[string]deploymentVersion
	deploymentToasts      []deploymentToast
	nextDeploymentToastID int
	activity              namespaceActivityState
	nodeDiag              nodeDiagnosticState
	charts                pickerChartState
	updates               updateState
}

type PickerAction int

const (
	PickerQuit PickerAction = iota
	PickerOpenApp
	PickerRunCronJob
	PickerRestart
	PickerSwitchScope
)

type PickerResult struct {
	ScopeKind, ScopeValue string
	MonitorEnabled bool
	LogToFile   bool
	CaptureFrom time.Time
	Action      PickerAction
	App         core.AppChoice
	Apps        []core.AppChoice
	Pods        []string
	Marked      []string
	KubeContext string
	Namespace   string
}

type PickerUsage struct {
	Contexts   map[string]ChoiceUsage
	Namespaces map[string]map[string]ChoiceUsage
}

// PickExternalApps reuses tailg's actual workload picker for non-Kubernetes
// providers. All kubectl-backed actions are disabled in this mode.
func PickExternalApps(apps []core.AppChoice, provider, namespace string) (PickerResult,error) {
 return PickExternalAppsWithMonitor(apps,provider,namespace,nil,false)
}
// PickExternalAppsWithMonitor uses the same native tailg picker, with external
// metrics callbacks replacing Kubernetes metrics and kubectl log scans.
func PickExternalAppsWithMonitor(apps []core.AppChoice, provider, namespace string, monitor ExternalMonitor, start bool) (PickerResult,error) {
    return PickExternalAppsWithScope(context.Background(),apps,provider,namespace,monitor,start,nil,"")
}
func PickExternalAppsWithScope(parent context.Context,apps []core.AppChoice,provider,namespace string,monitor ExternalMonitor,start bool,discover ExternalScopeDiscovery,notice string,resources ...ExternalResourceOpen)(PickerResult,error){
    return PickExternalAppsWithInventory(parent,apps,provider,namespace,monitor,start,discover,notice,nil,resources...)
}
func PickExternalAppsWithInventory(parent context.Context,apps []core.AppChoice,provider,namespace string,monitor ExternalMonitor,start bool,discover ExternalScopeDiscovery,notice string,inventory ExternalInventory,resources ...ExternalResourceOpen)(PickerResult,error){
    ctx,cancel:=context.WithCancel(parent)
    defer cancel()
    // The source has no Kubernetes deployment timestamp. Rank workloads by
    // last *observed log*, and never mislabel this as deployment age.
    ordered:=append([]core.AppChoice(nil),apps...)
    sort.SliceStable(ordered,func(i,j int)bool{
        if !ordered[i].LastLogAt.Equal(ordered[j].LastLogAt) {
            return ordered[i].LastLogAt.After(ordered[j].LastLogAt)
        }
        return strings.ToLower(ordered[i].Name)<strings.ToLower(ordered[j].Name)
    })
    total:=len(ordered)
    // Unlike the Kubernetes picker, Grail inventory is already bounded by
    // the requested namespace/time range. Show every discovered workload.
    m:=newPickerModel(ordered,total,provider,namespace,nil)
    m.external=true
    m.externalInventory=inventory
    m.externalMonitor=monitor
    m.externalMonitorOnStart=start
    m.externalScope=discover
    if len(resources)>0{m.externalResource=resources[0]}
    m.providerName=provider
    m.refreshContext=ctx
    m.note="External log source: "+provider+" — Space selects workloads; P selects exact pods. Enter opens live logs."
    if notice!=""{m.note=notice}
    result,err:=tea.NewProgram(m,tea.WithAltScreen(),tea.WithContext(ctx)).Run()
    if err!=nil{return PickerResult{},err}
    final:=result.(pickerModel)
    final.closeExternalScope()
    final.result.MonitorEnabled=final.monitorEnabled
    final.podMonitorState.stop()
    final.result.KubeContext,final.result.Namespace=provider,namespace
    return final.result,nil
}
func PickApp(apps []core.AppChoice, kubeContext, namespace string, loadErr error, previous []string, usage PickerUsage, updates *update.Client, animateIntro bool, notice ...string) (PickerResult, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prepared, total := preparePickerApps(apps)
	model := newPickerModel(prepared, total, kubeContext, namespace, previous)
	model.allApps = apps
	model.introActive = animateIntro
	model.usage = usage
	model.updates.client = updates
	model.refreshContext = ctx
	model.initHistory()
	model.activity.busy = true
	model.activity.request = 1
	if len(notice) > 0 {
		model.note = notice[0]
	}
	if loadErr != nil {
		model.loadError = pickerErrorSummary(loadErr)
	}
	result, err := tea.NewProgram(model, tea.WithAltScreen()).Run()
	if final, ok := result.(pickerModel); ok {
		final.podMonitorState.stop()
		final.closePickerSelection()
	}
	if err != nil {
		return PickerResult{}, err
	}
	final := result.(pickerModel)
	final.result.KubeContext, final.result.Namespace = final.kubeContext, final.namespace
	return final.result, nil
}

func newPickerModel(apps []core.AppChoice, total int, kubeContext, namespace string, previous []string) pickerModel {
	model := pickerModel{apps: apps, allApps: apps, totalApps: total, kubeContext: kubeContext, namespace: namespace}
	previousSet := make(map[string]bool, len(previous))
	for _, name := range previous {
		previousSet[name] = true
	}
	for _, app := range apps {
		if previousSet[app.Name] && noLogsReason(app) == "" {
			if model.checked == nil {
				model.checked = make(map[string]bool)
			}
			model.checked[app.Name] = true
		}
	}
	return model
}
func (m pickerModel) Init() tea.Cmd {
    if m.external {
        var commands []tea.Cmd
        if m.externalInventory!=nil{commands=append(commands,func()tea.Msg{return externalInventoryTick{}})}
        if m.externalMonitorOnStart{commands=append(commands,func()tea.Msg{return externalStartMonitorMsg{}})}
        return tea.Batch(commands...)
    }
	if m.refreshContext == nil {
		return nil
	}
	commands := []tea.Cmd{m.pickerRefreshAfter(), loadNamespaceActivity(m.refreshContext, m.kubeContext, m.namespace, m.activity.request), m.updates.check(m.refreshContext)}
	if m.introActive {
		commands = append(commands, startupIntroCmd(0))
	}
	return tea.Batch(commands...)
}
func (m pickerModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if result, ok := message.(scaleResult); ok {
		cmd := m.finishScale(result)
		return m, cmd
	}
	if key, ok := message.(tea.KeyMsg); ok && m.scale != nil {
		return m.scaleKey(key)
	}
	if handled, cmd := m.updateHistory(message); handled {
		return m, cmd
	}
	if handled, cmd := m.terminal.update(message); handled {
		return m, cmd
	}
    if m.external {
        if handled,cmd:=m.updateExternalInventory(message);handled{return m,cmd}
        if handled,cmd:=m.updateExternalMonitor(message);handled{return m,cmd}
        if handled,cmd:=m.externalScopeMessage(message);handled{return m,cmd}
        if handled,cmd:=m.externalResourceMessage(message);handled{return m,cmd}
        if key,ok:=message.(tea.KeyMsg);ok&&m.scopeDialog!=nil{return m.externalScopeKey(key)}
        if key,ok:=message.(tea.KeyMsg);ok&&m.selection==nil{
            if m.externalResource!=nil&&!m.charts.open&&!m.helpVisible&&!m.showUpdate()&&(key.String()=="o"||key.String()=="O"){
                if m.index>=0&&m.index<len(m.apps){return m,m.openExternalResource(m.apps[m.index].Name,"")}
                return m,nil
            }
            if m.externalScope!=nil&&!m.charts.open&&!m.helpVisible&&!m.showUpdate(){
                if keyMatches(key,pickerKeys.context){return m,m.openExternalScope("cluster")}
                if keyMatches(key,pickerKeys.namespace){return m,m.openExternalScope("namespace")}
            }
            if keyMatches(key,pickerKeys.context,pickerKeys.namespace,pickerKeys.changes,pickerKeys.events,pickerKeys.timeline,pickerKeys.nodes,pickerKeys.run){
                m.note="This operation requires Kubernetes and is unavailable from Dynatrace logs."
                return m,nil
            }
            if m.charts.open { // Existing tailg F9 modal handles chart navigation.
            }else if keyMatches(key,pickerKeys.monitor){
                return m,m.toggleExternalMonitor()
            }else if keyMatches(key,pickerKeys.charts){
                if len(m.apps)==0{return m,nil}
                m.charts.page=chartPage{}
                m.charts.open=true
                m.charts.grid=true
                m.charts.metric=0
                if !m.monitorEnabled{return m,m.toggleExternalMonitor()}
                return m,nil
            }else if keyMatches(key,pickerKeys.refresh){
                if !m.monitorEnabled{return m,m.toggleExternalMonitor()}
                m.monitorBusy=true
                return m,m.readExternalMonitor()
            }
        }
    }
	if m.updates.receive(message) {
		if m.updates.restart {
			m.podMonitorState.stop()
			m.result.Action = PickerRestart
			return m, tea.Quit
		}
		return m, nil
	}
	if msg, ok := message.(tea.KeyMsg); ok && m.showUpdate() {
		if msg.String() == "ctrl+c" {
			m.podMonitorState.stop()
			m.result.Action = PickerQuit
			return m, tea.Quit
		}
		width, height := m.modalViewport()
		if width < 40 || height < 12 {
			if !m.updates.busy && (msg.String() == "esc" || msg.String() == "q") {
				m.updates.pending = false
				m.updates.client.Dismiss()
			}
			return m, nil
		}
		return m, m.updates.key(m.refreshContext, msg)
	}
	if handled, cmd := m.updatePickerSelectionMessage(message); handled {
		return m, cmd
	}
	if handled, cmd := m.updateNamespaceActivity(message); handled {
		return m, cmd
	}
	if handled, cmd := m.updateNodeDiagnostics(message); handled {
		return m, cmd
	}
	switch msg := message.(type) {
	case chartResult:
		m.charts.page.accept(msg)
		return m, nil
	case chartMetricsMsg:
		if msg.request != nil && msg.request == m.charts.page.request {
			m.charts.prom = msg.points
			m.charts.promStatus = "Prometheus"
			if msg.err != nil {
				m.charts.promStatus = "Prometheus unavailable"
			} else if len(msg.points) == 0 {
				m.charts.promStatus = "No Prometheus samples"
			}
		}
		return m, nil
	case cachedChartMsg:
		if msg.request != nil && msg.request == m.charts.page.request {
			m.charts.cached = msg.points
			m.charts.cacheReadError = msg.err != nil
		}
		return m, nil
	case chartCacheWriteMsg:
		if msg.scope == activityScope(m.kubeContext, m.namespace) {
			m.charts.cacheWriteError = msg.err != nil
		}
		return m, nil
	case terminalClosed:
		if msg.err != nil {
			m.note = "Terminal: " + pickerErrorSummary(msg.err)
			return m, nil
		}
		cmd := m.refreshPickerInventory()
		return m, cmd
	case startupIntroTick:
		if !m.introActive || msg.frame != m.introFrame {
			return m, nil
		}
		m.introFrame++
		if m.introFrame >= startupIntroFrames(m.width) {
			m.introActive = false
			return m, nil
		}
		return m, startupIntroCmd(m.introFrame)
	case deploymentToastExpiredMsg:
		m.expireDeploymentToast(msg)
		return m, nil
	case pickerRefreshTick:
		if m.refreshContext == nil || msg.scope != activityScope(m.kubeContext, m.namespace) || msg.request != m.inventoryRequest {
			return m, nil
		}
		// Keep the confirmation tied to the workload shown when it was opened.
		if m.confirmRun != nil {
			return m, m.pickerRefreshAfter()
		}
		return m, m.refreshPickerInventory()
	case pickerRefreshResult:
		if msg.scope != activityScope(m.kubeContext, m.namespace) || msg.request != m.inventoryRequest || !m.inventoryBusy {
			return m, nil
		}
		m.inventoryBusy = false
		var toastCmd, chartCmd tea.Cmd
		if m.confirmRun == nil {
			toastCmd = m.detectDeployments(msg.apps, msg.err)
			previous := m.chartApp()
			m.refreshApps(msg)
			if m.charts.open && previous != m.chartApp() {
				chartCmd = m.loadPickerPage()
			}
			if m.selection != nil && m.selection.pods != nil {
				m.selection.pods.refreshPods(msg)
			}
		}
		return m, tea.Batch(m.pickerRefreshAfter(), toastCmd, chartCmd)
	}

	// Preserve the prior counters for warning trends, then apply each pod's
	// activity history before aggregating the application's health.
	if msg, ok := message.(podHealthScanMsg); ok && m.monitorEnabled && msg.generation == m.monitorGeneration {
		previous := m.monitorPrevious
		_, cmd := m.podMonitorState.update(message, m.pickerMonitorRows(), m.kubeContext, m.namespace)
		m.monitorApps = make(map[string]podHealthDisplay, len(m.apps))
		for _, app := range m.apps {
			if podlessWorkload(app) {
				continue
			}
			m.monitorApps[app.Name] = appMonitorHistory(app, classifyAppHealth(app, msg.samples, previous), m.monitorHealth)
			if count := m.monitorApps[app.Name].sample.errors; count > 0 {
				at := msg.scannedAt
				if at.IsZero() {
					at = time.Now()
				}
				m.activity.tracker.Record(core.NamespaceChange{ID: fmt.Sprintf("log-errors/%s/%d", app.Name, at.UnixNano()), At: at, Object: m.activity.tracker.IncidentWorkloadObject(app.Name), Action: "Log errors observed", Detail: fmt.Sprintf("%d errors in the preceding minute across monitored pods of this displayed application; this observation does not establish when the issue began", count), Observed: true})
			}
		}
		m.recordPickerLogScan(msg)
		// Show the first sample automatically. Keep selection stable on later scans.
		if a := m.archive; a != nil && len(a.records) == 0 && m.retention > 0 && len(msg.samples) > 0 && msg.archiveErr == nil {
			if a.busy {
				a.refreshPending = true
			} else if !a.confirm {
				cmd = tea.Batch(cmd, m.loadHistory())
			}
		}
		return m, cmd
	}
	if result, ok := message.(namespaceMetricsResultMsg); ok {
		if m.monitorEnabled && result.generation == m.monitorGeneration &&
			result.scope == activityScope(m.kubeContext,m.namespace) {
			_,cmd := m.podMonitorState.update(message,m.pickerMonitorRows(),m.kubeContext,m.namespace)
			m.recordPickerMetrics(result)
			return m, tea.Batch(cmd, m.saveChartCache(result.at))
		}
	}
	if handled, cmd := m.podMonitorState.update(message, m.pickerMonitorRows(), m.kubeContext, m.namespace); handled {
		return m, cmd
	}
	if size, ok := message.(tea.WindowSizeMsg); ok {
		m.width = size.Width
		m.height = size.Height
		if m.introActive && (size.Width < startupIntroMinWidth || size.Height < startupIntroMinHeight) {
			m.introActive = false // Do not consume keys for an animation that cannot be displayed.
		}
		m.resizePickerSelectionInput()
		if m.confirmRun != nil && size.Width >= minCronJobModalWidth && size.Height >= minCronJobModalHeight {
			_, maxScroll := m.cronJobModalLayout(size.Width, size.Height)
			m.confirmRunScroll = min(m.confirmRunScroll, maxScroll)
		}
		return m, nil
	}
	if key, ok := message.(tea.KeyMsg); ok {
		if m.introActive {
			m.introActive = false
			if key.String() != "ctrl+c" {
				return m, nil // Any key dismisses the intro without triggering a picker action.
			}
		}
		if m.selection != nil {
			return m.updatePickerSelectionKey(key)
		}
		if m.confirmRun != nil {
			return m.updateCronJobModal(key)
		}
		if m.activity.view != "" {
			return m.updateNamespaceActivityKey(key)
		}
		if m.nodeDiag.open {
			return m.updateNodeDiagnosticKey(key)
		}
		if m.charts.open {
			return m.updatePickerChartsKey(key)
		}
		if m.helpVisible {
			return m.updatePickerHelp(key)
		}
		switch {
		case keyMatches(key, pickerKeys.history):
			if m.external {
				return m, nil
			}
			m.archive = &archiveView{}
			cmd := m.loadHistory()
			return m, cmd
		case keyMatches(key, pickerKeys.terminal):
			if m.external {
				return m, nil
			}
			m.note = ""
			cmd := m.terminal.open(m.refreshContext, m.kubeContext, m.namespace, m.width, m.height, m.pickerTerminalActions())
			return m, cmd
		case keyMatches(key, pickerKeys.help):
			m.helpVisible, m.helpScroll = true, 0
		case keyMatches(key, pickerKeys.changes, pickerKeys.events, pickerKeys.timeline):
			m.activity.view = "changes"
			if strings.EqualFold(key.String(), "e") {
				m.activity.view = "events"
			} else if strings.EqualFold(key.String(), "i") {
				m.activity.view = "timeline"
			}
			m.activity.selected = 0
			cmd := m.refreshNamespaceActivity()
			return m, cmd
		case keyMatches(key, pickerKeys.scale):
			if len(m.apps) > 0 {
				m.openScale(m.apps[m.index].Workload, key)
			}
			return m, nil
		case keyMatches(key, pickerKeys.nodes):
			if len(m.apps) > 0 && podlessWorkload(m.apps[m.index]) {
				target := m.apps[m.index].Workload
				cmd := m.describeResource(strings.ToLower(target.Kind), target.Name)
				return m, cmd
			}
			return m,m.openNodeDiagnostics()
		case keyMatches(key, pickerKeys.charts):
			cmd := m.openPickerCharts()
			return m, cmd
		case keyMatches(key, pickerKeys.quit):
			m.podMonitorState.stop()
			m.result.Action = PickerQuit
			return m, tea.Quit
		case keyMatches(key, pickerKeys.context):
			return m, m.openPickerSelection("context")
		case keyMatches(key, pickerKeys.namespace):
			return m, m.openPickerSelection("namespace")
		case keyMatches(key, pickerKeys.refresh):
			return m, m.refreshPickerInventory()
		case keyMatches(key, pickerKeys.run):
			if len(m.apps) > 0 && m.apps[m.index].CronJob != nil {
				app := m.apps[m.index]
				m.confirmRun = &app
				m.confirmRunFocused = false // Cancel is focused until explicitly changed.
				m.confirmRunScroll = 0
				m.note = ""
			} else {
				m.note = "Highlight a CronJob to run it on demand."
			}
		case keyMatches(key, pickerKeys.pods):
			if len(m.checked) > 0 {
				m.note = "Uncheck applications before choosing exact pods."
				return m, nil
			}
			return m, m.openPickerSelection("pods")
		case keyMatches(key, pickerKeys.monitor):
			return m, m.togglePickerMonitoring()
		case keyMatches(key, pickerKeys.mark):
			if len(m.apps) > 0 {
				if reason := noLogsReason(m.apps[m.index]); reason != "" {
					m.note = reason
					return m, nil
				}
				if m.checked == nil {
					m.checked = make(map[string]bool)
				}
				name := m.apps[m.index].Name
				if m.checked[name] {
					delete(m.checked, name)
				} else {
					m.checked[name] = true
				}
				m.note = ""
			}
		case keyMatches(key, pickerKeys.up):
			if len(m.apps) > 0 {
				m.index = max(0, m.index-1)
			}
		case keyMatches(key, pickerKeys.down):
			if len(m.apps) > 0 {
				m.index = min(len(m.apps)-1, m.index+1)
			}
		case keyMatches(key, pickerKeys.pageUp, pickerKeys.pageDown, pickerKeys.home, pickerKeys.end):
			step := max(1, m.height/2)
			switch {
			case keyMatches(key, pickerKeys.pageUp):
				m.index = max(0, m.index-step)
			case keyMatches(key, pickerKeys.pageDown):
				m.index = min(max(0, len(m.apps)-1), m.index+step)
			case keyMatches(key, pickerKeys.home):
				m.index = 0
			case keyMatches(key, pickerKeys.end):
				m.index = max(0, len(m.apps)-1)
			}
		case keyMatches(key, pickerKeys.open, pickerKeys.file):
			if len(m.apps) > 0 {
				selected := m.checkedChoices()
				marked := make([]string, 0, len(selected))
				for _, app := range selected {
					marked = append(marked, app.Name)
				}
				if len(selected) == 0 {
					selected = []core.AppChoice{m.apps[m.index]}
				}
				for _, app := range selected {
					if reason := noLogsReason(app); reason != "" {
						m.note = reason
						return m, nil
					}
				}
				m.result = PickerResult{Action: PickerOpenApp, App: selected[0], Apps: selected, Marked: marked, LogToFile: keyMatches(key, pickerKeys.file)}
				if m.result.LogToFile {
					m.result.CaptureFrom = time.Now()
				}
				m.podMonitorState.stop()
				return m, tea.Quit
			}
		}
	}
	return m, nil
}

func (m pickerModel) markedNames() []string {
	var names []string
	for _, app := range m.checkedChoices() {
		names = append(names, app.Name)
	}
	return names
}

func (m pickerModel) checkedChoices() []core.AppChoice {
	var selected []core.AppChoice
	for _, app := range m.apps {
		if m.checked[app.Name] {
			selected = append(selected, app)
		}
	}
	return selected
}

const pickerAppWidth = 36

func (m pickerModel) View() string {
	if m.archive != nil {
		return m.historyView()
	}
	if m.terminal.session != nil {
		w, h := m.modalViewport()
		m.height = max(1, h/3)
		return m.terminal.view(m.pickerScreen(), w, h)
	}
	background := m.overlayDeploymentToasts(m.pickerView())
	if m.scale != nil {
		width, height := m.modalViewport()
		dialog, _ := m.scaleView()
		return overlayModal(background, dialog, width, height)
	}
	if m.scopeDialog!=nil{
		width,height:=m.modalViewport()
		return overlayModal(background,m.externalScopeView(width,height),width,height)
	}
	if m.introActive && !m.showUpdate() {
		background = m.startupIntroView()
	}
	if m.showUpdate() {
		width, height := m.modalViewport()
		return overlayModal(background, m.updates.view(width, height), width, height)
	}
	if m.selection != nil {
		width, height := m.modalViewport()
		return overlayModal(background, m.pickerSelectionView(), width, height)
	}
	if m.helpVisible {
		width, height := m.modalViewport()
		dialog, _ := m.pickerHelpModal()
		return overlayModal(background, dialog, width, height)
	}
	if m.activity.view != "" {
		width, height := m.modalViewport()
		dialog, _ := m.namespaceActivityModal()
		return overlayModal(background, dialog, width, height)
	}
	if m.nodeDiag.open {
		width, height := m.modalViewport()
		dialog, _ := m.nodeDiagnosticModal()
		return overlayModal(background, dialog, width, height)
	}
	if m.charts.open {
		width,height:=m.modalViewport()
		return overlayModal(background,m.pickerChartsModal(),width,height)
	}
	if m.confirmRun == nil {
		return background
	}
	width, height := m.modalViewport()
	dialog, _ := m.cronJobModalLayout(width, height)
	return overlayModal(background, dialog, width, height)
}

func (m pickerModel) showUpdate() bool {
	return m.scale == nil && m.archive == nil && m.terminal.session == nil && !m.introActive && m.updates.pending && m.selection == nil && !m.helpVisible && m.activity.view == "" && !m.nodeDiag.open && !m.charts.open && m.confirmRun == nil
}

func (m pickerModel) pickerView() string {
	return m.pickerScreen()
}

// kubectl may emit repeated discovery cache errors before its useful final
// message. Show that final line so the picker stays readable during recovery.
func pickerErrorSummary(err error) string {
	lines := strings.Split(strings.TrimSpace(err.Error()), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func preparePickerApps(apps []core.AppChoice) ([]core.AppChoice, int) {
	return preparePickerAppsWithFocus(apps, "")
}

// Keep the focused controller visible when its first pod appears, even if
// its original rollout predates the newest applications in this namespace.
func preparePickerAppsWithFocus(apps []core.AppChoice, uid string) ([]core.AppChoice, int) {
	total := len(apps)
	prepared := append([]core.AppChoice(nil), apps...)
	sort.SliceStable(prepared, func(i, j int) bool {
		if (prepared[i].CronJob != nil) != (prepared[j].CronJob != nil) {
			return prepared[i].CronJob == nil
		}
		if prepared[i].CronJob != nil {
			return strings.ToLower(prepared[i].Name) < strings.ToLower(prepared[j].Name)
		}
		if podlessWorkload(prepared[i]) != podlessWorkload(prepared[j]) {
			return !podlessWorkload(prepared[i])
		}
		iTime := prepared[i].DeployedAt
		jTime := prepared[j].DeployedAt
		if iTime.IsZero() != jTime.IsZero() {
			return !iTime.IsZero()
		}
		if !iTime.Equal(jTime) {
			return iTime.After(jTime)
		}
		return strings.ToLower(prepared[i].Name) < strings.ToLower(prepared[j].Name)
	})
	visible := make([]core.AppChoice, 0, len(prepared))
	appCount := 0
	for _, app := range prepared {
		focused := uid != "" && app.Workload != nil && app.Workload.UID == uid
		if app.CronJob != nil || podlessWorkload(app) || appCount < maxPickerApps || focused {
			visible = append(visible, app)
		}
		if app.CronJob == nil && !podlessWorkload(app) {
			appCount++
		}
	}
	return visible, total
}

func truncatePickerCell(value string, width int) string {
	if width <= 0 || lipgloss.Width(value) <= width {
		return value
	}
	if width == 1 {
		return "…"
	}
	runes := []rune(value)
	for len(runes) > 0 && lipgloss.Width(string(runes)) > width-1 {
		runes = runes[:len(runes)-1]
	}
	return string(runes) + "…"
}

func formatPickerAge(now, value time.Time) string {
	if value.IsZero() {
		return "-"
	}
	age := now.Sub(value)
	if age < 0 {
		return value.Local().Format("Jan 02")
	}
	switch {
	case age < time.Minute:
		return "now"
	case age < time.Hour:
		return fmt.Sprintf("%dm ago", int(age/time.Minute))
	case age < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(age/time.Hour))
	case age < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(age/(24*time.Hour)))
	default:
		return value.Local().Format("Jan 02")
	}
}

func valueOrDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}
