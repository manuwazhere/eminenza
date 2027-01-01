package cardigann

import (
	"slices"
	"testing"
)

// The main categories of a definition, for the catalog (message 475): each
// once and in order, the subcategories under their main one, the ones
// without a standard category left out; the older form counts too.
func TestMainCategories(t *testing.T) {
	d, err := Parse([]byte("id: c\nname: C\ntype: public\nlinks: [https://c.example/]\ncaps:\n  categorymappings:\n" +
		"    - {id: 1, cat: TV/Anime}\n    - {id: 2, cat: Movies/HD}\n    - {id: 3, cat: Movies}\n    - {id: 4, cat: PC/Games}\n" +
		"    - {id: 5, cat: Console/XBox}\n    - {id: 6, cat: Non/Esiste}\n  categories:\n    7: Books/EBook\n" +
		"search:\n  paths: [{path: x}]\n  rows: {selector: li}\n  fields: {title: {selector: a}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := d.MainCategories(), []int{1000, 2000, 4000, 5000, 7000}; !slices.Equal(got, want) {
		t.Errorf("MainCategories = %v, want %v", got, want)
	}
	if got := loadDef(t, "api-unit3d.yml").MainCategories(); !slices.Equal(got, []int{2000, 5000}) {
		t.Errorf("api-unit3d: %v", got)
	}
}
