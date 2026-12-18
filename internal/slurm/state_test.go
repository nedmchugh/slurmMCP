// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"reflect"
	"testing"
	"time"
)

func TestNormalizeNodeState(t *testing.T) {
	tests := []struct {
		name       string
		tokens     []string
		alloc, tot int
		wantBase   string
		wantFlags  []string
		wantJoined string
	}{
		{"json idle", []string{"IDLE"}, 0, 4, "IDLE", nil, "IDLE"},
		{"json alloc drain", []string{"ALLOCATED", "DRAIN"}, 4, 4, "ALLOCATED", []string{"DRAIN"}, "ALLOCATED+DRAIN"},
		{"json flag first", []string{"DRAIN", "MIXED"}, 2, 4, "MIXED", []string{"DRAIN"}, "MIXED+DRAIN"},
		{"json not responding", []string{"UNKNOWN", "NOT_RESPONDING"}, 0, 4, "UNKNOWN", []string{"NOT_RESPONDING"}, "UNKNOWN+NOT_RESPONDING"},
		{"older json lowercase plus flags", []string{"idle", "DRAIN"}, 0, 4, "IDLE", []string{"DRAIN"}, "IDLE+DRAIN"},
		{"scontrol compound", []string{"IDLE+DRAIN"}, 0, 4, "IDLE", []string{"DRAIN"}, "IDLE+DRAIN"},
		{"scontrol mixed drain", []string{"MIXED+DRAIN"}, 2, 4, "MIXED", []string{"DRAIN"}, "MIXED+DRAIN"},
		{"down star", []string{"DOWN*"}, 0, 4, "DOWN", []string{"NOT_RESPONDING"}, "DOWN+NOT_RESPONDING"},
		{"down star drain", []string{"DOWN*+DRAIN"}, 0, 4, "DOWN", []string{"NOT_RESPONDING", "DRAIN"}, "DOWN+NOT_RESPONDING+DRAIN"},
		{"sinfo drained", []string{"drained"}, 0, 4, "IDLE", []string{"DRAIN"}, "IDLE+DRAIN"},
		{"sinfo drained star", []string{"drained*"}, 0, 4, "IDLE", []string{"NOT_RESPONDING", "DRAIN"}, "IDLE+NOT_RESPONDING+DRAIN"},
		{"sinfo draining full", []string{"draining"}, 4, 4, "ALLOCATED", []string{"DRAIN"}, "ALLOCATED+DRAIN"},
		{"sinfo draining partial", []string{"draining"}, 1, 4, "MIXED", []string{"DRAIN"}, "MIXED+DRAIN"},
		{"sinfo idle powered down", []string{"idle~"}, 0, 4, "IDLE", []string{"POWERED_DOWN"}, "IDLE+POWERED_DOWN"},
		{"sinfo alloc", []string{"alloc"}, 4, 4, "ALLOCATED", nil, "ALLOCATED"},
		{"sinfo completing", []string{"completing"}, 4, 4, "ALLOCATED", []string{"COMPLETING"}, "ALLOCATED+COMPLETING"},
		{"sinfo unknown star", []string{"unknown*"}, 0, 4, "UNKNOWN", []string{"NOT_RESPONDING"}, "UNKNOWN+NOT_RESPONDING"},
		{"sinfo maint", []string{"maint"}, 0, 4, "IDLE", []string{"MAINTENANCE"}, "IDLE+MAINTENANCE"},
		{"sinfo inval", []string{"inval"}, 0, 4, "UNKNOWN", []string{"INVALID_REG"}, "UNKNOWN+INVALID_REG"},
		{"multiple suffixes", []string{"idle#$"}, 0, 4, "IDLE", []string{"MAINTENANCE", "POWERING_UP"}, "IDLE+MAINTENANCE+POWERING_UP"},
		{"duplicate flags", []string{"IDLE", "DRAIN", "DRAIN"}, 0, 4, "IDLE", []string{"DRAIN"}, "IDLE+DRAIN"},
		{"unknown flag kept", []string{"IDLE", "CLOUD"}, 0, 4, "IDLE", []string{"CLOUD"}, "IDLE+CLOUD"},
		{"empty", nil, 0, 0, "UNKNOWN", nil, "UNKNOWN"},
		{"only suffix", []string{"*"}, 0, 0, "UNKNOWN", []string{"NOT_RESPONDING"}, "UNKNOWN+NOT_RESPONDING"},
		{"blank token", []string{" ", ""}, 0, 0, "UNKNOWN", nil, "UNKNOWN"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base, flags := normalizeNodeState(tt.tokens, tt.alloc, tt.tot)
			if base != tt.wantBase || !reflect.DeepEqual(flags, tt.wantFlags) {
				t.Errorf("got %s %q, want %s %q", base, flags, tt.wantBase, tt.wantFlags)
			}
			if j := joinState(base, flags); j != tt.wantJoined {
				t.Errorf("joinState = %s, want %s", j, tt.wantJoined)
			}
		})
	}
}

