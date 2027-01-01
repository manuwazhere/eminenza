//go:build race

package subs

// Under the race detector everything is some thirty times slower: there the
// slow inputs are only run, the measure is the one of the plain test.
const slowSize = 1 << 14
