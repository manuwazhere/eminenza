package view

import (
	"cmp"
	"fmt"
	"html"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/store"
)

// IndexerModeText says what INDEXERS is in use and whether the indexers of
// the page search (m7.md, «Transizione»).
func IndexerModeText(mode string) (text string, off bool) {
	switch mode {
	case "embedded":
		return "INDEXERS=embedded: cercano solo gli indexer di questa pagina, Prowlarr non si usa.", false
	case "both":
		return "INDEXERS=both: cercano Prowlarr e gli indexer di questa pagina insieme; nelle release quelli di qui hanno « · integrato» nel nome.", false
	}
	return "INDEXERS=prowlarr: cerca solo Prowlarr. Gli indexer integrati di questa pagina sono spenti: si possono aggiungere e provare, ma le ricerche non li usano finché INDEXERS non è both o embedded.", true
}

// TimeoutSeconds writes a timeout in seconds, as the fields of the page
// take it: «60», never «1 minuto» (message 463).
func TimeoutSeconds(d time.Duration) string {
	return strconv.FormatInt(int64((d+time.Second-1)/time.Second), 10)
}

// IndexerRow is an indexer of the table as the page shows it.
type IndexerRow struct {
	ID       int64
	Name     string
	DefID    string
	DefSHA   string // the version of its definition, sent back by its forms
	Own      bool   // an own definition («Definizioni tue»), never updated from the catalog
	Domain   string // the host it searches
	Enabled  bool
	Solver   string // auto, always, never
	Timeout  int    // seconds; 0 is INDEXER_TIMEOUT
	Default  string // INDEXER_TIMEOUT in seconds, the placeholder of the field
	Last     string // the last search, said
	LastTone string // "ok", "bad" or "" (never searched)
	Rows     string // the rows of that search not whole (RowsText), "" when none
	// Settings are the settings of its definition, LoginHost where the
	// credentials go ("" without a login).
	Settings  []IndexerSetting
	LoginHost string
	Hosts     []string // CredentialHosts
	// Took is how long the last search took («12 s»), "—" when not known;
	// Sent the torrents sent from it in the last 30 days, by source
	// («integrato 1 · Prowlarr 3»); Type pubblico, semi-privato or privato
	// (message 466).
	Took string
	Sent string
	Type string
}

// IndexerStats are what the table says of each indexer besides its row:
// the duration of the last search by id and the torrents sent in the last
// 30 days by the name saved in the grabs (store.SentByIndexer).
type IndexerStats struct {
	Took map[int64]time.Duration
	// Rows are the rows not whole of the last search of each indexer.
	Rows map[int64]cardigann.RowCount
	Sent map[string]int
	// Both is INDEXERS=both: the names of the engine end with
	// indexer.EmbeddedSuffix and a plain name is Prowlarr's; otherwise a
	// plain name is the engine's (INDEXERS=embedded) and Prowlarr has none.
	Both bool
}

// TookText says a duration of a search in seconds («12 s», «0,4 s» under
// one second), "—" when unknown.
func TookText(d time.Duration) string {
	switch {
	case d <= 0:
		return "—"
	case d < time.Second:
		return strings.Replace(fmt.Sprintf("%.1f s", d.Seconds()), ".", ",", 1)
	}
	return fmt.Sprintf("%d s", int(d.Round(time.Second)/time.Second))
}

// SentText says the torrents sent from an indexer: from the engine and,
// with INDEXERS=both, through Prowlarr under the same name.
func (st IndexerStats) SentText(name string) string {
	emb, px := st.Sent[name+indexer.EmbeddedSuffix], 0
	if st.Both {
		px = st.Sent[name]
	} else {
		emb += st.Sent[name]
	}
	if !st.Both {
		return strconv.Itoa(emb)
	}
	return fmt.Sprintf("integrato %d · Prowlarr %d", emb, px)
}

