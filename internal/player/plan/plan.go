// Package plan decides how a film reaches a browser: as it is, in another
// container, with the audio in AAC, or not at all. It is pure: what is in the
// file (probe), what that browser can do, what this ffmpeg can do, and the
// track to hear come in; one of the cases with its reason in Italian comes
// out.
//
// A browser must be asked before, with the exact codecs. Tried and seen
// (Chrome 159, December 2026): given an MKV with AC3 or DTS it plays the
// picture without a sound and without an error; given HEVC it plays the sound
// on a black picture.
package plan

import (
	"fmt"

	"github.com/manuwazhere/eminenza/internal/player/probe"
	"github.com/manuwazhere/eminenza/internal/player/tools"
)

// Mode is what is done to the film.
type Mode string

const (
	Direct  Mode = "direct"  // the file as it is
	Remux   Mode = "remux"   // another container, the same picture and sound
	Audio   Mode = "audio"   // the same picture, the sound in AAC
	Convert Mode = "convert" // the picture too: we do not do it, for now
	No      Mode = "no"      // cannot be done here
)

// Browser is what the page answers to the Questions about a film.
type Browser struct {
	Files  map[string]bool // types of Questions.Files with an answer of canPlayType that is not ""
	Pieces map[string]bool // types of Questions.Pieces for which MediaSource.isTypeSupported is true
	HLS    bool            // canPlayType("application/vnd.apple.mpegurl") is not ""
}

// Plan is the decision.
type Plan struct {
	Mode   Mode
	Reason string // for the person who watches
	Video  int    // index of the stream in the file
	Audio  int    // the same; -1 = the film is silent
	// VideoTag is the codec tag to write in the pieces, "" for the usual one:
	// Safari takes HEVC only as hvc1.
	VideoTag string
	// Layout is the one to give the AAC of the mode Audio ("mono", "stereo",
	// "5.1"). It must be asked for: an AC3 says 5.1(side), ffmpeg would keep it
	// in a form (a program config element) that Chrome refuses in the pieces,
	// and most Italian films have that audio.
	Layout string
}

// Playable reports whether the film can be watched.
func (p Plan) Playable() bool { return p.Mode == Direct || p.Mode == Remux || p.Mode == Audio }

// Decide plans the film for a browser. audio is the index of the track to
// hear, one of f.Audio (PickAudio gives the one to begin with).
func Decide(f probe.File, b Browser, can tools.Abilities, audio int) Plan {
	p := Plan{Mode: No, Audio: -1}
	if f.Video == nil {
		p.Reason = "In questo file non c'è un video."
		return p
	}
	p.Video = f.Video.Index
	var track *probe.Audio
	for i := range f.Audio {
		if f.Audio[i].Index == audio {
			track = &f.Audio[i]
		}
	}
	if track == nil && len(f.Audio) > 0 {
		p.Reason = "La traccia audio scelta non c'è in questo file."
		return p
	}
	if track != nil {
		p.Audio = track.Index
	}

	// Which of two audio tracks a browser plays cannot be told nor chosen
	// (Chrome: the default one in an MP4, the one it can decode in an MKV),
	// so a file goes as it is only with one.
	whole := b.Files[fileType(f, track)]
	if whole && len(f.Audio) <= 1 {
		p.Mode, p.Reason = Direct, "Il browser legge il film così com'è."
		return p
	}

	picture := pieceVideo(*f.Video)
	if picture == "" || !b.Pieces[picture] {
		p.Mode = Convert
		p.Reason = fmt.Sprintf("Questo browser non riproduce il video %s: andrebbe convertito, e per ora Eminenza non lo fa. Un altro browser o un altro dispositivo potrebbe riuscirci.", videoName(*f.Video))
		return p
	}
	switch {
	case !b.HLS:
		p.Reason = "Questo browser non riproduce i film a pezzi (HLS), e questo non può leggerlo così com'è."
		return p
	case !can.Segments():
		p.Reason = "Il film va preparato per il browser, e manca un ffmpeg che lo sappia fare: vedi la pagina Stato."
		return p
	case !can.Reads(f.Container):
		p.Reason = fmt.Sprintf("Il film va preparato per il browser, e questo ffmpeg non sa leggere i file %s: vedi la pagina Stato.", containerName(f.Container))
		return p
	}
	if f.Video.Codec == "hevc" {
		p.VideoTag = "hvc1"
	}

	heard := track == nil || b.Pieces[pieceAudio(*track)]
	if heard && (track == nil || plainLayout(*track)) {
		p.Mode = Remux
		if whole {
			p.Reason = "Il film ha più tracce audio e il browser non sa scegliere: gli si manda solo quella scelta, senza convertire niente."
		} else {
			p.Reason = fmt.Sprintf("Il browser non legge questo file %s: cambia solo il contenitore, video e audio restano gli stessi.", containerName(f.Container))
		}
		return p
	}
	trouble := "Il browser non sente l'audio " + AudioName(*track)
	if heard {
		trouble = "I canali dell'audio " + AudioName(*track) + " sono disposti in un modo che il browser non accetta"
	}
	if !can.ToAAC(track.Codec) {
		p.Reason = trouble + ", e questo ffmpeg non sa convertirlo: vedi la pagina Stato."
		return p
	}
	p.Mode, p.Layout = Audio, layout(track.Channels)
	p.Reason = trouble + ": si converte in AAC mentre guardi, il video resta lo stesso."
	return p
}

// layout is the nearest one that every browser takes.
func layout(channels int) string {
	switch {
	case channels == 1:
		return "mono"
	case channels <= 3: // 0 = unknown
		return "stereo"
	}
	return "5.1"
}

// plainLayout reports whether an audio can be copied in the pieces: an AAC
// whose layout has no number of its own cannot (see Plan.Layout). ffprobe
// gives that layout as unknown, or with a name that is not of these.
func plainLayout(a probe.Audio) bool {
	if a.Codec != "aac" {
		return true
	}
	switch a.Layout {
	case "mono", "stereo", "3.0", "4.0", "5.0", "5.1", "7.1":
		return true
	}
	return false
}

// PickAudio is the track to begin with: the first in lang that is the film
// itself, or the default one, or the first; -1 without audio.
func PickAudio(f probe.File, lang string) int {
	film := func(a probe.Audio) bool { return !a.Commentary && !a.Described }
	for _, ok := range []func(probe.Audio) bool{
		func(a probe.Audio) bool { return film(a) && a.Language == lang && a.Default },
		func(a probe.Audio) bool { return film(a) && a.Language == lang },
		func(a probe.Audio) bool { return film(a) && a.Default },
		film,
		func(probe.Audio) bool { return true },
	} {
		for _, a := range f.Audio {
			if ok(a) {
				return a.Index
			}
		}
	}
	return -1
}
