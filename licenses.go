// Package eminenza holds the texts of the licenses, so that who has only the
// binary has them too (`eminenza licenses`). It is at the root because
// go:embed cannot reach a file above its package, and these two belong here.
package eminenza

import _ "embed"

// License is the license of Eminenza, GPL-3.0-only.
//
//go:embed LICENSE
var License string

// ThirdParty is the name, the version, the license and the text of all the
// software of others in the binary. It is written by scripts/licenses, whose
// test fails when it does not say what the binary has.
//
//go:embed THIRD_PARTY_LICENSES
var ThirdParty string
