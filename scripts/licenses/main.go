// Command licenses writes THIRD_PARTY_LICENSES: the name, the version, the
// license and the text of everything of others that ends up in the binary, for
// amd64 and arm64. From the root of the repository:
//
//	go run ./scripts/licenses
//
// Its test fails when the file is not the one it would write, so a dependency
// that is new, or has another version, does not go out without its license.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

const outName = "THIRD_PARTY_LICENSES"

func main() {
	out, err := generate(".")
	if err == nil {
		err = os.WriteFile(outName, out, 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "licenses:", err)
		os.Exit(1)
	}
}

// component is a module in the binary, or a file of others in it.
type component struct {
	name, version, license, source, note string
	files                                []file // the texts, in order
}

type file struct{ name, text string }

// assets are the files of others that go in the binary with go:embed, by
// their path. asset says which files are looked at.
var assets = map[string]component{
	"internal/web/static/htmx.min.js": {name: "htmx", version: "2.0.4", license: "0BSD", source: "https://github.com/bigskysoftware/htmx"},
	"internal/web/static/logo-tmdb.svg": {name: "TMDB logo", version: "-", license: "trademark of TMDB, not covered by the GPL", source: "https://www.themoviedb.org/about/logos-attribution",
		note: "used only to credit TMDB, as its terms ask"},
}

// ours are the embedded files written for Eminenza.
var ours = regexp.MustCompile(`^internal/(web/templates/[a-z]+\.html|web/static/(app|theme)\.css|web/static/(app|downloads|rain|settings|setup)\.js|player/web/(player\.html|static/player\.(css|js))|store/migrations/\d{3}_\w+\.sql|scoring/default_profile\.json)$|^LICENSE$|^THIRD_PARTY_LICENSES$`)

// kinds are the licenses known here, by words of their texts: a text that is
// none of them stops everything, and a person looks at it.
var kinds = []struct {
	name string
	has  []string
}{
	{"MPL-2.0", []string{"mozilla public license", "version 2.0", "exhibit b"}},
	{"Apache-2.0", []string{"apache license", "version 2.0, january 2004"}},
	{"Apache-2.0", []string{"licensed under the apache license, version 2.0"}},
	{"MIT", []string{"permission is hereby granted, free of charge, to any person obtaining a copy"}},
	{"ISC", []string{"permission to use, copy, modify, and", "distribute this software for any purpose with or without fee is hereby granted, provided"}},
	{"BSD-3-Clause", []string{"redistribution and use in source and binary forms", "endorse or promote"}},
	{"BSD-2-Clause", []string{"redistribution and use in source and binary forms"}},
	{"public domain", []string{"public domain"}},
}

// classify names the licenses of a text.
func classify(text string) []string {
	t := strings.ToLower(strings.Join(strings.Fields(text), " "))
	var out []string
	for _, k := range kinds {
		if slices.ContainsFunc(k.has, func(w string) bool { return !strings.Contains(t, w) }) || slices.Contains(out, k.name) {
			continue
		}
		if k.name == "BSD-2-Clause" && slices.Contains(out, "BSD-3-Clause") {
			continue
		}
		out = append(out, k.name)
	}
	return out
}

type pkg struct {
	ImportPath, Dir string
	Standard        bool
	GoFiles, SFiles []string
	EmbedFiles      []string
	Module          *struct {
		Path, Version, Dir string
		Main               bool
		Replace            *struct{ Path string }
	}
}

// linked lists the packages of the binary, for one architecture, with the
// tags and the variables of scripts/build.sh.
func linked(root, arch string) ([]pkg, error) {
	cmd := exec.Command("go", "list", "-deps", "-json=ImportPath,Dir,Standard,GoFiles,SFiles,EmbedFiles,Module", "-tags", "nowebtorrent", "./cmd/eminenza")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list for %s: %w: %s", arch, err, stderr.String())
	}
	var all []pkg
	for d := json.NewDecoder(bytes.NewReader(out)); ; {
		var p pkg
		if err := d.Decode(&p); errors.Is(err, io.EOF) {
			return all, nil
		} else if err != nil {
			return nil, fmt.Errorf("go list for %s: %w", arch, err)
		}
		all = append(all, p)
	}
}

