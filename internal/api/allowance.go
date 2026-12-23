package api

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Window is a snapshot of a provider limit, independent of worker time.
type Window struct {
	Left  float64   `json:"remaining_pct"`
	Reset time.Time `json:"resets_at"`
}
type Allowance struct {
	At   time.Time `json:"observed_at"`
	Five *Window   `json:"five_hour,omitempty"`
	Week *Window   `json:"seven_day,omitempty"`
}

func (a *Allowance) Fresh(now time.Time) *Allowance {
	if a == nil || a.At.After(now.Add(time.Minute)) || now.Sub(a.At) >= 10*time.Minute {
		return nil
	}
	copy := *a
	for _, w := range []**Window{&copy.Five, &copy.Week} {
		if *w != nil && (!(*w).Reset.After(now) || (*w).Left < 0 || (*w).Left > 100 || math.IsNaN((*w).Left)) {
			*w = nil
		}
	}
	if copy.Five == nil && copy.Week == nil {
		return nil
	}
	return &copy
}

func (a *Allowance) String() string {
	if a == nil {
		return "unknown"
	}
	var parts []string
	for i, w := range []*Window{a.Five, a.Week} {
		if w == nil {
			continue
		}
		value := fmt.Sprintf("%.1f", w.Left)
		if w.Left > 0 && w.Left < 0.1 {
			value = "<0.1"
		}
		parts = append(parts, fmt.Sprintf("%s %s%%", []string{"5h", "7d"}[i], strings.TrimSuffix(value, ".0")))
	}
	return strings.Join(parts, " / ")
}

// Reserve is optional. Zero remaining always blocks dispatch.
func (a *Allowance) Block(reserve *int) string {
	if a == nil {
		if reserve != nil {
			return "allowance unknown"
		}
		return ""
	}
	for _, w := range []*Window{a.Five, a.Week} {
		if w == nil {
			continue
		}
		if w.Left <= 0 {
			return "provider limit reached"
		}
		if reserve != nil && w.Left <= float64(*reserve) {
			return "provider reserve"
		}
	}
	return ""
}

type Beat struct {
	Allowance *Allowance `json:"allowance,omitempty"`
}
