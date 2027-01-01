package cardigann

import (
	"strings"
	"time"

	"github.com/dlclark/regexp2"
)

// regexpTimeout bounds one match of a pattern of a definition: regexp2
// backtracks, and the texts come from the sites. A timeout is an error of
// the field.
const regexpTimeout = 100 * time.Millisecond

// compileRegexp compiles a pattern of a definition with regexp2, the .NET
// engine in Go: the definitions are written for .NET, so lookaround,
// backreferences and the Unicode \w, \d and \b work as in Prowlarr. The
// named blocks of .NET (\p{IsCyrillic}), which regexp2 does not know, are
// turned into their ranges first. Only the patterns of the definitions use
// regexp2; the rest of the code stays on regexp.
func compileRegexp(p string) (*regexp2.Regexp, error) {
	re, err := regexp2.Compile(dotnetBlocks(p), regexp2.None)
	if err != nil {
		return nil, err
	}
	re.MatchTimeout = regexpTimeout
	return re, nil
}

// namedBlocks are the ranges of some named blocks of .NET; the catalog uses
// IsCyrillic and IsCJKUnifiedIdeographs. A block not here stays as it is,
// and the pattern does not compile.
var namedBlocks = map[string]string{
	"IsBasicLatin":           `\u0000-\u007F`,
	"IsLatin-1Supplement":    `\u0080-ÿ`,
	"IsGreek":                `Ͱ-Ͽ`,
	"IsGreekandCoptic":       `Ͱ-Ͽ`,
	"IsCyrillic":             `Ѐ-ӿ`,
	"IsHebrew":               `֐-׿`,
	"IsArabic":               `؀-ۿ`,
	"IsThai":                 `฀-๿`,
	"IsHiragana":             `぀-ゟ`,
	"IsKatakana":             `゠-ヿ`,
	"IsCJKUnifiedIdeographs": `一-鿿`,
}

// dotnetBlocks rewrites the \p{IsName} and \P{IsName} of the known named
// blocks: outside a class as [range] or [^range], inside a class as the
// range. A \P{IsName} inside a class has no such form and stays.
func dotnetBlocks(p string) string {
	if !strings.Contains(p, "{Is") {
		return p
	}
	var b strings.Builder
	depth := 0 // nesting of classes, with the subtractions of .NET
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '\\' && i+1 < len(p):
			if n := p[i+1]; n == 'p' || n == 'P' {
				if j := strings.IndexByte(p[i:], '}'); j > 0 && strings.HasPrefix(p[i+2:], "{Is") {
					if r, ok := namedBlocks[p[i+3:i+j]]; ok {
						switch {
						case depth == 0 && n == 'p':
							b.WriteString("[" + r + "]")
							i += j
							continue
						case depth == 0:
							b.WriteString("[^" + r + "]")
							i += j
							continue
						case n == 'p':
							b.WriteString(r)
							i += j
							continue
						}
					}
				}
			}
			b.WriteString(p[i : i+2])
			i++
			continue
		case c == '[' && (depth == 0 || i > 0 && p[i-1] == '-'):
			depth++
			b.WriteByte(c)
			// A ] right after [ or [^ is a character of the class.
			if i+1 < len(p) && p[i+1] == '^' {
				b.WriteByte('^')
				i++
			}
			if i+1 < len(p) && p[i+1] == ']' {
				b.WriteByte(']')
				i++
			}
			continue
		case c == ']' && depth > 0:
			depth--
		}
		b.WriteByte(c)
	}
	return b.String()
}