// IndexerRows prepares the table. defTimeout is INDEXER_TIMEOUT; links are
// the links of each definition by id, for the domain of a row without its
// own (the first of them).
func IndexerRows(rows []store.Indexer, defTimeout time.Duration, firstLink func(defID string) string, stats IndexerStats) []IndexerRow {
	out := make([]IndexerRow, 0, len(rows))
	for _, ix := range rows {
		r := IndexerRow{ID: ix.ID, Name: ix.Name, DefID: ix.DefID, DefSHA: ix.DefSHA, Own: ix.Origin == "local", Enabled: ix.Enabled, Solver: ix.Solver,
			Timeout: int(ix.Timeout / time.Second), Default: TimeoutSeconds(defTimeout),
			Took: TookText(stats.Took[ix.ID]), Rows: RowsText(stats.Rows[ix.ID]), Sent: stats.SentText(ix.Name), Type: "—"}
		base := ix.BaseURL
		if base == "" && firstLink != nil {
			base = firstLink(ix.DefID)
		}
		if u, err := url.Parse(base); err == nil && u.Host != "" {
			r.Domain = u.Host
		}
		if def, err := cardigann.Parse(ix.DefYAML); err == nil {
			r.Settings = IndexerSettings(def, ix.Settings)
			r.LoginHost = LoginHost(def, base)
			r.Hosts = CredentialHosts(def, base, ix.Settings)
			if def.Type != "" {
				r.Type = CatalogTypeText(def.Type)
			}
		}
		switch {
		case ix.LastAt.IsZero():
			r.Last = "nessuna ricerca"
		case ix.LastOK:
			r.Last, r.LastTone = fmt.Sprintf("%s: %d %s", When(ix.LastAt), ix.LastCount, Plural(ix.LastCount, "release", "release")), "ok"
		default:
			r.Last, r.LastTone = fmt.Sprintf("%s: %s", When(ix.LastAt), ix.LastError), "bad"
			if strings.HasPrefix(ix.LastError, (&cardigann.LoginError{}).Error()) {
				r.Last += ". Non si riprova da solo: correggi le impostazioni o premi «Prova»."
			}
			if ix.LastCount > 0 {
				r.Last += fmt.Sprintf(" (%d %s)", ix.LastCount, Plural(ix.LastCount, "release", "release"))
			}
		}
		out = append(out, r)
	}
	return out
}

// rowFields are the fields of a row in Italian.
var rowFields = map[string]string{"details": "pagina", "size": "dimensione", "date": "data", "seeders": "seeder", "leechers": "leecher",
	"grabs": "scaricamenti", "category": "categoria", "title": "titolo", "download": "link", "magnet": "link", "infohash": "link"}

// RowsText says the rows a search kept without a field and the ones it
// lost: «3 righe senza dimensione, 1 senza data; 2 righe perse (titolo)».
func RowsText(c cardigann.RowCount) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(c.Unread)) {
		n := c.Unread[k]
		what := fmt.Sprintf("%d senza %s", n, cmp.Or(rowFields[k], k))
		if len(parts) == 0 {
			what = fmt.Sprintf("%d %s senza %s", n, Plural(n, "riga", "righe"), cmp.Or(rowFields[k], k))
		}
		parts = append(parts, what)
	}
	kept := strings.Join(parts, ", ")
	if len(c.Dropped) == 0 {
		return kept
	}
	lost, fields := 0, []string{}
	for _, k := range slices.Sorted(maps.Keys(c.Dropped)) {
		lost += c.Dropped[k]
		if f := cmp.Or(rowFields[k], k); !slices.Contains(fields, f) {
			fields = append(fields, f)
		}
	}
	text := fmt.Sprintf("%d %s (%s)", lost, Plural(lost, "riga persa", "righe perse"), strings.Join(fields, ", "))
	if kept != "" {
		text = kept + "; " + text
	}
	return text
}

// CatalogFilter is what the catalog of the page shows.
type CatalogFilter struct {
	Q       string // part of the name or of the id
	Italian bool   // only it-IT
	Public  bool   // only the public ones
	Private bool   // only the private and semi-private ones
}

// CatalogRow is a definition of the catalog as the page shows it.
type CatalogRow struct {
	ID       string
	Name     string
	Type     string // pubblico, semi-privato, privato
	Language string
	// Access says what the definition asks to search, in words (never
	// the tiers of the engine): «libero», «serve un account», …, or
	// «non supportato: <why>».
	Access string
	Usable bool // it can be added
	Added  bool // it is in the table already
	Solver bool // the definition expects a solver
	// Description is the description of the definition as plain text
	// (tags dropped, entities read), "" when it has none; Site is its
	// first link without the scheme and the last slash, as text
	// (message 468).
	Description string
	Site        string
	// Categories are the main categories of the definition in Italian
	// (CatalogCategories), for the column «Categorie» (message 475).
	Categories []string
	// AccessShort is Access on one line for the wide catalog: a reason
	// of «non supportato» goes in the title, AccessLong (message 475).
	AccessShort string
	AccessLong  string
}

