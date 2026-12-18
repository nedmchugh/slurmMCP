// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestFlexNum(t *testing.T) {
	tests := []struct {
		in       string
		set, inf bool
		val      float64
	}{
		{`42`, true, false, 42},
		{`-3`, true, false, -3},
		{`1.5`, true, false, 1.5},
		{`"17"`, true, false, 17},
		{`"UNLIMITED"`, false, true, 0},
		{`"infinite"`, false, true, 0},
		{`null`, false, false, 0},
		{`true`, false, false, 0},
		{`[1]`, false, false, 0},
		{`"abc"`, false, false, 0},
		{`{"set":true,"infinite":false,"number":1440}`, true, false, 1440},
		{`{"set":false,"infinite":false,"number":5}`, false, false, 0},
		{`{"set":false,"infinite":true,"number":0}`, false, true, 0},
		{`{"set":true,"infinite":true,"number":0}`, false, true, 0},
		{`{"number":7}`, true, false, 7},
		{`{"set":true,"number":"x"}`, false, false, 0},
		{`{"broken"`, false, false, 0},
		{`4294967294`, false, false, 0},           // NO_VAL
		{`4294967295`, false, true, 0},            // INFINITE
		{`18446744073709551614`, false, false, 0}, // NO_VAL64
		{`18446744073709551615`, false, true, 0},  // INFINITE64
		{`1e999`, false, false, 0},
	}
	for _, tt := range tests {
		var f flexNum
		if err := f.UnmarshalJSON([]byte(tt.in)); err != nil {
			t.Errorf("%s: unexpected error %v", tt.in, err)
			continue
		}
		if f.Set != tt.set || f.Infinite != tt.inf || f.Value != tt.val {
			t.Errorf("%s: got %+v, want set=%v inf=%v val=%v", tt.in, f, tt.set, tt.inf, tt.val)
		}
	}
}

func TestFlexNumAccessors(t *testing.T) {
	set := flexNum{Set: true, Value: 1797563734}
	if set.Int() != 1797563734 || *set.IntPtr() != 1797563734 {
		t.Errorf("Int/IntPtr wrong: %v", set)
	}
	if got := set.Time(); got == nil || !got.Equal(time.Unix(1797563734, 0)) {
		t.Errorf("Time = %v", got)
	}
	for _, f := range []flexNum{{}, {Infinite: true}, {Set: true, Value: 0}, {Set: true, Value: 1e300}} {
		if f.Time() != nil {
			t.Errorf("%+v: Time should be nil", f)
		}
	}
	if (flexNum{Infinite: true}).IntPtr() != nil || (flexNum{}).IntPtr() != nil {
		t.Error("IntPtr of unset/infinite should be nil")
	}
	if (flexNum{Set: true, Value: 1e300}).Int() != 0 {
		t.Error("out-of-range Int should be 0")
	}
}

func TestFlexString(t *testing.T) {
	tests := map[string]string{
		`"abc"`:      "abc",
		`12`:         "12",
		`null`:       "",
		`{"a":1}`:    "",
		`["a","b"]`:  "a,b",
		`[]`:         "",
		`true`:       "",
		`"x\u0000y"`: "x\x00y",
	}
	for in, want := range tests {
		var s flexString
		if err := json.Unmarshal([]byte(in), &s); err != nil || string(s) != want {
			t.Errorf("%s: got %q, %v; want %q", in, s, err, want)
		}
	}
}

func TestFlexStrings(t *testing.T) {
	tests := map[string][]string{
		`["IDLE","DRAIN"]`: {"IDLE", "DRAIN"},
		`"idle"`:           {"idle"},
		`"debug,long"`:     {"debug", "long"},
		`"(null)"`:         nil,
		`null`:             nil,
		`[1,"a",null,{}]`:  {"1", "a"},
		`{}`:               nil,
		`[`:                nil,
	}
	for in, want := range tests {
		var s flexStrings
		_ = s.UnmarshalJSON([]byte(in))
		if !reflect.DeepEqual([]string(s), want) {
			t.Errorf("%s: got %q, want %q", in, s, want)
		}
	}
}

func TestFlexExitCode(t *testing.T) {
	tests := map[string]string{
		`768`:  "3:0", // wait status: exit code 3
		`9`:    "0:9", // killed by signal 9
		`0`:    "0:0",
		`null`: "",
		`{"status":["ERROR"],"return_code":{"set":true,"infinite":false,"number":3},"signal":{"id":{"set":false,"infinite":false,"number":0},"name":""}}`: "3:0",
		`{"status":"SUCCESS","return_code":0}`: "0:0",
		`{"status":["SIGNALED"],"return_code":{"set":true,"number":0},"signal":{"id":{"set":true,"number":15}}}`: "0:15",
		`{"status":"x"}`: "",
		`"weird"`:        "",
		`{bad`:           "",
	}
	for in, want := range tests {
		var e flexExitCode
		_ = e.UnmarshalJSON([]byte(in))
		if got := e.String(); got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}

func TestSplitList(t *testing.T) {
	if got := splitList(" a, b ,,(null), c"); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Errorf("got %q", got)
	}
	if got := splitList(""); got != nil {
		t.Errorf("got %q", got)
	}
}
