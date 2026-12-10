package store

import "testing"

func TestMaxConsoleTakesTheHigherLevel(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		{ConsoleNone, ConsoleViewer, ConsoleViewer},
		{ConsoleAdmin, ConsoleViewer, ConsoleAdmin},
		{ConsoleViewer, ConsoleOwner, ConsoleOwner},
		{ConsoleNone, ConsoleNone, ConsoleNone},
		{"", ConsoleViewer, ConsoleViewer},
		{"nonsense", ConsoleNone, ConsoleNone},
	} {
		if got := MaxConsole(c.a, c.b); got != c.want {
			t.Errorf("MaxConsole(%q, %q) = %q, want %q", c.a, c.b, got, c.want)
		}
	}
}
