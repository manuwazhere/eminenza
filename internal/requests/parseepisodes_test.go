package requests

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// What a person writes in the form is read or refused, and never keeps the
// service busy: the largest number there is made a loop with no end that
// filled the memory (review of message 548, 6).
func TestParseEpisodes(t *testing.T) {
	for in, want := range map[string][]int{
		"1": {1}, "1,2,3": {1, 2, 3}, "1-6": {1, 2, 3, 4, 5, 6}, " 1-3 , 5 ": {1, 2, 3, 5}, "9999": {9999}, "9998-9999": {9998, 9999},
		"": nil, "x": nil, "0": nil, "-1": nil, "3-1": nil, "1-": nil, "1-300": nil, "10000": nil, "9999-10001": nil,
		"9223372036854775807": nil, "9223372036854775800-9223372036854775807": nil, "99999999999999999999": nil,
		strings.Repeat("1-201,", 6) + "1": nil,
	} {
		type read struct {
			eps []int
			err error
		}
		done := make(chan read, 1)
		go func() {
			eps, err := ParseEpisodes(in)
			done <- read{eps, err}
		}()
		select {
		case r := <-done:
			if (r.err != nil) != (want == nil) || !slices.Equal(r.eps, want) {
				t.Errorf("%q = %v, %v; want %v", in, r.eps, r.err, want)
			}
		case <-time.After(200 * time.Millisecond):
			panic("ParseEpisodes(" + in + ") does not end") // the goroutine would fill the memory
		}
	}
}
