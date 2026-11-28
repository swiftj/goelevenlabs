package server

import "testing"

func TestNameOrRejectsDotNames(t *testing.T) {
	for _, n := range []string{"..", ".", " . ", ""} {
		if got := nameOr(n, "song"); got != "song" {
			t.Errorf("nameOr(%q) = %q, want song", n, got)
		}
	}
	if got := nameOr("..", ".."); got != "output" {
		t.Errorf("nameOr(.., ..) = %q, want output", got)
	}
	if got := nameOr("a/../b", "x"); got != "a_.._b" {
		t.Errorf("separators must be replaced: %q", got)
	}
}
