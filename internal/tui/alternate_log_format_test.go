package tui

import (
	"strings"
	"testing"
)

func TestLevelFirstBracketedTimestampColumns(t *testing.T) {
	tests := []struct {
		input, level, time string
	}{
		{"ERROR [09:21:35.286] [health check] AuthService returned 401", "ERR", "09:21:35.286"},
		{"FATAL [09:21:35.291] [health check] Service halted", "ERR", "09:21:35.291"},
		{"WARNING [09:21:35.300] [health check] Degraded", "WRN", "09:21:35.300"},
		{"INFO [09:21:34.000] [health check] OK", "INF", "09:21:34.000"},
		{"[09:21:35.291 ERR] Existing Serilog message", "ERR", "09:21:35.291"},
	}
	for _, tt := range tests {
		columns := parseLogColumns(tt.input, false)
		if columns.level != tt.level || columns.time != tt.time {
			t.Errorf("parseLogColumns(%q) = %+v, want %s %s", tt.input, columns, tt.level, tt.time)
		}
		if columns.level != "" && strings.HasPrefix(columns.message, tt.level) {
			t.Errorf("level was left in message: %+v", columns)
		}
	}
	columns := parseLogColumns("[pod-7d9] FATAL [09:21:35.291] [health check] Service halted", true)
	if columns.pod != "pod-7d9" || columns.level != "ERR" || columns.time != "09:21:35.291" {
		t.Fatalf("pod-prefixed format failed: %+v", columns)
	}
}

func TestLogPrefixColumns(t *testing.T) {
	for _, tt := range []struct {
		line, pod, clock, level, message string
	}{
		{"[2026-12-22 13:02:47.254 EST ERR] msg", "", "13:02:47.254", "ERR", "msg"},
		{"[2026-12-22 13:02:47.254 EDT ERR] msg", "", "13:02:47.254", "ERR", "msg"},
		{"[2026-12-22 13:02:47.254 UTC ERR] msg", "", "13:02:47.254", "ERR", "msg"},
		{"[2026-12-22 13:02:47.254 Z ERR] msg", "", "13:02:47.254", "ERR", "msg"},
		{"[2026-12-22 13:02:47.254 -05:00 ERR] msg", "", "13:02:47.254", "ERR", "msg"},
		{"[2026-12-22 13:02:47.254 ERR] msg", "", "13:02:47.254", "ERR", "msg"},
		{"[2026-12-22 13:02:47 EST ERR] msg", "", "13:02:47", "ERR", "msg"},
		{"[2026-12-22T13:02:47Z ERR] msg", "", "13:02:47", "ERR", "msg"},
		{"[2026-12-22T13:02:47.254+05:30 ERR] msg", "", "13:02:47.254", "ERR", "msg"},
		{"[13:02:47 EST ERR] msg", "", "13:02:47", "ERR", "msg"},
		{"[pod] [2026-12-22 13:02:47.254 EST ERR] msg", "pod", "13:02:47.254", "ERR", "msg"},
		{"[13:02:47 INF] msg", "", "13:02:47", "INF", "msg"},
		{"13:02:47 [INF] msg", "", "13:02:47", "INF", "msg"},
		{"[2026-12-22 13:02:47 EST ERR] [orders] due 2026-12-23", "", "13:02:47", "ERR", "[orders] due 2026-12-23"},
	} {
		got := parseLogColumns(tt.line, tt.pod != "")
		if got.time != tt.clock || got.level != tt.level || got.message != tt.message || got.pod != tt.pod {
			t.Errorf("parseLogColumns(%q) = %+v, want %+v", tt.line, got, tt)
		}
	}
}

func TestDatedLogLevelColumns(t *testing.T) {
	for _, tt := range []struct{ levels, want string }{
		{"ERR ERROR FTL FATAL CRIT CRITICAL", "ERR"},
		{"WRN WARN WARNING", "WRN"},
		{"INF INFO INFORMATION", "INF"},
		{"DBG DEBUG", "DBG"},
		{"VRB VERBOSE", "VRB"},
		{"TRC TRACE", "TRC"},
	} {
		for _, level := range strings.Fields(tt.levels) {
			line := "[2026-12-22 13:02:47.254 EST " + level + "] msg"
			if got := parseLogColumns(line, false); got.level != tt.want || got.message != "msg" {
				t.Errorf("parseLogColumns(%q) = %+v, want level %q and msg", line, got, tt.want)
			}
		}
	}
}
