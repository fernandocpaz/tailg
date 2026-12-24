package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var chartServicePattern = regexp.MustCompile("^[a-z0-9][-a-z0-9]*/[a-z0-9][-a-z0-9]*(:[a-z0-9][-a-z0-9]*)?$")

// ChartMetrics uses the selected context's API service proxy only when a
// Prometheus service is explicitly configured. Match exact current pod names,
// deduplicate scrape targets and omit evaluations missing any selected pod.
func (r Runner) ChartMetrics(ctx context.Context, service string, pods []string, start, end time.Time) (map[int64]PodResourceUsage, error) {
	if !chartServicePattern.MatchString(service) || len(pods) == 0 || r.Namespace == "" {
		return nil, errors.New("expected a Prometheus namespace/service[:port] and workload")
	}
	ns, svc, _ := strings.Cut(service, "/")
	var names []string
	for _, pod := range pods {
		names = append(names, regexp.QuoteMeta(pod))
	}
	labels := fmt.Sprintf(`{namespace=%q,pod=~%q,container!="",container!="POD"}`, r.Namespace, strings.Join(names, "|"))
	total := func(metric, kind string) string {
		values := "max by (pod,container) (" + metric + ")"
		return fmt.Sprintf(`label_replace((sum(%s) and (count(count by (pod) (%s)) == %d)), "kind", %q, "", "")`, values, values, len(pods), kind)
	}
	query := total("rate(container_cpu_usage_seconds_total"+labels+"[2m]) * 1000", "cpu") + " or " + total("container_memory_working_set_bytes"+labels, "memory")
	params := url.Values{"query": {query}, "start": {strconv.FormatInt(start.Unix(), 10)}, "end": {strconv.FormatInt(end.Unix()-1, 10)}, "step": {"15"}}
	path := "/api/v1/namespaces/" + ns + "/services/" + svc + "/proxy/api/v1/query_range?" + params.Encode()
	if len(path) > 16000 {
		return nil, errors.New("too many pods for chart query")
	}
	raw, err := r.Run(ctx, "get", "--raw", path)
	if err != nil {
		return nil, err
	}
	return parseChartMetrics([]byte(raw), start, end)
}

func parseChartMetrics(raw []byte, start, end time.Time) (map[int64]PodResourceUsage, error) {
	var response struct {
		Status string
		Data   struct {
			ResultType string
			Result     []struct {
				Metric struct{ Kind string }
				Values [][2]json.RawMessage
			}
		}
	}
	if json.Unmarshal(raw, &response) != nil || response.Status != "success" || response.Data.ResultType != "matrix" {
		return nil, errors.New("invalid Prometheus range response")
	}
	out := map[int64]PodResourceUsage{}
	for _, series := range response.Data.Result {
		for _, pair := range series.Values {
			var seconds float64
			var text string
			if json.Unmarshal(pair[0], &seconds) != nil || json.Unmarshal(pair[1], &text) != nil || seconds < float64(start.Unix()) || seconds >= float64(end.Unix()) {
				continue
			}
			value, err := strconv.ParseFloat(text, 64)
			if err != nil || math.IsInf(value, 0) || math.IsNaN(value) || value < 0 {
				continue
			}
			ts := int64(seconds)
			p := out[ts]
			switch series.Metric.Kind {
			case "cpu":
				p.CPUMilli, p.CPUValid = value, true
			case "memory":
				p.MemoryBytes, p.MemoryValid = value, true
			default:
				continue
			}
			out[ts] = p
		}
	}
	return out, nil
}
