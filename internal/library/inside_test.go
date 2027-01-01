package library

import "testing"

func TestInside(t *testing.T) {
	for _, c := range []struct {
		path string
		want bool
	}{
		{"/mnt/dl/Film", true},
		{"/mnt/dl/Film/a.mkv", true},
		{"/mnt/dl/", false},
		{"/mnt/dl", false},
		{"/mnt/dl2/Film", false},
		{"/mnt/dl/../movies", false},
		{"/mnt", false},
		{"dl/Film", false},
		{"", false},
		{"/mnt/dl/..Film", true}, // a name, not a parent
	} {
		if got := Inside("/mnt/dl", c.path); got != c.want {
			t.Errorf("Inside(/mnt/dl, %q) = %v, want %v", c.path, got, c.want)
		}
	}
	if Inside("dl", "dl/Film") {
		t.Error("relative save path accepted")
	}
}
