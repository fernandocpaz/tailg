package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/fernandocpaz/tailg/internal/core"
)

func scaleFixture(desired int) core.AppChoice {
	target := &core.ScaleTarget{Kind: "Deployment", Name: "orders", UID: "workload", Version: "123", Desired: desired}
	app := core.AppChoice{Name: "orders", Ready: "0/0", Phases: "Scaled Down", ImageTag: "v2", Workload: target}
	if desired > 0 {
		app.Ready = "1/1"
		app.Phases = "Running"
		app.Pods = []string{"orders-1"}
		app.PodChoices = []core.PodChoice{{Name: "orders-1", Workload: target}}
	}
	return app
}

func TestScaledDownPickerVisibilityAndRefresh(t *testing.T) {
	app := scaleFixture(0)
	apps := []core.AppChoice{app}
	for i := 0; i < maxPickerApps+3; i++ {
		apps = append(apps, core.AppChoice{Name: fmt.Sprint("app", i)})
	}
	visible, _ := preparePickerApps(apps)
	if len(visible) != maxPickerApps+1 || visible[maxPickerApps].Name != "orders" {
		t.Fatal("scaled down row missing or counted towards limit")
	}
	m := newPickerModel([]core.AppChoice{scaleFixture(1)}, 1, "dev", "demo", []string{"orders"})
	m.monitorEnabled = true
	m.width, m.height = 120, 28
	m.refreshApps(pickerRefreshResult{apps: []core.AppChoice{app}})
	view := ansi.Strip(m.View())
	for _, token := range []string{"0/0", "Scaled Down", "v2", "D Describe", "+/- Scale"} {
		if !strings.Contains(view, token) {
			t.Fatalf("missing %q in %s", token, view)
		}
	}
	for _, key := range []string{" ", "enter", "f"} {
		updated, cmd := m.Update(pickerTestKeyMsg(key))
		m = updated.(pickerModel)
		if cmd != nil || len(m.checked) > 0 || !strings.Contains(m.note, "No pods") {
			t.Fatalf("unsafe log action %q", key)
		}
	}
	updated, _ := m.Update(podHealthScanMsg{})
	m = updated.(pickerModel)
	if _, ok := m.monitorApps["orders"]; ok || len(m.pickerMonitorRows()) != 0 {
		t.Fatal("monitored scaled down workload")
	}
	m.refreshApps(pickerRefreshResult{apps: []core.AppChoice{scaleFixture(1)}})
	if got := pickerTestKey(m, "enter"); got.result.Action != PickerOpenApp || len(got.result.App.Pods) != 1 {
		t.Fatal("logs unavailable after scaling up")
	}
}

