package kube

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fernandocpaz/tailg/internal/core"
)

func TestChartLogsScopedHalfOpenAndUnorderedContainers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	path := filepath.Join(t.TempDir(), "kubectl")
	script := `#!/bin/sh
case "$*" in
  "--context lab -n demo logs pod/test-1 --timestamps=true --tail=-1 --since-time=2026-04-01T00:00:00Z --all-containers=true") ;;
  *) exit 1;;
esac
echo '2026-03-31T23:59:59Z before'
echo '2026-04-01T00:00:00Z start'
echo '2026-04-01T00:15:00Z end'
echo 'invalid'
echo '2026-04-01T00:14:59.999999999Z last'
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	r := NewRunner("demo", "lab")
	r.Binary = path
	from := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	var got []string
	err := r.ChartLogs(context.Background(), []core.InventoryItem{{Pod: "test-1"}, {Pod: "test-1"}}, from, from.Add(15*time.Minute), func(e core.LogEvent) { got = append(got, e.Message) })
	if err != nil || len(got) != 2 || got[0] != "start" || got[1] != "last" {
		t.Fatal(got, err)
	}
}

func TestChartMetricsValidateAndFilter(t *testing.T) {
	from := time.Unix(1000, 0)
	raw := []byte(`{"status":"success","data":{"resultType":"matrix","result":[
	{"metric":{"kind":"cpu"},"values":[[999,"111"],[1000,"0"],[1015,"NaN"],[1030,"+Inf"],[1045,"123"]]},
	{"metric":{"kind":"memory"},"values":[[1000,"1234"],[1015,"4321"],[1030,"-1"]]}
	]}}`)
	got, err := parseChartMetrics(raw, from, from.Add(45*time.Second))
	if err != nil || len(got) != 2 || !got[1000].CPUValid || got[1000].CPUMilli != 0 || got[1000].MemoryBytes != 1234 || got[1015].CPUValid || !got[1015].MemoryValid {
		t.Fatal(got, err)
	}
	for _, svc := range []string{"http://example.org", "../foo", "monitoring/demo/proxy", "monitoring/demo?query=bad"} {
		if chartServicePattern.MatchString(svc) {
			t.Fatal("accepted invalid service", svc)
		}
	}
}
