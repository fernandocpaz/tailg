package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	xterm "github.com/charmbracelet/x/term"
	"github.com/fernandocpaz/tailg/internal/ai"
	"github.com/fernandocpaz/tailg/internal/bundle"
	"github.com/fernandocpaz/tailg/internal/core"
	"github.com/fernandocpaz/tailg/internal/kube"
	"github.com/fernandocpaz/tailg/internal/platform"
	"github.com/fernandocpaz/tailg/internal/theme"
	"github.com/fernandocpaz/tailg/internal/tui"
)

func Run(ctx context.Context, options Options, stdin io.Reader, stdout, stderr io.Writer) (code int) {
	if options.LogFile != "" && (options.Target == "" || options.Status || options.Versions || options.Network ||
		options.DumpRequested || options.DeploymentDump || options.SplitPanes || options.TileWindows) {
		fmt.Fprintln(stderr, "--file requires an explicit log target in a single terminal view")
		return 2
	}
	if err := theme.Validate(options.Theme); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if options.BufferLines <= 0 {
		fmt.Fprintln(stderr, "--buffer-lines must be greater than zero")
		return 2
	}
	if options.Namespace != "" && options.LegacyNamespace != "" {
		fmt.Fprintln(stderr, "specify the namespace either positionally or with --namespace, not both")
		return 2
	}
	if options.Namespace == "" {
		options.Namespace = options.LegacyNamespace
	}
	if len(options.VersionNamespaces) > 1 && !options.Versions {
		fmt.Fprintln(stderr, "--namespace may be repeated only with --versions")
		return 2
	}
	if len(options.VersionNamespaces) > 1 && len(options.VersionContexts) > 1 {
		fmt.Fprintln(stderr, "compare multiple namespaces in one context, or multiple contexts in one namespace; do not repeat both flags")
		return 2
	}
	if options.Network {
		if err := validateNetworkOptions(options); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	if options.Since != "" {
		// A time filter must not turn a bounded live startup into an
		// unlimited download. --tail=-1 remains available explicitly.
		options.Since = core.NormalizeSince(options.Since)
	}
	if options.Container == "" {
		options.Container = ".*"
	}
	if options.Target == "*" {
		fmt.Fprintln(stderr, "the '*' picker target was removed; run tailg with no target to open the application picker")
		return 2
	}
	// Child panes inherit an explicitly supplied scope. A picker selection,
	// however, must derive a fresh scope on every iteration.
	traceScopeInherited := len(options.TracePods) > 0 || len(options.TraceSelectors) > 0
	containerPattern, err := regexp.Compile(options.Container)
	if err != nil {
		fmt.Fprintln(stderr, "Invalid regex:", err)
		return 1
	}
	includePatterns, err := core.CompilePatterns(options.Include)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	excludePatterns, err := core.CompilePatterns(options.Exclude)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var defaultExcludes []*regexp.Regexp
	if !options.NoDefaultExclude {
		defaultExcludes, err = core.CompilePatterns(core.DefaultExcludePatterns)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	formatter := core.Formatter{Include: includePatterns, Exclude: excludePatterns, DefaultExclude: defaultExcludes, Color: !options.NoColor, Detail: options.Detail}
	aiConfig, aiErr := ai.EnvConfig(options.AIRepos)
	aiProblem := ""
	if aiErr != nil { aiProblem=aiErr.Error() }
	var aiClient *ai.Client
	if aiProblem=="" && aiConfig.APIKey != "" && aiConfig.Model != "" {
		aiClient, aiErr = ai.New(aiConfig)
		if aiErr != nil { aiProblem=aiErr.Error() }
	}
	if _, err := exec.LookPath("kubectl"); err != nil {
		fmt.Fprintln(stderr, "kubectl was not found in PATH.")
		return 1
	}
	if !options.NoColor && !(options.Network && options.NetworkOutput != "") {
		if palette, ok := theme.Detect(options.Theme, stdin, stdout); ok {
			formatter.ColorCodes = palette.LogColors(lipgloss.ColorProfile())
			tui.ApplyPalette(palette)
			kube.ApplyPalette(palette)
		}
	}
	runner := kube.NewRunner(options.Namespace, options.Context)
	if options.Network {
		return runNetwork(ctx, runner, options, stdin, stdout, stderr)
	}
	updates := startupUpdates(ctx, options, stdin, stdout)
	if options.Versions {
		if options.Status {
			fmt.Fprintln(stderr, "use either --versions or --status, not both")
			return 2
		}
		if options.Target != "" {
			fmt.Fprintln(stderr, "--versions scans a namespace and cannot be combined with a target")
			return 2
		}
		if len(options.VersionContexts) > 1 {
			return kube.RunVersionComparison(ctx, options.VersionContexts, options.Namespace, stdout)
		}
		if len(options.VersionNamespaces) > 1 {
			return kube.RunNamespaceVersionComparison(ctx, options.Context, options.VersionNamespaces, stdout)
		}
		namespace := options.Namespace
		if namespace == "" {
			_, namespace, err = runner.CurrentContext(ctx)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
		}
		runner.Namespace = namespace
		return runner.RunVersions(ctx, namespace, stdout)
	}
	if options.Status {
		if options.Target != "" {
			fmt.Fprintln(stderr, "--status scans a namespace and cannot be combined with a target")
			return 2
		}
		namespace := options.Namespace
		if namespace == "" {
			_, namespace, err = runner.CurrentContext(ctx)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
		}
		decorated, statusWidth := terminalPresentation(stdout)
		statusOptions := kube.StatusOptions{
			Lookback: options.StatusLookback, Interval: options.StatusInterval, Timeout: options.StatusTimeout, Output: stdout,
			Decorated: decorated, Color: decorated && !options.NoColor, Width: statusWidth,
		}
		if interactive(stdin) {
			statusOptions.Input = stdin
			statusOptions.OpenRecentErrors = func(errors []kube.StatusErrorSelection) error {
				selected, ok, pickErr := tui.PickStatusError(errors)
				if pickErr != nil || !ok {
					return pickErr
				}
				return openStatusErrorLogs(ctx, options, namespace, selected, stdin, stdout, stderr)
			}
			if runtime.GOOS == "windows" {
				statusOptions.OpenConsoles = func(pods []string) error {
					if err := prepareSharedFilter(&options); err != nil {
						return err
					}
					_, _, err := platform.LaunchTiledWindows(pods, childArgs(options, namespace))
					return err
				}
			}
			if _, gitErr := exec.LookPath("git"); gitErr == nil {
				statusOptions.ExamineRepos = func(workloads []string) error { return examineRepositories(workloads, namespace, stdin, stdout) }
			}
		}
		return runner.RunStatus(ctx, namespace, statusOptions)
	}

	effectiveContext := options.Context
	resolvedContext, contextNamespace, contextErr := runner.CurrentContext(ctx)
	if contextErr != nil {
		fmt.Fprintln(stderr, contextErr)
		return 1
	}
	if effectiveContext == "" {
		effectiveContext = resolvedContext
	}

	pickerMode := usesAppPicker(options)
	decorated, _ := terminalPresentation(stdout)
	playIntro := pickerMode && !options.NoIntro && interactive(stdin) && decorated
	namespaceMode := options.Target == "" && options.Namespace != ""
	pickerLoop := pickerMode && options.LiveFilter && !options.NoFollow && !options.SplitPanes && !options.TileWindows
	var usage pickerUsage
	if pickerMode {
		usage = loadPickerUsage()
	}
	effectiveNamespace := options.Namespace
	if pickerMode {
		effectiveNamespace = contextNamespace
		runner.Context = effectiveContext
		runner.Namespace = effectiveNamespace
	}
	var markedApps []string
	var pickerNotice string
	autoSplitSelection := false

pickAgain:
	resolvedTarget := "pod/*"
	logFile := options.LogFile
	var captureFrom time.Time
	var selectedPods, selectedSelectors []string
	if !namespaceMode {
		if pickerMode {
			apps, appsErr := runner.Apps(ctx)
			selection, selectErr := tui.PickApp(apps, effectiveContext, effectiveNamespace, appsErr, markedApps, tui.PickerUsage{Contexts: usage.Contexts, Namespaces: usage.Namespaces}, updates, playIntro, pickerNotice)
			playIntro = false
			pickerNotice = ""
			if selectErr != nil {
				fmt.Fprintln(stderr, selectErr)
				return 1
			}
			effectiveContext, effectiveNamespace = selection.KubeContext, selection.Namespace
			runner = kube.NewRunner(effectiveNamespace, effectiveContext)
			options.Context = effectiveContext
			switch selection.Action {
			case tui.PickerRestart:
				return RestartExitCode
			case tui.PickerQuit:
				return 0
			case tui.PickerRunCronJob:
				markedApps = selection.Marked
				pickerNotice = runPickerCronJob(ctx, runner, effectiveContext, effectiveNamespace, selection.App)
				goto pickAgain
			}
			markedApps = selection.Marked
			autoSplitSelection = pickerSelectionOpensPanes(selection, runtime.GOOS)
			selectedPods, selectedSelectors, resolvedTarget = pickerSelectionScope(selection)
			if selection.LogToFile {
				captureFrom = selection.CaptureFrom
				logFile = pickerLogFilename(selection, captureFrom)
			}
		} else if strings.ContainsAny(options.Target, "*?[") || strings.Contains(options.Target, ",") {
			selectedPods, selectedSelectors, effectiveNamespace, err = runner.MatchApps(ctx, options.Target)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			if len(selectedPods) > 0 {
				resolvedTarget = "pod/" + selectedPods[0]
			}
		} else {
			resolvedTarget, err = runner.ResolveTarget(ctx, options.Target)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
		}
	}
	runner.Namespace = effectiveNamespace
	selector := options.Selector
	if selector == "" && len(selectedPods) == 0 && len(selectedSelectors) == 0 && resolvedTarget != "pod/*" {
		selector, err = runner.SelectorForResource(ctx, resolvedTarget)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	followPods := append([]string(nil), selectedPods...)
	if len(followPods) == 0 && strings.HasPrefix(resolvedTarget, "pod/") && resolvedTarget != "pod/*" {
		followPods = []string{strings.TrimPrefix(resolvedTarget, "pod/")}
	}
	podFollower := runner.FollowPods(followPods)
	inventoryProvider := func(callCtx context.Context) ([]core.InventoryItem, error) {
		var items []core.InventoryItem
		var inventoryErr error
		switch {
		case options.NoFollow && len(followPods) > 0:
			items, inventoryErr = selectedInventory(callCtx, runner, followPods, selectedSelectors)
		case len(followPods) > 0 || len(selectedSelectors) > 0:
			podItems, podErr := podFollower.Inventory(callCtx)
			selectorItems, selectorErr := runner.InventoryForSelectors(callCtx, selectedSelectors)
			items = mergeInventory(podItems, selectorItems)
			if len(items) == 0 {
				inventoryErr = errors.Join(podErr, selectorErr)
			}
		default:
			items, inventoryErr = runner.Inventory(callCtx, resolvedTarget, selector)
		}
		if inventoryErr != nil {
			return nil, inventoryErr
		}
		return filterInventory(items, containerPattern), nil
	}
	items, err := inventoryProvider(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	wantsBundle := options.DumpRequested || options.DeploymentDump
	if len(items) == 0 && !wantsBundle {
		fmt.Fprintln(stderr, "No matching pods/containers found.")
		return 1
	}
	if pickerMode && len(items) > 0 {
		usage.record(effectiveContext, effectiveNamespace)
	}
	// A child pane displays one pod, but trace lookup must retain the scope
	// selected by its parent. Prefer an explicitly propagated scope, then keep
	// selectors for rollout-backed targets so a later lookup sees new pods.
	tracePods, traceSelectors := deriveTraceScope(options, selectedPods, selectedSelectors, selector, resolvedTarget, items, traceScopeInherited)
	options.TracePods = uniqueStrings(tracePods)
	options.TraceSelectors = uniqueStrings(traceSelectors)
	traceInventoryProvider := func(traceCtx context.Context) ([]core.InventoryItem, error) {
		if !traceScopeInherited {
			// Local searches follow the current live sources after a pod swap.
			return inventoryProvider(traceCtx)
		}
		var scoped []core.InventoryItem
		var scopeErr error
		if len(options.TracePods) > 0 || len(options.TraceSelectors) > 0 {
			scoped, scopeErr = selectedInventory(traceCtx, runner, options.TracePods, options.TraceSelectors)
		} else {
			scoped, scopeErr = inventoryProvider(traceCtx)
		}
		if scopeErr != nil {
			return nil, scopeErr
		}
		return filterInventory(scoped, containerPattern), nil
	}
	if wantsBundle {
		directory := options.DumpDirectory
		deployment := options.DeploymentDump
		if deployment {
			directory = options.DeploymentDumpPath
		}
		output, generateErr := bundle.Generate(ctx, runner, bundle.Options{Directory: directory, Deployment: deployment, Target: resolvedTarget, Selector: selector, Items: items, Since: options.Since, Tail: options.Tail})
		if generateErr != nil {
			fmt.Fprintln(stderr, generateErr)
			return 1
		}
		fmt.Fprintln(stdout, "Troubleshooting bundle written to", output)
		return 0
	}
	if namespaceMode {
		pods := core.UniquePods(items)
		if err := prepareSharedFilter(&options); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if options.TileWindows {
			opened, tiled, launchErr := platform.LaunchTiledWindows(pods, childArgs(options, effectiveNamespace))
			if launchErr != nil {
				fmt.Fprintln(stderr, launchErr)
				return 1
			}
			fmt.Fprintf(stdout, "Opened %d Windows Terminal windows; tiled %d.\n", opened, tiled)
		} else {
			if launchErr := platform.LaunchTabs(pods, childArgs(options, effectiveNamespace)); launchErr != nil {
				fmt.Fprintln(stderr, launchErr)
				return 1
			}
			fmt.Fprintf(stdout, "Opened %d Windows Terminal tabs for namespace %q.\n", len(pods), effectiveNamespace)
		}
		return 0
	}
	showPod := len(core.UniquePods(items)) > 1
	if options.ShowPod != nil {
		showPod = *options.ShowPod
	}
	formatter.ShowPod = showPod
	if options.TileWindows && captureFrom.IsZero() {
		if err := prepareSharedFilter(&options); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		opened, tiled, launchErr := platform.LaunchTiledWindows(core.UniquePods(items), childArgs(options, effectiveNamespace))
		if launchErr != nil {
			fmt.Fprintln(stderr, launchErr)
			return 1
		}
		fmt.Fprintf(stdout, "Opened %d Windows Terminal windows; tiled %d.\n", opened, tiled)
		return 0
	}
	if captureFrom.IsZero() && (options.SplitPanes || autoSplitSelection) && len(core.UniquePods(items)) > 1 {
		if err := prepareSharedFilter(&options); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if launchErr := platform.LaunchSplitPanes(core.UniquePods(items), childArgs(options, effectiveNamespace)); launchErr != nil {
			fmt.Fprintln(stderr, launchErr)
			return 1
		}
		fmt.Fprintf(stdout, "Opened Windows Terminal panes for %d pods.\n", len(core.UniquePods(items)))
		return 0
	}
	if logFile != "" {
		logFile, err = filepath.Abs(logFile)
		if err != nil {
			fmt.Fprintf(stderr, "resolve log file: %v\n", err)
			return 1
		}
	}
	captureLogs, closeCapture, openErr := openLogCapture(logFile, effectiveContext, valueOr(effectiveNamespace, contextNamespace), captureFrom)
	if openErr != nil {
		fmt.Fprintf(stderr, "open log file: %v\n", openErr)
		return 1
	}
	defer func(closeCapture func() error) {
		if closeErr := closeCapture(); closeErr != nil {
			fmt.Fprintf(stderr, "close log file: %v\n", closeErr)
			code = 1
		}
	}(closeCapture)
	if options.NoFollow {
		return snapshot(ctx, runner, items, options, formatter, captureLogs, stdout, stderr)
	}
	if !options.LiveFilter {
		return followPlain(ctx, runner, items, inventoryProvider, options, formatter, captureLogs, stdout, stderr)
	}
	title := logTitle(items, effectiveNamespace, effectiveContext, resolvedTarget)
	if logFile != "" {
		title += " | Recording: " + logFile
	}
	err = tui.Run(ctx, tui.Config{
		Updates: updates, AI: aiClient, AISettings: aiConfig, AIProblem: aiProblem, Title: title,
		Namespace: valueOr(effectiveNamespace, contextNamespace), KubeContext: effectiveContext, KubectlTerminal: true,
		Target: resolvedTarget, Items: items, Formatter: formatter, HeartbeatWindow: options.HeartbeatWindow,
		RefreshInterval: options.RefreshInterval, BufferLines: options.BufferLines, FilterFile: options.FilterFile, Version: BuildDescription(),
		CaptureLogs: captureLogs, RecordingPath: logFile,
		Stream: func(streamCtx context.Context, item core.InventoryItem, cursor *core.LogCursor, events chan<- core.LogEvent) error {
			visible := func(message string) bool {
				return len(formatter.Format(item.Pod, item.Container, message, true)) > 0
			}
			return runner.Stream(streamCtx, item, kube.LogOptions{
				Since: options.Since, Tail: options.Tail, Follow: true, Cursor: cursor,
				// Keep filtered startup bounded; full history stays searchable.
				Visible: visible, InitialScanLimit: min(options.BufferLines, max(options.Tail, 2_000)),
			}, events)
		}, Inventory: inventoryProvider,
		SearchRecords: func(searchCtx context.Context, query string) ([]core.LogRecord, error) {
			current, inventoryErr := inventoryProvider(searchCtx)
			if inventoryErr != nil {
				return nil, inventoryErr
			}
			searchLimit := options.Tail
			if searchLimit < 0 || searchLimit > options.BufferLines {
				searchLimit = options.BufferLines
			}
			return runner.CompleteRecords(searchCtx, current, options.Since, formatter, query, searchLimit)
		}, Trace: func(traceCtx context.Context, traceID string) ([]core.LogRecord, error) {
			current, inventoryErr := traceInventoryProvider(traceCtx)
			if len(current) == 0 && inventoryErr != nil {
				return nil, inventoryErr
			}
			records, traceErr := runner.CompleteTrace(traceCtx, current, options.Since, formatter, traceID, options.BufferLines)
			return records, errors.Join(inventoryErr, traceErr)
		}, ChartLogs: kube.NewRunner(valueOr(effectiveNamespace, contextNamespace), effectiveContext).ChartLogs,
		ErrorLogs: runner.PodErrorLogs, LogDetails: runner.LogDetails, ExplainReplicas: runner.ExplainReplicas, MappedResources: runner.MappedResources, ResourceDetail: runner.ResourceDetail})
	if closeErr := closeCapture(); closeErr != nil {
		fmt.Fprintf(stderr, "close log file: %v\n", closeErr)
		return 1
	}
	if pickerLoop && logFile != "" {
		pickerNotice = "Saved log file: " + logFile
	}
	if errors.Is(err, tui.ErrRestart) {
		return RestartExitCode
	}
	if errors.Is(err, tui.ErrUpdateQuit) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if pickerLoop {
		runner.Namespace = effectiveNamespace
		goto pickAgain
	}
	return 0
}

// Multi-selection in the interactive picker maps naturally to one pane per
// resolved pod. The existing pane launcher uses Windows Terminal; on other
// platforms the selected streams remain combined in the live view.
func pickerSelectionOpensPanes(selection tui.PickerResult, goos string) bool {
	if goos != "windows" || selection.LogToFile {
		return false
	}
	if len(uniqueStrings(selection.Pods)) > 1 {
		return true
	}
	return len(selection.Apps) > 1
}

// App selections follow selectors across rollouts; exact pod selections keep
// initial pod names. Live inventory follows verified replacements for those pods.
func pickerSelectionScope(selection tui.PickerResult) (pods, selectors []string, target string) {
	if len(selection.Pods) > 0 {
		pods = uniqueStrings(selection.Pods)
		if len(pods) == 1 {
			return pods, nil, "pod/" + pods[0]
		}
		return pods, nil, fmt.Sprintf("%d selected pods", len(pods))
	}
	for _, app := range selection.Apps {
		if app.Selector != "" {
			selectors = append(selectors, app.Selector)
		} else {
			pods = append(pods, app.Pods...)
		}
	}
	pods, selectors = uniqueStrings(pods), uniqueStrings(selectors)
	if len(selection.Apps) > 1 {
		return pods, selectors, fmt.Sprintf("%d selected apps", len(selection.Apps))
	}
	if len(pods) > 0 {
		return pods, selectors, "pod/" + pods[0]
	}
	return pods, selectors, "pod/*"
}

func openStatusErrorLogs(ctx context.Context, base Options, namespace string, selected kube.StatusErrorSelection, stdin io.Reader, stdout, stderr io.Writer) error {
	if strings.TrimSpace(selected.Pod) == "" {
		return fmt.Errorf("selected error has no pod source")
	}
	logOptions := base
	logOptions.Status = false
	logOptions.Versions = false
	logOptions.Target = "pod/" + selected.Pod
	logOptions.Namespace = namespace
	logOptions.LegacyNamespace = ""
	logOptions.Selector = ""
	logOptions.SplitPanes = false
	logOptions.TileWindows = false
	logOptions.NoFollow = false
	logOptions.LiveFilter = true
	logOptions.DumpRequested = false
	logOptions.DumpDirectory = ""
	logOptions.DeploymentDump = false
	logOptions.DeploymentDumpPath = ""
	logOptions.TracePods = nil
	logOptions.TraceSelectors = nil
	logOptions.Include = nil
	logOptions.TailSet = false
	lookback := base.StatusLookback
	if lookback <= 0 {
		lookback = core.DefaultStatusLookback
	}
	logOptions.Since = fmt.Sprintf("%dm", max(int64(1), int64(lookback/time.Minute)))
	if strings.TrimSpace(selected.Container) != "" {
		logOptions.Container = "^" + regexp.QuoteMeta(selected.Container) + "$"
	}

	query := strings.TrimSpace(selected.SearchTerm)
	if query == "" {
		query = strings.TrimSpace(selected.Summary)
	}
	var filterFile string
	if query != "" {
		filterFile = filepath.Join(os.TempDir(), fmt.Sprintf("tailg-status-error-%d-%d.txt", os.Getpid(), time.Now().UnixNano()))
		if err := tui.InitializeSharedFilterWithText(filterFile, query); err != nil {
			return err
		}
		logOptions.FilterFile = filterFile
		defer func() {
			_ = os.Remove(filterFile)
			_ = os.Remove(filterFile + ".mode")
			_ = os.Remove(filterFile + ".lock")
			_ = os.Remove(filterFile + ".mode.lock")
		}()
	}

	if code := Run(ctx, logOptions, stdin, stdout, stderr); code != 0 {
		return fmt.Errorf("log view exited with status %d", code)
	}
	return nil
}

func usesAppPicker(options Options) bool {
	return options.Target == "" && options.Namespace == ""
}

func selectedInventory(ctx context.Context, runner kube.Runner, pods, selectors []string) ([]core.InventoryItem, error) {
	podItems, podErr := runner.InventoryForPods(ctx, pods)
	selectorItems, selectorErr := runner.InventoryForSelectors(ctx, selectors)
	seen := map[string]bool{}
	var result []core.InventoryItem
	for _, item := range append(podItems, selectorItems...) {
		if !seen[item.Key()] {
			seen[item.Key()] = true
			result = append(result, item)
		}
	}
	// Keep watching healthy selections if another pinned pod was deleted in a
	// rollout, or one selected application is temporarily unavailable.
	if len(result) > 0 {
		return result, nil
	}
	return result, errors.Join(podErr, selectorErr)
}

func mergeInventory(groups ...[]core.InventoryItem) []core.InventoryItem {
	seen := map[string]bool{}
	var result []core.InventoryItem
	for _, items := range groups {
		for _, item := range items {
			if !seen[item.Key()] {
				seen[item.Key()] = true
				result = append(result, item)
			}
		}
	}
	return result
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}

func deriveTraceScope(options Options, selectedPods, selectedSelectors []string, selector, resolvedTarget string, items []core.InventoryItem, inherited bool) ([]string, []string) {
	if inherited {
		return append([]string(nil), options.TracePods...), append([]string(nil), options.TraceSelectors...)
	}
	switch {
	case len(selectedPods) > 0 || len(selectedSelectors) > 0:
		return append([]string(nil), selectedPods...), append([]string(nil), selectedSelectors...)
	case strings.HasPrefix(resolvedTarget, "pod/") && resolvedTarget != "pod/*":
		return []string{strings.TrimPrefix(resolvedTarget, "pod/")}, nil
	case selector != "":
		return nil, []string{selector}
	default:
		// Namespace mode has no selector to persist. Its initial inventory is
		// the best available scope and is intentionally carried into children.
		return core.UniquePods(items), nil
	}
}

func filterInventory(items []core.InventoryItem, pattern *regexp.Regexp) []core.InventoryItem {
	var result []core.InventoryItem
	for _, item := range items {
		if pattern.MatchString(item.Container) {
			result = append(result, item)
		}
	}
	return result
}
func snapshot(ctx context.Context, runner kube.Runner, items []core.InventoryItem, options Options, formatter core.Formatter, captureLogs func([][]core.LogRecord) error, stdout, stderr io.Writer) int {
	exit := 0
	for _, item := range items {
		events, err := runner.Snapshot(ctx, item, kube.LogOptions{Since: options.Since, Tail: options.Tail})
		if err != nil {
			fmt.Fprintln(stderr, err)
			exit = 1
			continue
		}
		for _, event := range events {
			if err := writePlainLog(stdout, captureLogs, formatter, event); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
		}
	}
	return exit
}
func followPlain(ctx context.Context, runner kube.Runner, items []core.InventoryItem, inventory func(context.Context) ([]core.InventoryItem, error), options Options, formatter core.Formatter, captureLogs func([][]core.LogRecord) error, stdout, stderr io.Writer) int {
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := make(chan core.LogEvent, 1024)
	go core.FollowStreams(streamCtx, core.StreamConfig{
		Items: items, Inventory: inventory, RefreshInterval: options.RefreshInterval,
		Stream: func(ctx context.Context, item core.InventoryItem, cursor *core.LogCursor, output chan<- core.LogEvent) error {
			return runner.Stream(ctx, item, kube.LogOptions{Since: options.Since, Tail: options.Tail, Follow: true, Cursor: cursor}, output)
		},
	}, events)
	for event := range events {
		if event.Closed && event.Err != nil {
			fmt.Fprintln(stderr, event.Err)
		}
		if event.Started || event.Closed || event.Replayed {
			continue
		}
		if err := writePlainLog(stdout, captureLogs, formatter, event); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	return 0
}

func writePlainLog(stdout io.Writer, captureLogs func([][]core.LogRecord) error, formatter core.Formatter, event core.LogEvent) error {
	lines := formatter.Format(event.Pod, event.Container, event.Message, false)
	if captureLogs != nil && len(lines) > 0 {
		fields := core.ParseLogFields(event)
		records := make([]core.LogRecord, len(lines))
		for index, line := range lines {
			records[index] = core.LogRecord{Event: event, Text: line, Fields: fields}
		}
		if err := captureLogs([][]core.LogRecord{records}); err != nil {
			return err
		}
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(stdout, line); err != nil {
			return err
		}
	}
	return nil
}

func logTitle(items []core.InventoryItem, namespace, kubeContext, target string) string {
	services := core.ServiceNames(items)
	serviceKey := "service"
	if len(services) != 1 {
		serviceKey = "services"
	}
	podLabel := "0 pods"
	pods := core.UniquePods(items)
	if len(pods) == 1 {
		podLabel = pods[0]
	} else if len(pods) > 1 {
		podLabel = fmt.Sprintf("%d pods", len(pods))
	}
	contextLabel := ""
	if kubeContext != "" {
		contextLabel = " | context=" + kubeContext
	}
	return fmt.Sprintf("tailg | %s=%s | target=%s | pod=%s | namespace=%s%s", serviceKey, valueOr(strings.Join(services, ","), "unknown"), target, podLabel, valueOr(namespace, "default"), contextLabel)
}
func prepareSharedFilter(options *Options) error {
	if !options.LiveFilter || options.FilterFile != "" {
		return nil
	}
	file := filepath.Join(os.TempDir(), fmt.Sprintf("tailg-filter-%d-%d.txt", os.Getpid(), time.Now().Unix()))
	if err := tui.InitializeSharedFilter(file); err != nil {
		return err
	}
	options.FilterFile = file
	return nil
}
func childArgs(options Options, namespace string) func(string) []string {
	return func(pod string) []string {
		executable, _ := os.Executable()
		args := []string{executable, "pod/" + pod}
		if namespace != "" {
			args = append(args, namespace)
		}
		args = append(args, "--no-update-check")
		if options.Context != "" {
			args = append(args, "--context", options.Context)
		}
		if options.Container != ".*" && options.Container != "" {
			args = append(args, "--container", options.Container)
		}
		if options.Detail {
			args = append(args, "--detail")
		}
		if options.Tail != core.DefaultTailLines {
			args = append(args, "--tail", fmt.Sprint(options.Tail))
		}
		if options.BufferLines > 0 && options.BufferLines != core.DefaultBufferLines {
			args = append(args, "--buffer-lines", fmt.Sprint(options.BufferLines))
		}
		if options.Since != "" {
			args = append(args, "--since", options.Since)
		}
		if options.HeartbeatWindow != core.DefaultHeartbeatWindow {
			args = append(args, "--heartbeat-window", options.HeartbeatWindow.String())
		}
		if options.RefreshInterval > 0 && options.RefreshInterval != 2*time.Second {
			args = append(args, "--refresh-seconds", fmt.Sprint(int(options.RefreshInterval/time.Second)))
		}
		for _, value := range options.Include {
			args = append(args, "--include", value)
		}
		for _, path := range options.AIRepos {
			args = append(args, "--ai-repo", path)
		}
		if options.NoDefaultExclude {
			args = append(args, "--no-default-exclude")
		}
		for _, value := range options.Exclude {
			args = append(args, "--exclude", value)
		}
		if options.ShowPod != nil {
			if *options.ShowPod {
				args = append(args, "--show-pod")
			} else {
				args = append(args, "--no-show-pod")
			}
		}
		if !options.LiveFilter {
			args = append(args, "--no-live-filter")
		}
		if options.FilterFile != "" {
			args = append(args, "--filter-file", options.FilterFile)
		}
		for _, value := range options.TracePods {
			args = append(args, "--trace-pod", value)
		}
		for _, value := range options.TraceSelectors {
			args = append(args, "--trace-selector", value)
		}
		if options.Theme != "" && options.Theme != "auto" {
			args = append(args, "--theme", options.Theme)
		}
		if options.NoColor {
			args = append(args, "--no-color")
		}
		return args
	}
}
func interactive(input io.Reader) bool {
	file, ok := input.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func terminalPresentation(output io.Writer) (bool, int) {
	file, ok := output.(*os.File)
	if !ok || !xterm.IsTerminal(file.Fd()) {
		return false, 0
	}
	width, _, err := xterm.GetSize(file.Fd())
	if err != nil || width <= 0 {
		width = 118
	}
	return true, width
}

func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