func TestScaleConfirmationAndScope(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX kubectl fixture")
	}
	dir := t.TempDir()
	output := filepath.Join(dir, "args")
	t.Setenv("OUTPUT", output)
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte("#!/bin/sh\necho \"$*\" >> \"$OUTPUT\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, tc := range []struct {
		key      string
		from, to int
		pod      bool
	}{{"+", 0, 1, false}, {"-", 1, 0, true}, {"+", 1, 2, false}} {
		app := scaleFixture(tc.from)
		kind := "deployment"
		if tc.pod {
			app.Workload.Kind = "StatefulSet"
			kind = "statefulset"
			app.Workload = nil
		}
		m := newPickerModel([]core.AppChoice{app}, 1, "dev", "demo", nil)
		m.width, m.height = 100, 24
		if tc.pod {
			m.openPickerSelection("pods")
		}
		m = pickerTestKey(m, tc.key)
		view := ansi.Strip(m.View())
		for _, token := range []string{"Context: dev", "Namespace: demo", "/orders", fmt.Sprintf("%d → %d", tc.from, tc.to), "Y Confirm"} {
			if !strings.Contains(view, token) {
				t.Fatalf("missing %q in %s", token, view)
			}
		}
		if tc.to == 0 && !strings.Contains(view, "stops all replicas") {
			t.Fatal("no stop warning")
		}
		if _, cmd := m.Update(pickerTestKeyMsg("enter")); cmd != nil {
			t.Fatal("implicit confirmation")
		}
		m.width = 25
		if _, cmd := m.Update(pickerTestKeyMsg("y")); cmd != nil {
			t.Fatal("confirmed hidden target")
		}
		m.width = 100
		m = pickerTestKey(m, "esc")
		if m.scale != nil {
			t.Fatal("failed to cancel")
		}
		m = pickerTestKey(m, tc.key)
		m.apps = nil // A refresh must not redirect a pending action.
		updated, cmd := m.Update(pickerTestKeyMsg("y"))
		m = updated.(pickerModel)
		if cmd == nil {
			t.Fatal("missing scale command")
		}
		if _, duplicate := m.Update(pickerTestKeyMsg("y")); duplicate != nil {
			t.Fatal("duplicate submit")
		}
		updated, refresh := m.Update(cmd())
		m = updated.(pickerModel)
		if refresh == nil || !strings.Contains(m.scale.message, "Requested") {
			t.Fatalf("missing refresh: %+v", m.scale)
		}
		got, err := os.ReadFile(output)
		want := fmt.Sprintf("--context dev -n demo scale %s/orders --replicas=%d --current-replicas=%d --resource-version=123\n", kind, tc.to, tc.from)
		if err != nil || string(got) != want {
			t.Fatalf("got %q, want %q: %v", got, want, err)
		}
		if err := os.Remove(output); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCannotScaleUnverifiedOrExternalRows(t *testing.T) {
	for _, external := range []bool{false, true} {
		app := scaleFixture(0)
		if !external {
			app.Workload = nil
		}
		m := newPickerModel([]core.AppChoice{app}, 1, "dev", "demo", nil)
		m.external = external
		m = pickerTestKey(m, "+")
		if _, cmd := m.Update(pickerTestKeyMsg("y")); cmd != nil {
			t.Fatal("unsafe scale")
		}
	}
	m := newPickerModel([]core.AppChoice{scaleFixture(0)}, 1, "dev", "demo", nil)
	if _, cmd := pickerTestKey(m, "-").Update(pickerTestKeyMsg("y")); cmd != nil {
		t.Fatal("negative replica request")
	}
}

func TestScaleUpTracksWorkloadWhenLabelChangesOutsideNewestTwenty(t *testing.T) {
	m := newPickerModel([]core.AppChoice{scaleFixture(0)}, 1, "dev", "demo", nil)
	live := scaleFixture(1)
	live.Name = "web-frontend"
	apps := []core.AppChoice{live}
	for i := 0; i < maxPickerApps+1; i++ {
		apps = append(apps, core.AppChoice{Name: fmt.Sprintf("app-%02d", i)})
	}
	m.refreshApps(pickerRefreshResult{apps: apps})
	if m.apps[m.index].Name != live.Name {
		t.Fatal("highlight lost after scaling up")
	}
}

func TestDescribeControllerWithNoPods(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX kubectl fixture")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte("#!/bin/sh\necho \"$*\"\necho 'Events: ScalingReplicaSet'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	m := newPickerModel([]core.AppChoice{scaleFixture(0)}, 1, "dev", "demo", nil)
	m.width, m.height = 100, 24
	for _, key := range []string{"d", "r"} {
		updated, cmd := m.Update(pickerTestKeyMsg(key))
		if cmd == nil {
			t.Fatalf("missing describe action for %s", key)
		}
		updated, _ = updated.Update(cmd())
		m = updated.(pickerModel)
		view := ansi.Strip(m.View())
		if !strings.Contains(view, "--context dev -n demo describe deployment/orders") || !strings.Contains(view, "Events: ScalingReplicaSet") {
			t.Fatal(view)
		}
	}
	if pickerTestKey(m, "esc").selection != nil {
		t.Fatal("failed to return to application picker")
	}
}
