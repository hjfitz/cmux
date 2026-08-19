package daemon

import (
	"testing"

	"github.com/hjfitz/cmux/internal/proto"
)

func TestUsageCrossingFiresAt80(t *testing.T) {
	fired, five, _ := usageCrossings(0, 0, proto.UsageInfo{FiveHourPct: 82})
	if len(fired) != 1 || fired[0].Meter != "five_hour" || fired[0].Threshold != 80 || five != 1 {
		t.Fatalf("fired = %+v (band %d), want one five_hour/80", fired, five)
	}
}

func TestUsageJumpPast95FiresOnceAtTheTop(t *testing.T) {
	fired, _, _ := usageCrossings(0, 0, proto.UsageInfo{FiveHourPct: 97})
	if len(fired) != 1 || fired[0].Threshold != 95 {
		t.Fatalf("fired = %+v, want a single 95 crossing", fired)
	}
}

func TestUsageSteadyInsideABandFiresNothing(t *testing.T) {
	fired, _, _ := usageCrossings(1, 0, proto.UsageInfo{FiveHourPct: 88})
	if len(fired) != 0 {
		t.Fatalf("fired = %+v, want none while steady in band", fired)
	}
}

func TestUsageResetRearmsTheBand(t *testing.T) {
	_, five, _ := usageCrossings(2, 0, proto.UsageInfo{FiveHourPct: 3}) // window reset
	fired, _, _ := usageCrossings(five, 0, proto.UsageInfo{FiveHourPct: 85})
	if len(fired) != 1 || fired[0].Threshold != 80 {
		t.Fatalf("fired = %+v, want a fresh 80 crossing after reset", fired)
	}
}

func TestUsageMetersFireIndependently(t *testing.T) {
	fired, _, _ := usageCrossings(0, 0, proto.UsageInfo{FiveHourPct: 85, SevenDayPct: 96})
	if len(fired) != 2 || fired[0].Meter != "five_hour" || fired[1].Meter != "seven_day" {
		t.Fatalf("fired = %+v, want both meters", fired)
	}
}