// catalogCategoryOrder is the order of the column «Categorie» (message
// 475), with the main Torznab categories that make each one.
var catalogCategoryOrder = []struct {
	label string
	cats  []int
}{
	{"Film", []int{2000}}, {"Serie", []int{5000}}, {"Musica", []int{3000}}, {"Libri", []int{7000}},
	{"Giochi/App", []int{1000, 4000}}, {"Adulti", []int{6000}}, {"Altro", []int{8000}},
}

// CatalogCategories says the main categories of a definition (1000, 2000,
// …) in Italian, in the order of catalogCategoryOrder, each once.
func CatalogCategories(cats []int) []string {
	var out []string
	for _, c := range catalogCategoryOrder {
		if slices.ContainsFunc(c.cats, func(x int) bool { return slices.Contains(cats, x) }) {
			out = append(out, c.label)
		}
	}
	return out
}

// CatalogAccessShort is the access of the wide catalog on one line: what
// comes before «: » («non supportato», «serve un account (captcha)»), with
// the whole of it as the second value (for the title); the others are
// short already and have no second value.
func CatalogAccessShort(access string) (short, long string) {
	if head, _, ok := strings.Cut(access, ": "); ok {
		return head, access
	}
	return access, ""
}

// CatalogTypeText says the type of a definition.
func CatalogTypeText(t string) string {
	switch t {
	case "public":
		return "pubblico"
	case "semi-private":
		return "semi-privato"
	case "private":
		return "privato"
	}
	return t
}

