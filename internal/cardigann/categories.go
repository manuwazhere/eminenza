package cardigann

import (
	"slices"
	"strings"
)

// torznabCategories are the standard Newznab/Torznab categories, by the name
// the definitions use in categorymappings.
var torznabCategories = map[string]int{
	"Console": 1000, "Console/NDS": 1010, "Console/PSP": 1020, "Console/Wii": 1030, "Console/XBox": 1040,
	"Console/XBox 360": 1050, "Console/Wiiware": 1060, "Console/XBox 360 DLC": 1070, "Console/PS3": 1080,
	"Console/Other": 1090, "Console/3DS": 1110, "Console/PS Vita": 1120, "Console/WiiU": 1130,
	"Console/XBox One": 1140, "Console/PS4": 1180,
	"Movies": 2000, "Movies/Foreign": 2010, "Movies/Other": 2020, "Movies/SD": 2030, "Movies/HD": 2040,
	"Movies/UHD": 2045, "Movies/BluRay": 2050, "Movies/3D": 2060, "Movies/DVD": 2070, "Movies/WEB-DL": 2080,
	"Audio": 3000, "Audio/MP3": 3010, "Audio/Video": 3020, "Audio/Audiobook": 3030, "Audio/Lossless": 3040,
	"Audio/Other": 3050, "Audio/Foreign": 3060,
	"PC": 4000, "PC/0day": 4010, "PC/ISO": 4020, "PC/Mac": 4030, "PC/Mobile-Other": 4040, "PC/Games": 4050,
	"PC/Mobile-iOS": 4060, "PC/Mobile-Android": 4070,
	"TV": 5000, "TV/WEB-DL": 5010, "TV/Foreign": 5020, "TV/SD": 5030, "TV/HD": 5040, "TV/UHD": 5045,
	"TV/Other": 5050, "TV/Sport": 5060, "TV/Anime": 5070, "TV/Documentary": 5080,
	"XXX": 6000, "XXX/DVD": 6010, "XXX/WMV": 6020, "XXX/XviD": 6030, "XXX/x264": 6040, "XXX/UHD": 6045,
	"XXX/Pack": 6050, "XXX/ImageSet": 6060, "XXX/Other": 6070, "XXX/SD": 6080, "XXX/WEB-DL": 6090,
	"Books": 7000, "Books/Mags": 7010, "Books/EBook": 7020, "Books/Comics": 7030, "Books/Technical": 7040,
	"Books/Other": 7050, "Books/Foreign": 7060,
	"Other": 8000, "Other/Misc": 8010, "Other/Hashed": 8020,
}

// mapping is a tracker category with its Torznab one (0 when the name is
// not a standard category).
type mapping struct {
	id, desc string
	cat      int
}

func (d *Definition) mappings() []mapping {
	var out []mapping
	for _, m := range d.Caps.CategoryMappings {
		out = append(out, mapping{id: string(m.ID), desc: m.Desc, cat: torznabCategories[m.Cat]})
	}
	for id, name := range d.Caps.Categories {
		out = append(out, mapping{id: id, cat: torznabCategories[string(name)]})
	}
	return out
}

// trackerCategories are the tracker ids for the Torznab categories asked:
// the same category, or one under it when a main category (2000) is asked.
// No category asked means all of them.
func (d *Definition) trackerCategories(want []int) []string {
	var out []string
	for _, m := range d.mappings() {
		ok := len(want) == 0
		for _, w := range want {
			ok = ok || m.cat == w || (w%1000 == 0 && m.cat/1000 == w/1000)
		}
		if ok && !slices.Contains(out, m.id) {
			out = append(out, m.id)
		}
	}
	return out
}

// torznab maps a tracker category (by id, or by description for
// categorydesc) to its Torznab category.
func (d *Definition) torznab(value string, byDesc bool) []int {
	var out []int
	for _, m := range d.mappings() {
		k := m.id
		if byDesc {
			k = m.desc
		}
		if m.cat != 0 && strings.EqualFold(k, value) && !slices.Contains(out, m.cat) {
			out = append(out, m.cat)
		}
	}
	return out
}

// MainCategories are the main Torznab categories (1000, 2000, …, 8000) the
// categories of the definition fall under, in order, each once; the ones
// of the tracker without a standard category are not among them.
func (d *Definition) MainCategories() []int {
	var out []int
	for _, m := range d.mappings() {
		if c := m.cat / 1000 * 1000; c >= 1000 && c <= 8000 && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}
