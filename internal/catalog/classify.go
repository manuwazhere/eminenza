package catalog

import (
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/cardigann"
)

// Tier is the step of the engine a definition needs (docs/note/m7.md,
// «Gradini del motore»).
type Tier string

const (
	TierG1      Tier = "G1"         // HTML pages, no login
	TierG2      Tier = "G2"         // JSON answers, a request before the download, or an info hash
	TierG3      Tier = "G3"         // a login (post, form, cookie, get)
	TierCaptcha Tier = "G3 captcha" // login with a captcha: not done
	TierOut     Tier = "fuori"      // what the engine does not do
)

// Verdict is what the engine can do with a definition.
type Verdict struct {
	Tier Tier
	// Reason says why it is not supported: the features the engine lacks,
	// as cardigann.Definition.Check names them.
	Reason string
	// Solver tells that the definition expects a challenge solver
	// (an info_flaresolverr notice among its settings).
	Solver bool
	// Categories are the main Torznab categories of the definition
	// (cardigann.Definition.MainCategories), for the page (message 475).
	Categories []int
}

// Supported reports whether the engine can search with the definition today.
func (v Verdict) Supported() bool { return v.Tier == TierG1 || v.Tier == TierG2 || v.Tier == TierG3 }

// Classify reads a definition and gives its tier: Parse and Check; with
// nothing missing G3 for a login, G2 for JSON, before or infohash and G1
// otherwise; with only the captcha of the login missing «G3 captcha»;
// anything else out, with the features missing.
func Classify(data []byte) Verdict {
	def, err := cardigann.Parse(data)
	if err != nil {
		return Verdict{Tier: TierOut, Reason: "definizione illeggibile: " + err.Error()}
	}
	v := Verdict{Solver: slices.ContainsFunc(def.Settings, func(s cardigann.Setting) bool {
		return strings.HasPrefix(s.Name, "info_flaresolverr")
	}), Categories: def.MainCategories()}
	missing := def.Check()
	if len(missing) == 0 {
		v.Tier = TierG1
		json := len(def.Search.Paths) > 0 && strings.EqualFold(def.Search.Paths[0].Response.Type, "json")
		switch {
		case def.Login != nil:
			v.Tier = TierG3
		case json || (def.Download != nil && (def.Download.Before != nil || def.Download.Infohash != nil)):
			v.Tier = TierG2
		}
		return v
	}
	if slices.Equal(missing, []string{"login captcha"}) {
		v.Tier, v.Reason = TierCaptcha, "login con captcha"
		return v
	}
	v.Tier = TierOut
	v.Reason = strings.Join(missing, ", ")
	return v
}
