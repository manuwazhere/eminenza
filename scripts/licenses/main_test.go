package main

import (
	"bytes"
	"os"
	"slices"
	"testing"
)

// What goes in the binary, for both architectures, is in the file, with its
// version and its text: a new dependency, or a new embedded file, fails here.
func TestTheFileSaysWhatTheBinaryHas(t *testing.T) {
	want, err := generate("../..")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../" + outName)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is not what the binary has: run «go run ./scripts/licenses» from the root and look at the difference", outName)
	}
}

func TestClassify(t *testing.T) {
	for text, want := range map[string][]string{
		"Permission is hereby granted, free of charge, to any\nperson obtaining a copy": {"MIT"},
		"Redistribution and use in source and binary forms, with":                       {"BSD-2-Clause"},
		"Redistribution and use in source and binary forms ... endorse or promote":      {"BSD-3-Clause"},
		"GNU GENERAL PUBLIC LICENSE Version 2, June 1991":                               nil,
		"All rights reserved.": nil,
	} {
		if got := classify(text); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}