func TestNodeMatchesState(t *testing.T) {
	drained := Node{BaseState: NodeIdle, Flags: []string{FlagDrain}}
	draining := Node{BaseState: NodeMixed, Flags: []string{FlagDrain}}
	downNR := Node{BaseState: NodeDown, Flags: []string{FlagNotResponding}}
	alloc := Node{BaseState: NodeAllocated}
	tests := []struct {
		n      Node
		filter string
		want   bool
	}{
		{drained, "", true},
		{drained, "drained", true},
		{drained, "DRAINING", false},
		{drained, "drain", true},
		{drained, "idle", true},
		{draining, "draining", true},
		{draining, "drained", false},
		{draining, "mixed", true},
		{downNR, "down", true},
		{downNR, "not_responding", true},
		{downNR, "idle", false},
		{alloc, "alloc", true},
		{alloc, "allocated", true},
		{alloc, "drain", false},
	}
	for _, tt := range tests {
		if got := nodeMatchesState(tt.n, tt.filter); got != tt.want {
			t.Errorf("nodeMatchesState(%+v, %q) = %v", tt.n, tt.filter, got)
		}
	}
}

func TestNormalizeJobState(t *testing.T) {
	tests := map[string][]string{
		"RUNNING":   {"RUNNING", "COMPLETING"},
		"CANCELLED": {"CANCELLED by 1000"},
		"PENDING":   {"pending"},
		"FAILED":    {"", "FAILED"},
		"REQUEUED":  {"REQUEUED+HOLD"},
		"":          nil,
	}
	for want, in := range tests {
		if got := normalizeJobState(in); got != want {
			t.Errorf("normalizeJobState(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseDuration(t *testing.T) {
	tests := []struct {
		in      string
		secs    int64
		inf, ok bool
	}{
		{"0:08", 8, false, true},
		{"5", 300, false, true},
		{"10:30", 630, false, true},
		{"01:02:03", 3723, false, true},
		{"1-00:00:00", 86400, false, true},
		{"2-03", 2*86400 + 3*3600, false, true},
		{"2-03:04", 2*86400 + 3*3600 + 4*60, false, true},
		{"00:00:01.234", 1, false, true},
		{"UNLIMITED", 0, true, true},
		{"infinite", 0, true, true},
		{"Partition_Limit", 0, false, false},
		{"", 0, false, false},
		{"N/A", 0, false, false},
		{"1:2:3:4", 0, false, false},
		{"x-01:00:00", 0, false, false},
		{"-1", 0, false, false},
		{"1-a", 0, false, false},
		{"99999999999999-00:00:00", 0, false, false},
		{"1:-5", 0, false, false},
	}
	for _, tt := range tests {
		secs, inf, ok := parseDuration(tt.in)
		if secs != tt.secs || inf != tt.inf || ok != tt.ok {
			t.Errorf("parseDuration(%q) = %d %v %v, want %d %v %v", tt.in, secs, inf, ok, tt.secs, tt.inf, tt.ok)
		}
	}
}

func TestFormatDuration(t *testing.T) {
	tests := map[int64]string{0: "00:00:00", 59: "00:00:59", 3723: "01:02:03", 86400: "1-00:00:00", 90061: "1-01:01:01", -5: "00:00:00"}
	for in, want := range tests {
		if got := formatDuration(in); got != want {
			t.Errorf("formatDuration(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestTimeLimits(t *testing.T) {
	if s, m := timeLimit(flexNum{Infinite: true}); s != "UNLIMITED" || m != nil {
		t.Errorf("infinite: %q %v", s, m)
	}
	if s, m := timeLimit(flexNum{Set: true, Value: 90}); s != "01:30:00" || *m != 90 {
		t.Errorf("90 min: %q %v", s, m)
	}
	if s, m := timeLimit(flexNum{}); s != "" || m != nil {
		t.Errorf("unset: %q %v", s, m)
	}
	if s, m := parseTextTimeLimit("1-00:00:00"); s != "1-00:00:00" || *m != 1440 {
		t.Errorf("text 1 day: %q %v", s, m)
	}
	if s, m := parseTextTimeLimit("UNLIMITED"); s != "UNLIMITED" || m != nil {
		t.Errorf("text unlimited: %q %v", s, m)
	}
	if s, m := parseTextTimeLimit("Partition_Limit"); s != "Partition_Limit" || m != nil {
		t.Errorf("text partition limit: %q %v", s, m)
	}
	if s, m := parseTextTimeLimit("N/A"); s != "" || m != nil {
		t.Errorf("text n/a: %q %v", s, m)
	}
}

func TestParseTextTime(t *testing.T) {
	loc := time.FixedZone("PST", -8*3600)
	got := parseTextTime("2026-12-18T03:15:33", loc)
	want := time.Date(2026, 12, 18, 11, 15, 33, 0, time.UTC)
	if got == nil || !got.Equal(want) || got.Location() != time.UTC {
		t.Errorf("got %v, want %v", got, want)
	}
	for _, s := range []string{"N/A", "Unknown", "", "None", "garbage", "2026-13-40T99:99:99"} {
		if parseTextTime(s, loc) != nil {
			t.Errorf("%q should give nil", s)
		}
	}
}
