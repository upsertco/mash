package action

import (
	"testing"
	"time"
)

const day = 24 * time.Hour

func TestParseSLAReadsALengthOrNone(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"90m":   90 * time.Minute,
		"2h":    2 * time.Hour,
		"24h":   day,
		"3d":    3 * day,
		"1w":    7 * day,
		" 5D ":  5 * day,
		"3 d":   3 * day,
		"365d":  MaxSLA,
		"none":  0,
		" None": 0,
	} {
		if got, ok := ParseSLA(in); !ok || got != want {
			t.Errorf("%q → %v, %v; want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "h", "soon", "0h", "-2h", "2", "1.5h", "2y", "366d", "53w", "99999999999999999999h", "none!"} {
		if got, ok := ParseSLA(in); ok {
			t.Errorf("%q → %v, and shouldn't be a length", in, got)
		}
	}
}

func TestAnSLAIsNamedInItsLongestWholeUnit(t *testing.T) {
	for _, tt := range []struct {
		d           time.Duration
		short, name string
	}{
		{2 * time.Hour, "2h", "2 hours"},
		{time.Hour, "1h", "1 hour"},
		{day, "1d", "1 day"},
		{36 * time.Hour, "36h", "36 hours"},
		{3 * day, "3d", "3 days"},
		{7 * day, "1w", "1 week"},
		{14 * day, "2w", "2 weeks"},
		{10 * day, "10d", "10 days"},
		{90 * time.Minute, "90m", "90 minutes"},
	} {
		if got := SLAShort(tt.d); got != tt.short {
			t.Errorf("SLAShort(%v) = %q, want %q", tt.d, got, tt.short)
		}
		if got := SLAName(tt.d); got != tt.name {
			t.Errorf("SLAName(%v) = %q, want %q", tt.d, got, tt.name)
		}
		// What it's written as reads back as the same length.
		if back, ok := ParseSLA(SLAShort(tt.d)); !ok || back != tt.d {
			t.Errorf("%q reads back as %v, %v", SLAShort(tt.d), back, ok)
		}
	}
	if got := SLAShort(0); got != NoSLA {
		t.Errorf("SLAShort(0) = %q", got)
	}
}

func TestPrioritiesAreInLinearsOrderWithItsNumbers(t *testing.T) {
	for i, p := range Priorities {
		if int(p.LinearValue()) != i || PriorityOf(uint8(i)) != p {
			t.Errorf("%s is %d, at %d", p, p.LinearValue(), i)
		}
	}
	if PriorityNone.Title() != "No priority" || PriorityUrgent.Title() != "Urgent" {
		t.Errorf("titles: %q, %q", PriorityNone.Title(), PriorityUrgent.Title())
	}
}

func TestDescribeSaysWhatAnSLAStepDoes(t *testing.T) {
	got := Describe([]Step{{Kind: StepSLA, SLA: day}, {Kind: StepSLA}, {Kind: StepAsk, Ask: AskSLA}})
	if want := "SLA 1d, SLA removed, sla…"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
