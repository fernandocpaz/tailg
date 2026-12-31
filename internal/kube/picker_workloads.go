package kube

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/fernandocpaz/tailg/internal/core"
)

type pickerWorkload struct {
	target   *core.ScaleTarget
	template map[string]any
	deployed time.Time
	seen     bool
}

type pickerControllers struct {
	workloads map[string]*pickerWorkload
	sets      map[string]map[string]any
}

// Keep the two list permissions independent. A forbidden resource must not
// hide pods or prevent discovery of the other kind.
func (r Runner) pickerControllers(ctx context.Context, replicaSets map[string]any) (pickerControllers, error) {
	const deployment, stateful = "Deployment", "StatefulSet"
	kinds := []string{deployment, stateful}
	payloads := make([]map[string]any, len(kinds))
	errs := make([]error, len(kinds))
	var wg sync.WaitGroup
	for i, kind := range kinds {
		wg.Go(func() {
			payloads[i], errs[i] = r.JSON(ctx, "get", strings.ToLower(kind)+"s")
		})
	}
	wg.Wait()
	c := pickerControllers{workloads: make(map[string]*pickerWorkload), sets: make(map[string]map[string]any)}
	for i, payload := range payloads {
		for _, raw := range sliceValue(payload["items"]) {
			obj := mapValue(raw)
			meta, spec := mapValue(obj["metadata"]), mapValue(obj["spec"])
			name := stringValue(meta["name"])
			replicas, ok := spec["replicas"].(float64)
			if name == "" || meta["deletionTimestamp"] != nil || !ok || replicas < 0 || replicas > math.MaxInt32 || replicas != float64(int(replicas)) {
				continue
			}
			target := &core.ScaleTarget{Kind: kinds[i], Name: name, UID: stringValue(meta["uid"]), Version: stringValue(meta["resourceVersion"]), Desired: int(replicas)}
			c.workloads[resourceToken(target.Kind, name)] = &pickerWorkload{target: target, template: mapValue(spec["template"]), deployed: parseKubeTimestamp(meta["creationTimestamp"]),
				// If ReplicaSets are unreadable, avoid reporting healthy workloads as missing.
				seen: intValue(mapValue(obj["status"])["replicas"]) > 0 && target.Desired > 0}
		}
	}
	for _, raw := range sliceValue(replicaSets["items"]) {
		set := mapValue(raw)
		meta := mapValue(set["metadata"])
		c.sets[stringValue(meta["name"])] = set
		if w := c.owner(meta); w != nil && w.target.Kind == deployment {
			if at := parseKubeTimestamp(meta["creationTimestamp"]); at.After(w.deployed) {
				w.deployed = at
			}
		}
	}
	return c, errors.Join(errs...)
}

func (c pickerControllers) owner(meta map[string]any) *pickerWorkload {
	ref, ok := controllerReference(ownerReferences(meta))
	if !ok {
		return nil
	}
	w := c.workloads[resourceToken(stringValue(ref["kind"]), stringValue(ref["name"]))]
	if w == nil || w.target.UID == "" || stringValue(ref["uid"]) != w.target.UID {
		return nil
	}
	return w
}

// Never infer a mutation target from app labels, selectors, or pod names.
func (c pickerControllers) podTarget(pod map[string]any) *core.ScaleTarget {
	meta := mapValue(pod["metadata"])
	ref, _ := controllerReference(ownerReferences(meta))
	var w *pickerWorkload
	switch stringValue(ref["kind"]) {
	case "StatefulSet":
		w = c.owner(meta)
	case "ReplicaSet":
		set := c.sets[stringValue(ref["name"])]
		if set == nil || stringValue(ref["uid"]) == "" || stringValue(mapValue(set["metadata"])["uid"]) != stringValue(ref["uid"]) {
			return nil
		}
		w = c.owner(mapValue(set["metadata"]))
		if w != nil && w.target.Kind != "Deployment" {
			return nil
		}
	}
	if w == nil {
		return nil
	}
	w.seen = true
	return w.target
}

func (c pickerControllers) withoutPods(namespace string, used map[string]bool) []core.AppChoice {
	var apps []core.AppChoice
	for key, w := range c.workloads {
		if w.seen {
			continue
		}
		t := w.target
		name := t.Name
		if used[name] || (c.workloads["deployment/"+name] != nil && c.workloads["statefulset/"+name] != nil) {
			name = key
		}
		phase := "Unavailable"
		if t.Desired == 0 {
			phase = "Scaled Down"
		}
		apps = append(apps, core.AppChoice{Namespace: namespace, Name: name, Workload: t,
			Ready: fmt.Sprintf("0/%d", t.Desired), Phases: phase, DeployedAt: w.deployed,
			ImageTag: strings.Join(podImageTagLabels(w.template), ", ")})
	}
	return apps
}

// Scale changes exactly one controller by one replica. The server checks the
// inventory version and count shown to the user, including a current size of 0.
func (r Runner) Scale(ctx context.Context, t core.ScaleTarget, desired int) error {
	if r.Namespace == "" || r.Context == "" || (t.Kind != "Deployment" && t.Kind != "StatefulSet") ||
		len(t.Name) > 253 || !resourceNamePattern.MatchString(t.Name) || t.UID == "" || t.Version == "" ||
		t.Desired < 0 || desired < 0 || desired > math.MaxInt32 || (desired != t.Desired-1 && desired != t.Desired+1) {
		return errors.New("invalid or unverified scale request")
	}
	_, err := r.Run(ctx, "scale", resourceToken(t.Kind, t.Name), fmt.Sprintf("--replicas=%d", desired),
		fmt.Sprintf("--current-replicas=%d", t.Desired), "--resource-version="+t.Version)
	return err
}