// licenseFile matches the files that carry a license or a notice.
var licenseFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|patents|unlicense|copyright)([-._].*)?$`)

// textsIn reads the licenses of a folder; name is how the folder is called.
func textsIn(dir, name string) ([]file, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", dir, err)
	}
	var out []file
	for _, e := range entries {
		// LICENSE-LOGO is the address of a picture of the README of that module.
		if e.IsDir() || !licenseFile.MatchString(e.Name()) || e.Name() == "LICENSE-LOGO" || strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("reading the license: %w", err)
		}
		text := strings.ReplaceAll(strings.ToValidUTF8(string(b), "?"), "\r\n", "\n")
		out = append(out, file{name + e.Name(), strings.Trim(text, "\n") + "\n"})
	}
	return out, nil
}

// noSecondary is Exhibit B of the MPL as a notice of a source file, where it
// takes the GPL away from that file (the text of the license quotes it too).
const noSecondary = `This Source Code Form is "Incompatible With Secondary Licenses"`

func generate(root string) ([]byte, error) {
	mods := map[string]*component{}
	embedded := map[string]bool{}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("the root: %w", err)
	}
	seenPkg := map[string]bool{}
	for _, arch := range []string{"amd64", "arm64"} {
		pkgs, err := linked(root, arch)
		if err != nil {
			return nil, err
		}
		for _, p := range pkgs {
			if p.Standard || p.Module == nil {
				continue
			}
			for _, e := range p.EmbedFiles {
				rel, err := filepath.Rel(absRoot, filepath.Join(p.Dir, e))
				if err != nil {
					return nil, fmt.Errorf("the embedded file %s: %w", e, err)
				}
				if p.Module.Main {
					embedded[filepath.ToSlash(rel)] = true
				}
			}
			if p.Module.Main {
				continue
			}
			m := p.Module
			c := mods[m.Path]
			if c == nil {
				c = &component{name: m.Path, version: m.Version, source: "https://pkg.go.dev/" + m.Path + "@" + m.Version}
				if m.Replace != nil {
					c.note = "modified: the changed copy is in third_party/anacrolix-torrent, the changes in third_party/anacrolix-torrent.patches (https://github.com/manuwazhere/eminenza)"
					if m.Replace.Path != "./third_party/anacrolix-torrent" {
						return nil, fmt.Errorf("%s is replaced by %s: say here where its changes are", m.Path, m.Replace.Path)
					}
				}
				mods[m.Path] = c
			}
			// The licenses from the folder of the package up to the one of the module:
			// a part of it can have its own.
			for dir := p.Dir; ; dir = filepath.Dir(dir) {
				if !seenPkg[dir] {
					seenPkg[dir] = true
					rel, err := filepath.Rel(m.Dir, dir)
					if err != nil || strings.HasPrefix(rel, "..") {
						return nil, fmt.Errorf("%s is outside %s", dir, m.Dir)
					}
					name := ""
					if rel != "." {
						name = filepath.ToSlash(rel) + "/"
					}
					texts, err := textsIn(dir, name)
					if err != nil {
						return nil, err
					}
					c.files = append(c.files, texts...)
				}
				if dir == m.Dir {
					break
				}
			}
			for _, f := range slices.Concat(p.GoFiles, p.SFiles) {
				b, err := os.ReadFile(filepath.Join(p.Dir, f))
				if err != nil {
					return nil, fmt.Errorf("reading a source of %s: %w", p.ImportPath, err)
				}
				if bytes.Contains(b, []byte(noSecondary)) {
					return nil, fmt.Errorf("%s/%s is MPL-2.0 incompatible with secondary licenses: it cannot go in a GPL program", p.ImportPath, f)
				}
			}
		}
	}
	all := []component{}
	for _, c := range mods {
		slices.SortFunc(c.files, func(a, b file) int { return strings.Compare(a.name, b.name) })
		var names []string
		for _, f := range c.files {
			k := classify(f.text)
			if len(k) == 0 && !strings.HasPrefix(filepath.Base(f.name), "PATENTS") {
				return nil, fmt.Errorf("%s: %s is no license known here: look at it", c.name, f.name)
			}
			// The notices of the code taken by a module, and the long list of what it uses
			// for its tests too, are given whole but do not change the license of the module.
			if strings.Contains(f.name, "3RD-PARTY") || strings.Contains(f.name, "SQLITE_VEC") {
				continue
			}
			for _, n := range k {
				if !slices.Contains(names, n) {
					names = append(names, n)
				}
			}
		}
		if len(names) == 0 {
			return nil, fmt.Errorf("%s has no license", c.name)
		}
		c.license = strings.Join(names, ", ")
		all = append(all, *c)
	}
	golang, err := goItself(root)
	if err != nil {
		return nil, err
	}
	all = append(all, golang)
	for path := range embedded {
		if ours.MatchString(path) {
			continue
		}
		c, ok := assets[path]
		if !ok {
			return nil, fmt.Errorf("the embedded file %s is neither ours nor of others with a license: say it in scripts/licenses", path)
		}
		b, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", path, err)
		}
		if c.name == "htmx" {
			if !bytes.Contains(b, []byte(`version:"`+c.version+`"`)) {
				return nil, fmt.Errorf("%s is not the version %s", path, c.version)
			}
			text, err := os.ReadFile(filepath.Join(root, "scripts/licenses/0BSD.txt"))
			if err != nil {
				return nil, fmt.Errorf("the license of htmx: %w", err)
			}
			c.files = []file{{"LICENSE", string(text)}}
		}
		all = append(all, c)
	}
	slices.SortFunc(all, func(a, b component) int {
		return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
	})
	return write(all), nil
}

// goItself is the Go standard library and runtime, in every binary, at the
// version go.mod asks for.
func goItself(root string) (component, error) {
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return component{}, fmt.Errorf("reading go.mod: %w", err)
	}
	v := regexp.MustCompile(`(?m)^go (\S+)$`).FindSubmatch(b)
	if v == nil {
		return component{}, errors.New("go.mod does not say the version of Go")
	}
	dir := runtime.GOROOT()
	if out, err := exec.Command("go", "env", "GOROOT").Output(); err == nil {
		dir = strings.TrimSpace(string(out))
	}
	files, err := textsIn(dir, "")
	if err != nil {
		return component{}, err
	}
	// Some packages of Go (Debian's) keep the license elsewhere.
	if len(files) == 0 {
		return component{}, fmt.Errorf("no license in %s: %w", dir, fs.ErrNotExist)
	}
	return component{name: "Go (runtime and standard library)", version: string(v[1]), license: "BSD-3-Clause", source: "https://go.dev", files: files}, nil
}

func write(all []component) []byte {
	var b bytes.Buffer
	b.WriteString(`The software of others in Eminenza
==================================

Eminenza is free software, GPL-3.0-only: its text is in LICENSE, its source at
https://github.com/manuwazhere/eminenza. The binary also has the software
listed here, each with its own license, written in full below. Where more than
one license is named, the texts say which part has which. The source of each is
at its address, in the version written here.

This file is written by scripts/licenses: do not change it by hand.

`)
	for _, c := range all {
		fmt.Fprintf(&b, "- %s %s\n    %s\n    %s\n", c.name, c.version, c.license, c.source)
		if c.note != "" {
			fmt.Fprintf(&b, "    %s\n", c.note)
		}
	}
	// A text that is the same for several is written once.
	var texts []string
	users := map[string][]string{}
	for _, c := range all {
		for _, f := range c.files {
			if _, ok := users[f.text]; !ok {
				texts = append(texts, f.text)
			}
			users[f.text] = append(users[f.text], c.name+" ("+f.name+")")
		}
	}
	for _, t := range texts {
		b.WriteString("\n" + strings.Repeat("=", 80) + "\n")
		for _, u := range users[t] {
			b.WriteString(u + "\n")
		}
		b.WriteString(strings.Repeat("=", 80) + "\n\n" + t)
	}
	return b.Bytes()
}
