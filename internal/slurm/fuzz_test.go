// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Fuzz targets for every parser. Each is seeded with all recorded fixture
// output, so mutations start from realistic documents. Beyond "never
// panics", they check simple invariants of successful parses.

func addFixtureSeeds(f *testing.F, suffix string) {
	f.Helper()
	files, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "slurm-*", "*"+suffix))
	for _, file := range files {
		if b, err := os.ReadFile(file); err == nil {
			f.Add(b)
		}
	}
	f.Add([]byte(""))
	f.Add([]byte("{}"))
	f.Add([]byte(`{"nodes":[{"name":"x","state":["IDLE"]}],"jobs":[{"job_id":1}]}`))
}

func FuzzParseNodesJSON(f *testing.F) {
	addFixtureSeeds(f, "-json.out")
	f.Fuzz(func(t *testing.T, data []byte) {
		nodes, err := ParseNodesJSON(data)
		if err != nil {
			return
		}
		for _, n := range nodes {
			if n.Name == "" || n.BaseState == "" || !strings.HasPrefix(n.State, n.BaseState) || n.Partitions == nil {
				t.Fatalf("bad node %+v", n)
			}
		}
	})
}

func FuzzParseNodesText(f *testing.F) {
	addFixtureSeeds(f, "-text.out")
	f.Fuzz(func(t *testing.T, data []byte) {
		nodes, err := ParseNodesText(data, time.UTC)
		if err != nil {
			return
		}
		seen := map[string]bool{}
		for _, n := range nodes {
			if n.Name == "" || n.BaseState == "" || seen[n.Name] {
				t.Fatalf("bad or duplicate node %+v", n)
			}
			seen[n.Name] = true
		}
	})
}

func FuzzParseJobsJSON(f *testing.F) {
	addFixtureSeeds(f, "-json.out")
	now := time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, data []byte) {
		jobs, err := ParseJobsJSON(data, now)
		if err != nil {
			return
		}
		for _, j := range jobs {
			if j.JobID == "" || j.ElapsedSeconds < 0 || j.Source != "squeue" {
				t.Fatalf("bad job %+v", j)
			}
		}
	})
}

func FuzzParseJobsText(f *testing.F) {
	addFixtureSeeds(f, "-text.out")
	f.Fuzz(func(t *testing.T, data []byte) {
		jobs, err := ParseJobsText(data, time.UTC)
		if err != nil {
			return
		}
		for _, j := range jobs {
			if j.JobID == "" || j.ElapsedSeconds < 0 {
				t.Fatalf("bad job %+v", j)
			}
		}
	})
}

func FuzzParseSacctJSON(f *testing.F) {
	addFixtureSeeds(f, "-json.out")
	f.Fuzz(func(t *testing.T, data []byte) {
		jobs, err := ParseSacctJSON(data)
		if err != nil {
			return
		}
		for _, j := range jobs {
			if j.JobID == "" || j.Source != "sacct" {
				t.Fatalf("bad job %+v", j)
			}
		}
	})
}

func FuzzParseSacctText(f *testing.F) {
	addFixtureSeeds(f, "-text.out")
	f.Fuzz(func(t *testing.T, data []byte) {
		jobs, err := ParseSacctText(data, time.UTC)
		if err != nil {
			return
		}
		for _, j := range jobs {
			if j.JobID == "" || j.Elapsed == "" {
				t.Fatalf("bad job %+v", j)
			}
		}
	})
}

func FuzzParseSmallOutputs(f *testing.F) {
	for _, s := range []string{"slurm 24.11.5", "Slurmctld(primary) at c is UP", "42;cluster", "", "\x00"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if v, err := ParseVersion(data); err == nil && (v.Raw == "" || v.Major < 0 || v.Minor < 0) {
			t.Fatalf("bad version %+v", v)
		}
		_, _, _ = ParsePing(data)
		if id, _, err := ParseSbatch(data); err == nil && id == "" {
			t.Fatal("empty job ID accepted")
		}
		_ = stderrExcerpt(data)
		_ = classify(cmdSqueue, string(data))
	})
}

func FuzzNodeState(f *testing.F) {
	for _, s := range []string{"IDLE+DRAIN", "draining", "down*", "idle~#", "MIXED", "", "+", "*~"} {
		f.Add(s, 2, 4)
	}
	f.Fuzz(func(t *testing.T, state string, alloc, total int) {
		base, flags := normalizeNodeState([]string{state}, alloc, total)
		if !baseStates[base] {
			t.Fatalf("base %q is not a base state", base)
		}
		seen := map[string]bool{}
		for _, fl := range flags {
			if fl == "" || seen[fl] || baseStates[fl] {
				t.Fatalf("bad flags %q", flags)
			}
			seen[fl] = true
		}
	})
}

func FuzzParseDuration(f *testing.F) {
	for _, s := range []string{"1-02:03:04", "5", "10:30", "UNLIMITED", "", "1-", "::"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		secs, inf, ok := parseDuration(s)
		if secs < 0 || (inf && secs != 0) || (!ok && (secs != 0 || inf)) {
			t.Fatalf("parseDuration(%q) = %d %v %v", s, secs, inf, ok)
		}
	})
}

// FuzzValidators checks that anything a validator accepts is safe to pass
// as an argument: it cannot be read as an option, contains no whitespace,
// shell metacharacters or Key=value separators.
func FuzzValidators(f *testing.F) {
	for _, s := range append([]string{"1234_5", "c1", "debug", "alice"}, injection...) {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		check := func(name string, err error) {
			if err != nil {
				return
			}
			if s == "" || strings.HasPrefix(s, "-") || strings.ContainsAny(s, " \t\r\n=;|&$`'\"\\()<>*?[]{}!,\x00") {
				t.Fatalf("%s accepted unsafe value %q", name, s)
			}
		}
		check("job ID", ValidateJobID(s))
		check("node", ValidateNodeName(s))
		check("partition", ValidatePartition(s))
		check("user", ValidateUser(s))
		if r, err := ValidateReason(s); err == nil && (r == "" || strings.ContainsAny(r, "\n\r\x00")) {
			t.Fatalf("reason accepted %q", s)
		}
	})
}
