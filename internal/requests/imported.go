package requests

import (
	"path/filepath"

	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
)

// ImportedEpisodes lists the episodes an imported file holds: read from its
// name in the library ("… S01E01-E03.mkv", as the import wrote it), or the
// one recorded when the name does not say. The column «Episodi» counts the
// episodes in the library with it.
func ImportedEpisodes(im store.Import) []int {
	info := release.Parse(filepath.Base(im.Dest))
	if info.TV && info.Season == im.Season && len(info.Episodes) > 0 {
		return info.Episodes
	}
	if im.Episode > 0 {
		return []int{im.Episode}
	}
	return nil
}
