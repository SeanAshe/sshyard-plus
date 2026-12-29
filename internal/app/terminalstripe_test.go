package app

import (
	"testing"

	"github.com/Licoy/sshyard/internal/theme"
)

func TestTerminalStripePaint(t *testing.T) {
	for _, dark := range []bool{false, true} {
		pal := theme.For(theme.Auto, dark).Terminal
		stripe := pal.Stripe()
		if stripe == pal.Background {
			t.Errorf("dark %v stripe equals background %v", dark, pal.Background)
		}
		if stripe != pal.Background.Mix(pal.Foreground, 0.03) {
			t.Errorf("dark %v stripe %v, want a step from background toward foreground", dark, stripe)
		}
	}
}

func TestTerminalStripeSettings(t *testing.T) {
	a, _ := newTestApp(t)
	if !a.Settings().TerminalStripe {
		t.Fatal("striped background must default on")
	}
	a.settings.TerminalStripe = false
	if a.Settings().TerminalStripe {
		t.Fatal("striped background stayed on")
	}
}