// CatalogRows filters and orders the catalog: the ones that can be added
// first, then by name. added are the ids of the definitions in the table.
func CatalogRows(items []catalog.Item, f CatalogFilter, added map[string]bool) []CatalogRow {
	q := strings.ToLower(strings.TrimSpace(f.Q))
	var out []CatalogRow
	for _, it := range items {
		if q != "" && !strings.Contains(strings.ToLower(it.Name), q) && !strings.Contains(strings.ToLower(it.ID), q) {
			continue
		}
		if f.Italian && !strings.EqualFold(it.Language, "it-IT") {
			continue
		}
		private := it.Type == "private" || it.Type == "semi-private"
		if (f.Public || f.Private) && !(f.Public && it.Type == "public" || f.Private && private) {
			continue
		}
		row := CatalogRow{ID: it.ID, Name: it.Name, Type: CatalogTypeText(it.Type), Language: it.Language, Access: CatalogAccess(it),
			Usable: it.Usable(), Added: added[it.ID], Solver: it.Solver, Description: PlainText(it.Description), Site: SiteText(it.Links),
			Categories: CatalogCategories(it.Categories)}
		row.AccessShort, row.AccessLong = CatalogAccessShort(row.Access)
		out = append(out, row)
	}
	slices.SortStableFunc(out, func(a, b CatalogRow) int {
		if a.Usable != b.Usable {
			if a.Usable {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

// CatalogSorts are the columns the catalog sorts by (message 470): key and
// label; the first click goes from the start of the alphabet. With no sort
// the order is the one of CatalogRows (the ones that can be added first).
var CatalogSorts = []struct{ Key, Label string }{
	{"nome", "Nome"}, {"sito", "Sito"}, {"tipo", "Tipo"}, {"lingua", "Lingua"}, {"accesso", "Accesso"},
}

// SortCatalog sorts the rows by a key of CatalogSorts, the ones alike by
// name; an unknown key leaves them as they are.
func SortCatalog(rows []CatalogRow, key string, desc bool) {
	field := map[string]func(CatalogRow) string{
		"nome":    func(r CatalogRow) string { return r.Name },
		"sito":    func(r CatalogRow) string { return r.Site },
		"tipo":    func(r CatalogRow) string { return r.Type },
		"lingua":  func(r CatalogRow) string { return r.Language },
		"accesso": func(r CatalogRow) string { return r.Access },
	}[key]
	if field == nil {
		return
	}
	slices.SortStableFunc(rows, func(a, b CatalogRow) int {
		c := strings.Compare(strings.ToLower(field(a)), strings.ToLower(field(b)))
		if c == 0 {
			c = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		}
		if desc {
			c = -c
		}
		return c
	})
}

// PlainText is s with its HTML tags dropped and its entities read, the
// spaces made one: the description of a definition can carry links and
// markup, and the page shows only its words (message 468).
func PlainText(s string) string {
	var b, tag strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '<' && !in:
			in = true
			tag.Reset()
		case r == '>' && in:
			in = false
			// a tag that ends a line or a block leaves a space, an inline one
			// (<b>, <a>, …) nothing: «<b>API</b>s» stays one word
			name := strings.ToLower(strings.Trim(strings.Fields(tag.String() + " x")[0], "/"))
			if slices.Contains([]string{"br", "p", "div", "li", "ul", "ol", "tr", "td", "h1", "h2", "h3"}, name) {
				b.WriteByte(' ')
			}
		case in:
			tag.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	if in { // a «<» that no «>» closes is text, not a tag
		b.WriteByte('<')
		b.WriteString(tag.String())
	}
	return strings.Join(strings.Fields(html.UnescapeString(b.String())), " ")
}

// SiteText is the first of the links of a definition as text: without
// «https://» or «http://» and without the slash at the end, "" when
// there is none.
func SiteText(links []string) string {
	if len(links) == 0 {
		return ""
	}
	l := strings.TrimSpace(links[0])
	for _, p := range []string{"https://", "http://"} {
		if len(l) >= len(p) && strings.EqualFold(l[:len(p)], p) {
			l = l[len(p):]
			break
		}
	}
	return strings.TrimSuffix(l, "/")
}

// CatalogAccess says what a definition asks to search, for the column
// «Accesso»: free (G1, G2), an account (G3), an account with a captcha (not
// done yet), or not supported with why in Italian.
func CatalogAccess(it catalog.Item) string {
	if it.Unusable != "" {
		return "non supportato: il file della definizione non si usa (" + it.Unusable + ")"
	}
	switch it.Tier {
	case catalog.TierG1, catalog.TierG2:
		return "libero"
	case catalog.TierG3:
		return "serve un account"
	case catalog.TierCaptcha:
		return "serve un account (captcha): non ancora"
	}
	return "non supportato: " + ReasonText(it.Reason)
}

// ReasonText says in Italian why the engine does not take a definition,
// from the names of cardigann.Definition.Check joined by ", " (as
// catalog.Classify gives them): the ones a user understands by themselves,
// then the rest as constructs not supported yet, with their names.
func ReasonText(reason string) string {
	if reason == "" {
		return "il motore non la legge"
	}
	if strings.HasPrefix(reason, "definizione illeggibile") {
		return "la definizione non si legge (YAML non valido)"
	}
	var said, rest []string
	for _, m := range strings.Split(reason, ", ") {
		switch {
		case m == "response xml":
			said = append(said, "risponde in XML")
		case strings.HasPrefix(m, "encoding "):
			said = append(said, "codifica dei caratteri non supportata ("+strings.TrimPrefix(m, "encoding ")+")")
		case m == "login captcha":
			said = append(said, "login con captcha")
		default:
			rest = append(rest, m)
		}
	}
	if len(rest) > 0 {
		said = append(said, "usa costrutti della definizione non ancora supportati ("+strings.Join(rest, ", ")+")")
	}
	return strings.Join(said, "; ")
}

// CatalogCount says how many definitions there are and how many can be added.
func CatalogCount(items []catalog.Item) string {
	n := 0
	for _, it := range items {
		if it.Usable() {
			n++
		}
	}
	return fmt.Sprintf("%d definizioni, %d si possono aggiungere oggi", len(items), n)
}

// IndexerSetting is a setting of a definition as the Indexer page shows it.
type IndexerSetting struct {
	Name  string
	Label string // in Italian for the common ones (settingLabels)
	// Note is the label of the definition when Label is a translation of
	// it, shown small under the field; "" otherwise.
	Note    string
	Type    string // text, password, checkbox, select, info (a notice, no field)
	Value   string // never the password
	Checked bool   // a checkbox set
	Saved   bool   // a password is saved: the field says «già impostata»
	Options []IndexerOption
}

// IndexerOption is a choice of a setting of type select.
type IndexerOption struct {
	Value, Label string
	Selected     bool
}

// IndexerSettings are the settings of def a user fills, with the values of
// saved or the defaults of the definition, and its info_* notices (Type
// "info", the text in Note). A secret (integrated.Secret) is a password
// field and is never given back: only whether one is saved.
func IndexerSettings(def *cardigann.Definition, saved map[string]string) []IndexerSetting {
	var out []IndexerSetting
	for _, s := range def.Settings {
		if strings.HasPrefix(s.Type, "info") {
			// a notice of the definition, as plain text, in its language
			// (message 473); one with no text of its own is left out
			if t := PlainText(string(s.Default)); t != "" {
				out = append(out, IndexerSetting{Name: s.Name, Label: PlainText(s.Label), Note: t, Type: "info"})
			}
			continue
		}
		v, ok := saved[s.Name]
		if !ok {
			v = string(s.Default)
		}
		label, note := s.Label, ""
		if label == "" {
			label = s.Name
		}
		if it, ok := settingLabels[s.Name]; ok {
			label, note = it, s.Label
			if strings.EqualFold(strings.Join(strings.Fields(note), ""), strings.Join(strings.Fields(it), "")) {
				note = ""
			}
		}
		f := IndexerSetting{Name: s.Name, Label: label, Note: note, Type: s.Type}
		switch {
		case integrated.Secret(s):
			f.Type, f.Saved = "password", saved[s.Name] != ""
		case s.Type == "checkbox":
			f.Checked, _ = strconv.ParseBool(v)
		case s.Type == "select":
			keys := make([]string, 0, len(s.Options))
			for k := range s.Options {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				l := s.Options[k]
				if s.Name == "sort" || s.Name == "type" {
					if it, ok := choiceLabels[l]; ok {
						l = it
					}
				}
				f.Options = append(f.Options, IndexerOption{Value: k, Label: l, Selected: k == v})
			}
		default:
			f.Type, f.Value = "text", v
		}
		out = append(out, f)
	}
	return out
}

// settingLabels are the Italian labels of the common settings of the
// definitions, by the name of the field (never by the text, never by
// tracker): the names read on Alfa, LagoTorrents and the eight it-IT of the
// catalog v11. The others keep the label of the definition.
var settingLabels = map[string]string{
	"username":                         "Utente",
	"password":                         "Password",
	"apikey":                           "Chiave API",
	"passkey":                          "Passkey",
	"freeleech":                        "Solo freeleech",
	"sort":                             "Ordina per",
	"type":                             "Ordine",
	"primarydownloadlink":              "Link principale",
	"fallbackdownloadlink":             "Link di riserva",
	"uploader":                         "Solo da questo uploader",
	"disablesort":                      "Non chiedere l'ordinamento al sito",
	"single_file_release_use_filename": "Nome del file come titolo per le release di un solo file",
	"tmdbidonly":                       "Cerca solo per ID TMDB",
}

// choiceLabels are the Italian words of the choices of «sort» and «type»,
// by the text of the definition.
var choiceLabels = map[string]string{
	"created": "data",
	"seeders": "seeder",
	"size":    "dimensione",
	"title":   "titolo",
	"desc":    "decrescente",
	"asc":     "crescente",
}

// CredentialHosts are the hosts the credentials of an indexer can go to
// (cardigann.Definition.Hosts), the domain chosen first; none for a
// definition that is given nothing of the user.
func CredentialHosts(def *cardigann.Definition, baseURL string, settings map[string]string) []string {
	if !def.Credentials() {
		return nil
	}
	return def.Hosts(baseURL, settings)
}

// LoginHost is the host where the credentials of an indexer go: the one of
// its domain, or the first of the links; "" for a definition without login.
func LoginHost(def *cardigann.Definition, baseURL string) string {
	if def.Login == nil {
		return ""
	}
	if baseURL == "" && len(def.Links) > 0 {
		baseURL = def.Links[0]
	}
	if u, err := url.Parse(baseURL); err == nil {
		return u.Host
	}
	return ""
}
