package kube

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fernandocpaz/tailg/internal/core"
)

var appLabelKeys = []string{"app.kubernetes.io/name", "app", "k8s-app", "app.kubernetes.io/instance", "component"}

func (r Runner) ResolveTarget(ctx context.Context, target string) (string, error) {
	if strings.Contains(target, "/") {
		if _, err := r.JSON(ctx, "get", target); err != nil {
			return "", err
		}
		return target, nil
	}
	for _, kind := range []string{"deployment", "statefulset", "daemonset", "job", "pod"} {
		candidate := kind + "/" + target
		if _, err := r.JSON(ctx, "get", candidate); err == nil {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not find deployment, statefulset, daemonset, job, or pod named %q", target)
}

func (r Runner) SelectorForResource(ctx context.Context, target string) (string, error) {
	kind, name, _ := strings.Cut(target, "/")
	if kind == "pod" {
		return "", nil
	}
	payload, err := r.JSON(ctx, "get", target)
	if err != nil {
		return "", err
	}
	selector := mapValue(mapValue(payload["spec"])["selector"])
	labels := mapValue(selector["matchLabels"])
	var parts []string
	for key, value := range labels {
		parts = append(parts, key+"="+stringValue(value))
	}
	sort.Strings(parts)
	if len(parts) > 0 {
		return strings.Join(parts, ","), nil
	}
	if kind == "job" {
		return "job-name=" + name, nil
	}
	return "", fmt.Errorf("%s has no usable spec.selector.matchLabels", target)
}

func (r Runner) Inventory(ctx context.Context, target, selector string) ([]core.InventoryItem, error) {
	if strings.HasPrefix(target, "pod/") && target != "pod/*" {
		payload, err := r.JSON(ctx, "get", target)
		if err != nil {
			return nil, err
		}
		return inventoryFromPods([]any{payload}), nil
	}
	args := []string{"get", "pods"}
	if selector != "" {
		args = append(args, "-l", selector)
	}
	payload, err := r.JSON(ctx, args...)
	if err != nil {
		return nil, err
	}
	return inventoryFromPods(sliceValue(payload["items"])), nil
}

func (r Runner) InventoryForPods(ctx context.Context, pods []string) ([]core.InventoryItem, error) {
	var result []core.InventoryItem
	var inventoryErrors []error
	for _, pod := range uniqueStrings(pods) {
		items, err := r.Inventory(ctx, "pod/"+pod, "")
		if err != nil {
			inventoryErrors = append(inventoryErrors, fmt.Errorf("pod/%s: %w", pod, err))
			continue
		}
		result = append(result, items...)
	}
	return dedupeInventory(result), errors.Join(inventoryErrors...)
}

func (r Runner) InventoryForSelectors(ctx context.Context, selectors []string) ([]core.InventoryItem, error) {
	var result []core.InventoryItem
	var inventoryErrors []error
	for _, selector := range uniqueStrings(selectors) {
		items, err := r.Inventory(ctx, "pod/*", selector)
		if err != nil {
			inventoryErrors = append(inventoryErrors, fmt.Errorf("selector %q: %w", selector, err))
			continue
		}
		result = append(result, items...)
	}
	return dedupeInventory(result), errors.Join(inventoryErrors...)
}

func (r Runner) Apps(ctx context.Context) ([]core.AppChoice, error) {
	payload, err := r.JSON(ctx, "get", "pods")
	if err != nil {
		return nil, err
	}
	replicaSetTimes := map[string]time.Time{}
	replicaSets, replicaSetErr := r.JSON(ctx, "get", "replicasets")
	if replicaSetErr == nil {
		replicaSetTimes = replicaSetCreationTimes(replicaSets)
	}
	effectiveNamespace := r.Namespace
	if effectiveNamespace == "" {
		_, effectiveNamespace, err = r.CurrentContext(ctx)
		if err != nil {
			return nil, err
		}
	}
	controllers, controllerErr := r.pickerControllers(ctx, replicaSets)
	cronJobs, jobs, cronJobErr := r.pickerCronJobs(ctx)
	type group struct {
		workload   *core.ScaleTarget
		pods       []string
		podChoices []core.PodChoice
		selector   string
		readyPods  int
		phases     map[string]int
		restarts   int
		startedAt  time.Time
		deployedAt time.Time
		imageTags  map[string]bool
	}
	groups := map[string]*group{}
	for _, raw := range sliceValue(payload["items"]) {
		pod := mapValue(raw)
		name := podName(pod)
		if name == "" {
			continue
		}
		appName, selector := appIdentity(pod)
		if cronJob := cronJobForPod(pod, jobs, cronJobs); cronJob != nil {
			appName, selector = "cronjob/"+cronJob.Name, ""
		}
		selected := groups[appName]
		if selected == nil {
			selected = &group{selector: selector, phases: map[string]int{}, imageTags: map[string]bool{}}
			groups[appName] = selected
		}
		target := controllers.podTarget(pod)
		if len(selected.pods) == 0 {
			selected.workload = target
		} else if selected.workload != target {
			selected.workload = nil
		}
		selected.pods = append(selected.pods, name)
		if selected.selector == "" {
			selected.selector = selector
		}
		ready, total := readyCounts(pod)
		sidecars := podSidecars(pod)
		sidecarNames := slices.Sorted(maps.Keys(sidecars))
		var containers []string
		for _, raw := range sliceValue(mapValue(pod["spec"])["containers"]) {
			if name := stringValue(mapValue(raw)["name"]); name != "" && !sidecars[name] {
				containers = append(containers, name)
			}
		}
		tags := podImageTagLabels(pod)
		selected.podChoices = append(selected.podChoices, core.PodChoice{
			Workload:  target,
			ImageTags: strings.Join(tags, ", "),
			UID: stringValue(mapValue(pod["metadata"])["uid"]),
			Name: name, Ready: fmt.Sprintf("%d/%d", ready, total), Phase: podPhase(pod), StartedAt: podStartedAt(pod),
			Sidecars: sidecarNames, Containers: append(containers, sidecarNames...),
		})
		if total > 0 && ready == total {
			selected.readyPods++
		}
		selected.phases[podPhase(pod)]++
		selected.restarts += restartCount(pod)
		if startedAt := podStartedAt(pod); startedAt.After(selected.startedAt) {
			selected.startedAt = startedAt
		}
		if deployedAt := podDeployedAt(pod, replicaSetTimes); deployedAt.After(selected.deployedAt) {
			selected.deployedAt = deployedAt
		}
		for _, tag := range tags {
			selected.imageTags[tag] = true
		}
	}
	apps := make([]core.AppChoice, 0, len(groups))
	used := make(map[string]bool, len(groups))
	for name, group := range groups {
		used[name] = true
		sort.Strings(group.pods)
		sort.Slice(group.podChoices, func(i, j int) bool { return group.podChoices[i].Name < group.podChoices[j].Name })
		ready, phase := fmt.Sprintf("%d/%d", group.readyPods, len(group.pods)), phaseSummary(group.phases)
		if target := group.workload; target != nil && target.Desired > len(group.pods) {
			ready = fmt.Sprintf("%d/%d", group.readyPods, target.Desired)
			if group.readyPods == 0 {
				phase = "Unavailable"
			} else {
				phase = "Degraded"
			}
		}
		apps = append(apps, core.AppChoice{
			Workload:  group.workload,
			Namespace: effectiveNamespace, Name: name, Pods: group.pods, PodChoices: group.podChoices, Selector: group.selector,
			Ready: ready, Phases: phase, Restarts: group.restarts,
			StartedAt: group.startedAt, DeployedAt: group.deployedAt, ImageTag: imageTagSummary(group.imageTags),
		})
	}
	apps = append(apps, controllers.withoutPods(effectiveNamespace, used)...)
	for name, cronJob := range cronJobs {
		appName := "cronjob/" + name
		found := false
		for i := range apps {
			if apps[i].Name == appName {
				apps[i].CronJob = cronJob
				found = true
				break
			}
		}
		if !found {
			apps = append(apps, core.AppChoice{Namespace: effectiveNamespace, Name: appName, Ready: "0/0", Phases: "No pods", CronJob: cronJob})
		}
	}
	sort.Slice(apps, func(i, j int) bool {
		iRunning := strings.HasPrefix(apps[i].Phases, "Running")
		jRunning := strings.HasPrefix(apps[j].Phases, "Running")
		if iRunning != jRunning {
			return iRunning
		}
		return strings.ToLower(apps[i].Name) < strings.ToLower(apps[j].Name)
	})
	return apps, errors.Join(controllerErr, cronJobErr)
}

func (r Runner) MatchApps(ctx context.Context, targets string) ([]string, []string, string, error) {
	apps, err := r.Apps(ctx)
	if err != nil && len(apps) == 0 {
		return nil, nil, "", err
	}
	patterns := strings.Split(targets, ",")
	var selected []core.AppChoice
	for _, patternText := range patterns {
		patternText = strings.TrimSpace(patternText)
		if patternText == "" {
			continue
		}
		var matches []core.AppChoice
		for _, app := range apps {
			names := []string{app.Name}
			if app.CronJob != nil {
				names = append(names, app.CronJob.Name)
			}
			matched := false
			for _, name := range names {
				match := strings.EqualFold(name, patternText)
				if strings.ContainsAny(patternText, "*?[") {
					match, _ = path.Match(strings.ToLower(patternText), strings.ToLower(name))
				}
				matched = matched || match
			}
			if matched {
				matches = append(matches, app)
			}
		}
		if len(matches) == 0 {
			return nil, nil, "", fmt.Errorf("no apps match %q", patternText)
		}
		selected = append(selected, matches...)
	}
	var pods, selectors []string
	for _, app := range selected {
		if app.Selector != "" {
			selectors = append(selectors, app.Selector)
		} else {
			pods = append(pods, app.Pods...)
		}
	}
	namespace := r.Namespace
	if len(pods) == 0 && len(selectors) == 0 {
		return nil, nil, "", fmt.Errorf("matching applications have no retained pods")
	}
	if namespace == "" && len(apps) > 0 {
		namespace = apps[0].Namespace
	}
	return uniqueStrings(pods), uniqueStrings(selectors), namespace, nil
}

func inventoryFromPods(pods []any) []core.InventoryItem {
	var result []core.InventoryItem
	for _, raw := range pods {
		pod := mapValue(raw)
		name := podName(pod)
		if name == "" {
			continue
		}
		spec, podStatus := mapValue(pod["spec"]), mapValue(pod["status"])
		uid := stringValue(mapValue(pod["metadata"])["uid"])
		completed := podPhase(pod) == "Succeeded"
		for _, group := range []struct{ specKey, statusKey string }{
			{"containers", "containerStatuses"}, {"initContainers", "initContainerStatuses"},
		} {
			statuses := map[string]map[string]any{}
			for _, rawStatus := range sliceValue(podStatus[group.statusKey]) {
				status := mapValue(rawStatus)
				statuses[stringValue(status["name"])] = status
			}
			for _, rawContainer := range sliceValue(spec[group.specKey]) {
				container := mapValue(rawContainer)
				containerName := stringValue(container["name"])
				if containerName == "" || (group.specKey == "initContainers" && !isNativeSidecar(container)) {
					continue
				}
				status := statuses[containerName]
				result = append(result, core.InventoryItem{
					Pod: name, Container: containerName, PodUID: uid, Completed: completed,
					ContainerID: stringValue(status["containerID"]), RestartCount: intValue(status["restartCount"]),
				})
			}
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Key() < result[j].Key() })
	return result
}

func podName(pod map[string]any) string { return stringValue(mapValue(pod["metadata"])["name"]) }
func podPhase(pod map[string]any) string {
	phase := stringValue(mapValue(pod["status"])["phase"])
	if phase == "" {
		return "Unknown"
	}
	return phase
}

func readyCounts(pod map[string]any) (int, int) {
	statuses := sliceValue(mapValue(pod["status"])["containerStatuses"])
	ready := 0
	for _, raw := range statuses {
		if boolValue(mapValue(raw)["ready"]) {
			ready++
		}
	}
	total := len(statuses)
	if total == 0 {
		total = len(sliceValue(mapValue(pod["spec"])["containers"]))
	}
	return ready, total
}

func restartCount(pod map[string]any) int {
	total := 0
	for _, raw := range sliceValue(mapValue(pod["status"])["containerStatuses"]) {
		total += intValue(mapValue(raw)["restartCount"])
	}
	return total
}

func podStartedAt(pod map[string]any) time.Time {
	status := mapValue(pod["status"])
	latest := parseKubeTimestamp(status["startTime"])
	for _, raw := range sliceValue(status["containerStatuses"]) {
		state := mapValue(mapValue(raw)["state"])
		startedAt := parseKubeTimestamp(mapValue(state["running"])["startedAt"])
		if startedAt.After(latest) {
			latest = startedAt
		}
	}
	return latest
}

func podDeployedAt(pod map[string]any, replicaSetTimes map[string]time.Time) time.Time {
	metadata := mapValue(pod["metadata"])
	fallback := parseKubeTimestamp(metadata["creationTimestamp"])
	for _, raw := range sliceValue(metadata["ownerReferences"]) {
		owner := mapValue(raw)
		if stringValue(owner["kind"]) != "ReplicaSet" {
			continue
		}
		if deployedAt := replicaSetTimes[stringValue(owner["name"])]; !deployedAt.IsZero() {
			return deployedAt
		}
	}
	return fallback
}

func replicaSetCreationTimes(payload map[string]any) map[string]time.Time {
	result := map[string]time.Time{}
	for _, raw := range sliceValue(payload["items"]) {
		replicaSet := mapValue(raw)
		metadata := mapValue(replicaSet["metadata"])
		name := stringValue(metadata["name"])
		if name != "" {
			result[name] = parseKubeTimestamp(metadata["creationTimestamp"])
		}
	}
	return result
}

func podImageTagLabels(pod map[string]any) []string {
	containers := sliceValue(mapValue(pod["spec"])["containers"])
	labels := make([]string, 0, len(containers))
	for _, raw := range containers {
		container := mapValue(raw)
		tag := imageTag(stringValue(container["image"]))
		if len(containers) == 1 {
			labels = append(labels, tag)
			continue
		}
		name := stringValue(container["name"])
		if name == "" {
			name = "container"
		}
		labels = append(labels, name+"="+tag)
	}
	return labels
}

func imageTagSummary(tags map[string]bool) string {
	if len(tags) == 0 {
		return "-"
	}
	values := make([]string, 0, len(tags))
	for tag := range tags {
		values = append(values, tag)
	}
	sort.Strings(values)
	return strings.Join(values, ",")
}

func parseKubeTimestamp(value any) time.Time {
	raw := stringValue(value)
	if raw == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

func appIdentity(pod map[string]any) (string, string) {
	metadata := mapValue(pod["metadata"])
	labels := mapValue(metadata["labels"])
	for _, key := range appLabelKeys {
		if value := stringValue(labels[key]); value != "" {
			return value, key + "=" + value
		}
	}
	owners := sliceValue(metadata["ownerReferences"])
	var selected map[string]any
	for _, raw := range owners {
		owner := mapValue(raw)
		if selected == nil {
			selected = owner
		}
		if boolValue(owner["controller"]) {
			selected = owner
			break
		}
	}
	if selected != nil {
		name := stringValue(selected["name"])
		if stringValue(selected["kind"]) == "ReplicaSet" {
			parts := strings.Split(name, "-")
			if len(parts) > 1 {
				name = strings.Join(parts[:len(parts)-1], "-")
			}
		}
		if name != "" {
			return name, ""
		}
	}
	return podName(pod), ""
}

func phaseSummary(phases map[string]int) string {
	if len(phases) == 0 {
		return "Unknown"
	}
	if len(phases) == 1 {
		for phase := range phases {
			return phase
		}
	}
	keys := make([]string, 0, len(phases))
	for phase := range phases {
		keys = append(keys, phase)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, phase := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", phase, phases[phase]))
	}
	return strings.Join(parts, ",")
}

func dedupeInventory(items []core.InventoryItem) []core.InventoryItem {
	seen := map[string]bool{}
	var result []core.InventoryItem
	for _, item := range items {
		if !seen[item.Key()] {
			seen[item.Key()] = true
			result = append(result, item)
		}
	}
	return result
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	var result []string
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}
