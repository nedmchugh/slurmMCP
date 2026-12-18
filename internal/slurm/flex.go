// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package slurm

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"
)

// The flex* types decode values whose JSON representation differs between
// Slurm releases. Each accepts every form seen so far and degrades to "unset"
// for anything else instead of failing the whole document, because a single
// odd field should not hide an otherwise readable node or job list.

// Slurm's sentinel values for "not set" and "infinite" in 32- and 64-bit
// fields. Releases before data_parser v0.0.39 emit them as plain numbers.
const (
	noVal32    = 0xfffffffe
	infinite32 = 0xffffffff
	noVal64    = 0xfffffffffffffffe
	infinite64 = 0xffffffffffffffff
)

// flexNum is a number that may be given as a plain number, a numeric string,
// null, or the {"set": bool, "infinite": bool, "number": n} object used by
// data_parser v0.0.39 and later.
type flexNum struct {
	Set      bool
	Infinite bool
	Value    float64
}

// UnmarshalJSON implements json.Unmarshaler.
func (f *flexNum) UnmarshalJSON(b []byte) error {
	*f = flexNum{}
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil
	}
	switch b[0] {
	case '{':
		var obj struct {
			Set      *bool           `json:"set"`
			Infinite bool            `json:"infinite"`
			Number   json.RawMessage `json:"number"`
		}
		if json.Unmarshal(b, &obj) != nil {
			return nil
		}
		if obj.Infinite {
			f.Infinite = true
			return nil
		}
		var inner flexNum
		_ = inner.UnmarshalJSON(obj.Number)
		if obj.Set != nil && !*obj.Set {
			return nil
		}
		*f = inner
	case '"':
		var s string
		if json.Unmarshal(b, &s) != nil {
			return nil
		}
		f.fromString(s)
	case 't', 'f', 'n', '[':
		// Booleans, null and arrays carry no usable number.
	default:
		f.fromNumberText(string(b))
	}
	return nil
}

// fromNumberText parses a JSON number. Integers are checked against the
// sentinels before conversion to float64, which cannot tell NO_VAL64 and
// INFINITE64 apart.
func (f *flexNum) fromNumberText(s string) {
	if u, err := strconv.ParseUint(s, 10, 64); err == nil {
		switch u {
		case noVal32, noVal64:
			return
		case infinite32, infinite64:
			f.Infinite = true
			return
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	f.Set = true
	f.Value = v
}

func (f *flexNum) fromString(s string) {
	s = strings.TrimSpace(s)
	switch strings.ToUpper(s) {
	case "INFINITE", "UNLIMITED":
		f.Infinite = true
		return
	}
	f.fromNumberText(s)
}

// Int returns the value as an int64, or 0 when unset or infinite.
func (f flexNum) Int() int64 {
	if !f.Set || f.Infinite {
		return 0
	}
	if f.Value > math.MaxInt64 || f.Value < math.MinInt64 {
		return 0
	}
	return int64(f.Value)
}

// IntPtr returns the value, or nil when unset or infinite.
func (f flexNum) IntPtr() *int64 {
	if !f.Set || f.Infinite {
		return nil
	}
	v := f.Int()
	return &v
}

// Time interprets the value as a Unix timestamp; zero and unset give nil.
func (f flexNum) Time() *time.Time {
	v := f.Int()
	if v <= 0 {
		return nil
	}
	t := time.Unix(v, 0).UTC()
	return &t
}

// flexString accepts a string, a number, null, or an array of strings
// (joined with ","). Objects decode as the empty string.
type flexString string

// UnmarshalJSON implements json.Unmarshaler.
func (f *flexString) UnmarshalJSON(b []byte) error {
	*f = ""
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil
	}
	switch b[0] {
	case '"':
		var s string
		if json.Unmarshal(b, &s) == nil {
			*f = flexString(s)
		}
	case '[':
		var ss flexStrings
		if ss.UnmarshalJSON(b) == nil {
			*f = flexString(strings.Join(ss, ","))
		}
	case '{', 'n', 't', 'f':
	default:
		*f = flexString(b)
	}
	return nil
}

// flexStrings accepts an array of strings, a single string, or null.
// A comma-separated string is split, because older releases report lists
// such as partitions and features that way.
type flexStrings []string

// UnmarshalJSON implements json.Unmarshaler.
func (f *flexStrings) UnmarshalJSON(b []byte) error {
	*f = nil
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil
	}
	switch b[0] {
	case '[':
		var raw []json.RawMessage
		if json.Unmarshal(b, &raw) != nil {
			return nil
		}
		for _, r := range raw {
			var s flexString
			_ = s.UnmarshalJSON(r)
			if s != "" {
				*f = append(*f, string(s))
			}
		}
	case '"':
		var s string
		if json.Unmarshal(b, &s) == nil {
			*f = splitList(s)
		}
	}
	return nil
}

// flexExitCode accepts an exit code as a raw wait(2) status number (older
// squeue), an object {"status": ..., "return_code": n, "signal": {"id": n}}
// (sacct, and squeue from data_parser v0.0.39), or null.
type flexExitCode struct {
	Set    bool
	Code   int64
	Signal int64
}

// UnmarshalJSON implements json.Unmarshaler.
func (f *flexExitCode) UnmarshalJSON(b []byte) error {
	*f = flexExitCode{}
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil
	}
	if b[0] == '{' {
		var obj struct {
			ReturnCode flexNum `json:"return_code"`
			Signal     struct {
				ID flexNum `json:"id"`
			} `json:"signal"`
		}
		if json.Unmarshal(b, &obj) != nil {
			return nil
		}
		f.Set = obj.ReturnCode.Set || obj.Signal.ID.Set
		f.Code = obj.ReturnCode.Int()
		f.Signal = obj.Signal.ID.Int()
		return nil
	}
	var n flexNum
	_ = n.UnmarshalJSON(b)
	if n.Set {
		status := n.Int()
		f.Set = true
		f.Code = (status >> 8) & 0xff
		f.Signal = status & 0x7f
	}
	return nil
}

// String formats the exit code as sacct does: "code:signal".
func (f flexExitCode) String() string {
	if !f.Set {
		return ""
	}
	return strconv.FormatInt(f.Code, 10) + ":" + strconv.FormatInt(f.Signal, 10)
}

// splitList splits a comma-separated list, dropping empty items and the
// "(null)" placeholder Slurm prints for empty lists.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" && p != "(null)" {
			out = append(out, p)
		}
	}
	return out
}
