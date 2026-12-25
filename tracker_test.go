package main

import (
	"testing"
	"time"
)

func TestNormalRequestBlocksOverflowUntilIdleAfterCompletion(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	tracker := newIdleTracker([]string{"oMLX-Ultra"}, func() time.Time { return now }, false)

	now = now.Add(10 * time.Minute)
	if eligible, _ := tracker.canOverflow("oMLX-Ultra", 10*time.Minute); !eligible {
		t.Fatal("provider should initially be eligible")
	}

	attempt := tracker.beginNormalPending("oMLX-Ultra")
	if eligible, _ := tracker.canOverflow("oMLX-Ultra", 10*time.Minute); eligible {
		t.Fatal("normal request arrival did not immediately block overflow")
	}
	tracker.activate(attempt)

	now = now.Add(10 * time.Minute)
	if eligible, _ := tracker.canOverflow("oMLX-Ultra", 10*time.Minute); eligible {
		t.Fatal("active normal request did not block overflow")
	}
	tracker.finish(attempt)
	if eligible, _ := tracker.canOverflow("oMLX-Ultra", 10*time.Minute); eligible {
		t.Fatal("overflow resumed before the post-completion idle threshold")
	}

	now = now.Add(10 * time.Minute)
	if eligible, _ := tracker.canOverflow("oMLX-Ultra", 10*time.Minute); !eligible {
		t.Fatal("overflow did not resume when the post-completion idle threshold elapsed")
	}
}

func TestOverflowCompletionDoesNotResetIdleTime(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	tracker := newIdleTracker([]string{"oMLX-Ultra"}, func() time.Time { return now }, false)

	now = now.Add(10 * time.Minute)
	if eligible, _ := tracker.canOverflow("oMLX-Ultra", 10*time.Minute); !eligible {
		t.Fatal("provider should be eligible after ten minutes without normal requests")
	}

	attempt := tracker.beginOverflow("oMLX-Ultra")
	now = now.Add(time.Minute)
	tracker.finish(attempt)

	if eligible, _ := tracker.canOverflow("oMLX-Ultra", 10*time.Minute); !eligible {
		t.Fatal("overflow completion reset the idle timer; it must leave the provider eligible")
	}
}

func TestAssumeIdleOnStartAllowsImmediateOverflow(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	tracker := newIdleTracker([]string{"oMLX-Ultra"}, func() time.Time { return now }, true)

	if eligible, _ := tracker.canOverflow("oMLX-Ultra", 10*time.Minute); !eligible {
		t.Fatal("assume-idle-on-start should allow overflow before any normal request is observed")
	}
}
