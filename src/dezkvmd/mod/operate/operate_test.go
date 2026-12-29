package operate

import "testing"

// TestStopForgetsPictures checks that nothing is left of a deleted token.
func TestStopForgetsPictures(t *testing.T) {
	o := New(Options{})
	o.seen["one p1"], o.seen["two p1"] = &look{}, &look{}
	o.Stop("one", ErrRemoved)
	if len(o.seen) != 1 || o.seen["two p1"] == nil {
		t.Fatalf("left: %v", o.seen)
	}
}
