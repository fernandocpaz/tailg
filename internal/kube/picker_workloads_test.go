package kube

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fernandocpaz/tailg/internal/core"
)

func workloadFixture(t *testing.T, denied string) Runner {
	t.Helper()
	r := cronJobFixture(t, nil, nil, nil, denied)
	for kind, rows := range map[string]string{
		"deployments": `{"metadata":{"name":"off","uid":"d1","resourceVersion":"42"},"spec":{"replicas":0,"template":{"spec":{"containers":[{"image":"registry.example/app:v7"}]}}}},
			{"metadata":{"name":"live","uid":"d2","resourceVersion":"55"},"spec":{"replicas":1}},
			{"metadata":{"name":"broken","uid":"d3"},"spec":{"replicas":2}},
			{"metadata":{"name":"unknown"},"spec":{}}`,
		"statefulsets": `{"metadata":{"name":"off","uid":"s1","resourceVersion":"12"},"spec":{"replicas":0}},
			{"metadata":{"name":"db","uid":"s2","resourceVersion":"13"},"spec":{"replicas":1}}`,
		"replicasets": `{"metadata":{"name":"arbitrary","uid":"r2","ownerReferences":[{"kind":"Deployment","name":"live","uid":"d2","controller":true}]}},
			{"metadata":{"name":"old","uid":"r1","creationTimestamp":"2026-01-02T12:00:00Z","ownerReferences":[{"kind":"Deployment","name":"off","uid":"d1","controller":true}]}}`,
		"pods": `{"metadata":{"name":"frontend","labels":{"app":"shared"},"ownerReferences":[{"kind":"ReplicaSet","name":"arbitrary","uid":"r2","controller":true}]}},
			{"metadata":{"name":"db-0","labels":{"app":"shared"},"ownerReferences":[{"kind":"StatefulSet","name":"db","uid":"s2","controller":true}]}},
			{"metadata":{"name":"stale","ownerReferences":[{"kind":"ReplicaSet","name":"arbitrary","uid":"replaced","controller":true}],"labels":{"app":"stale"}}}`,
	} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(r.Binary), kind+".json"), []byte(`{"items":[`+rows+`]}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestPickerWorkloadsAndVerifiedPodOwners(t *testing.T) {
	r := workloadFixture(t, "")
	apps, err := r.Apps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]core.AppChoice{}
	for _, app := range apps {
		byName[app.Name] = app
	}
	if len(apps) != 5 {
		t.Fatalf("unexpected duplicates or missing workloads: %+v", apps)
	}
	off := byName["deployment/off"]
	if off.Ready != "0/0" || off.Phases != "Scaled Down" || off.ImageTag != "v7" || off.DeployedAt.IsZero() || len(off.Pods) != 0 || off.Selector != "" || off.Workload.Version != "42" {
		t.Fatalf("off: %+v", off)
	}
	if byName["statefulset/off"].Ready != "0/0" || byName["broken"].Ready != "0/2" || byName["broken"].Phases != "Unavailable" {
		t.Fatalf("states: %+v", apps)
	}
	shared := byName["shared"]
	if shared.Workload != nil || len(shared.PodChoices) != 2 || shared.PodChoices[0].Workload.Name != "db" || shared.PodChoices[1].Workload.Name != "live" {
		t.Fatalf("mixed group: %+v", shared)
	}
	if byName["stale"].Workload != nil || byName["stale"].PodChoices[0].Workload != nil {
		t.Fatal("accepted stale ReplicaSet UID")
	}
	if _, _, _, err := r.MatchApps(context.Background(), "deployment/off"); err == nil || !strings.Contains(err.Error(), "no retained pods") {
		t.Fatalf("podless log selection: %v", err)
	}
}

func TestPickerWorkloadPartialAccess(t *testing.T) {
	r := workloadFixture(t, "statefulsets")
	apps, err := r.Apps(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Forbidden") || len(apps) != 4 {
		t.Fatalf("partial inventory: %+v, %v", apps, err)
	}
	for _, app := range apps {
		if app.Name == "shared" && app.Workload != nil {
			t.Fatal("partially verified group is scalable")
		}
	}
}

func TestScaleGuards(t *testing.T) {
	r := Runner{Binary: "must-not-run", Context: "dev", Namespace: "demo"}
	valid := core.ScaleTarget{Kind: "Deployment", Name: "api", UID: "a", Version: "9", Desired: 1}
	for _, change := range []func(*core.ScaleTarget){
		func(x *core.ScaleTarget) { x.Kind = "Pod" },
		func(x *core.ScaleTarget) { x.UID = "" },
		func(x *core.ScaleTarget) { x.Version = "" },
		func(x *core.ScaleTarget) { x.Name = "api,other" },
		func(x *core.ScaleTarget) { x.Desired = 0 },
	} {
		target := valid
		change(&target)
		if err := r.Scale(context.Background(), target, 0); err == nil || !strings.Contains(err.Error(), "invalid or unverified") {
			t.Fatalf("invalid scale reached kubectl: %+v %v", target, err)
		}
	}
}

func TestSingleDeploymentWithOneActivePodCanScale(t *testing.T) {
	r := workloadFixture(t, "")
	dir := filepath.Dir(r.Binary)
	pods := `{"items":[{"metadata":{"name":"front","labels":{"app":"frontend"},"ownerReferences":[{"kind":"ReplicaSet","name":"arbitrary","uid":"r2","controller":true}]},"spec":{"containers":[{"name":"app"}]},"status":{"phase":"Running","containerStatuses":[{"name":"app","ready":true}]}}]}`
	if err := os.WriteFile(filepath.Join(dir, "pods.json"), []byte(pods), 0600); err != nil {
		t.Fatal(err)
	}
	apps, err := r.Apps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range apps {
		if a.Name == "frontend" && a.Ready == "1/1" && a.Workload != nil && a.Workload.Name == "live" && a.Workload.Desired == 1 && a.Workload == a.PodChoices[0].Workload {
			return
		}
	}
	t.Fatalf("missing owner for a single live replica: %+v", apps)
}
