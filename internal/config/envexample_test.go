package config

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
)

// .env.example is read by systemd (EnvironmentFile) as well as by people: a
// comment after a value would become part of it. Comments go on their own
// line, and the file loads as it is.
func TestEnvExample(t *testing.T) {
	f, err := os.Open("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	values := map[string]string{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		switch {
		case line == "", strings.HasPrefix(line, "#"):
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || key != strings.TrimSpace(key) || key == "" {
			t.Errorf("line %d: not KEY=value: %q", n, line)
			continue
		}
		if strings.Contains(value, "#") || value != strings.TrimSpace(value) {
			t.Errorf("line %d: %s has a comment or spaces in its value: %q", n, key, value)
		}
		if _, dup := values[key]; dup {
			t.Errorf("line %d: %s is set twice", n, key)
		}
		values[key] = value
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(func(k string) string { return values[k] }); err != nil {
		t.Errorf(".env.example does not load: %v", err)
	}
	// Keys (what the tests of the commands empty) are the variables of the file.
	for _, k := range Keys() {
		if _, ok := values[k]; !ok {
			t.Errorf("%s is read by Load but not in .env.example", k)
		}
	}
	for k := range values {
		if !slices.Contains(Keys(), k) {
			t.Errorf("%s is in .env.example but Load does not read it", k)
		}
	}

	// The configuration section of docs/note/progetto.md describes the same
	// variables, no more and no fewer.
	if _, err := os.Stat("../../docs/note"); errors.Is(err, fs.ErrNotExist) {
		t.Skip("no docs/note: the public copy of the repository does not have the notes")
	}
	const docFile = "docs/note/progetto.md"
	doc, err := os.ReadFile("../../" + docFile)
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(doc), "\n## Configurazione")
	if !ok {
		t.Fatalf("%s has no section «Configurazione»", docFile)
	}
	section, _, _ = strings.Cut(section, "\n## ")
	described := map[string]bool{}
	for _, line := range strings.Split(section, "\n") {
		key, _, ok := strings.Cut(line, "=")
		if !ok || key != strings.ToUpper(key) || strings.ContainsAny(key, " `#-*") {
			continue
		}
		described[key] = true
		if _, ok := values[key]; !ok {
			t.Errorf("%s is in %s but not in .env.example", key, docFile)
		}
	}
	if len(described) == 0 {
		t.Fatalf("no variable found in the section «Configurazione» of %s", docFile)
	}
	for k := range values {
		if !described[k] {
			t.Errorf("%s is in .env.example but not in %s", k, docFile)
		}
	}
}
