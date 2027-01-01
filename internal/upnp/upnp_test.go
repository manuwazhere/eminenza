package upnp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// igd is a router on 127.0.0.1: its description and its calls.
type igd struct {
	srv *httptest.Server

	mu        sync.Mutex
	service   string
	rules     map[string]Entry  // "TCP 36001"
	leases    map[string]string // as asked
	refuse    map[string]int    // action: code
	calls     []string          // "AddPortMapping TCP 36001"
	permanent bool              // only rules without a lease
	any       int               // the port AddAny gives
	rename    string            // the description it keeps instead of ours
	hang      bool              // no answer at all
	says      map[string]string // action: the body of a 200, whatever it is
	noLease   bool              // it keeps the leases and does not tell them
	stop      chan struct{}
}

func newIGD(t *testing.T) *igd {
	t.Helper()
	f := &igd{service: serviceIP1, rules: map[string]Entry{}, leases: map[string]string{}, refuse: map[string]int{}, says: map[string]string{}, stop: make(chan struct{})}
	f.srv = httptest.NewServer(f)
	t.Cleanup(func() { close(f.stop); f.srv.Close() })
	return f
}

func (f *igd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	hang := f.hang
	f.mu.Unlock()
	if hang {
		select {
		case <-f.stop:
		case <-r.Context().Done():
		}
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method == http.MethodGet {
		fmt.Fprintf(w, `<?xml version="1.0" encoding="ISO-8859-1"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device><friendlyName>Citt%c</friendlyName>
<deviceList><device><deviceList><device><serviceList><service><serviceType>%s</serviceType><controlURL>/ctl</controlURL></service></serviceList></device></deviceList></device></deviceList></device></root>`, 0xe0, f.service)
		return
	}
	_, in, err := leaves(body)
	service, action, _ := strings.Cut(strings.Trim(r.Header.Get("SOAPAction"), `"`), "#")
	if err != nil || service != f.service || r.URL.Path != "/ctl" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	key := in["NewProtocol"] + " " + in["NewExternalPort"]
	f.calls = append(f.calls, action+" "+key)
	fault := func(code int) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintf(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><s:Fault><faultstring>UPnPError</faultstring><detail><UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>%d</errorCode><errorDescription>no%s</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`, code, strings.Repeat(" x", 200))
	}
	ok := func(fields string) {
		fmt.Fprintf(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%sResponse xmlns:u="%s">%s</u:%sResponse></s:Body></s:Envelope>`, action, service, fields, action)
	}
	if code := f.refuse[action]; code != 0 {
		fault(code)
		return
	}
	if body, there := f.says[action]; there {
		io.WriteString(w, body)
		return
	}
	e, there := f.rules[key]
	add := func(key string) {
		port, _ := strconv.Atoi(in["NewInternalPort"])
		desc := in["NewPortMappingDescription"]
		if f.rename != "" {
			desc = f.rename
		}
		sec, _ := strconv.Atoi(in["NewLeaseDuration"])
		if f.noLease {
			sec = 0
		}
		f.rules[key] = Entry{Client: in["NewInternalClient"], Port: port, Enabled: in["NewEnabled"] == "1", Desc: desc, Lease: time.Duration(sec) * time.Second}
		f.leases[key] = in["NewLeaseDuration"]
	}
	switch action {
	case "GetSpecificPortMappingEntry":
		if !there {
			fault(CodeNoSuchEntry)
			return
		}
		on := 0
		if e.Enabled {
			on = 1
		}
		ok(fmt.Sprintf("<NewInternalPort>%d</NewInternalPort><NewInternalClient>%s</NewInternalClient><NewEnabled>%d</NewEnabled><NewPortMappingDescription>%s</NewPortMappingDescription><NewLeaseDuration>%d</NewLeaseDuration>", e.Port, e.Client, on, e.Desc, int(e.Lease.Seconds())))
	case "AddPortMapping", "AddAnyPortMapping":
		if f.permanent && in["NewLeaseDuration"] != "0" {
			fault(CodeOnlyPermanent)
			return
		}
		if action == "AddAnyPortMapping" {
			add(in["NewProtocol"] + " " + strconv.Itoa(f.any))
			ok(fmt.Sprintf("<NewReservedPort>%d</NewReservedPort>", f.any))
			return
		}
		if there && e.Client != in["NewInternalClient"] {
			fault(CodeConflict)
			return
		}
		add(key)
		ok("")
	case "DeletePortMapping":
		delete(f.rules, key)
		ok("")
	default:
		fault(401)
	}
}

// with changes the router under its lock.
func (f *igd) with(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *igd) rule(key string) (e Entry, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok = f.rules[key]
	return e, ok
}

func (f *igd) called(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

var loopback = net.IPv4(127, 0, 0, 1)

func (f *igd) gateway(t *testing.T) *gateway {
	t.Helper()
	g, err := describe(context.Background(), newHTTP(time.Second), f.srv.URL+"/desc.xml", loopback)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func wantCode(t *testing.T, err error, code int) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("error = %v, want the code %d", err, code)
	}
	if len([]rune(e.Desc)) > maxText+1 {
		t.Errorf("the words of the router are not cut: %d", len(e.Desc))
	}
}

func TestCalls(t *testing.T) {
	f := newIGD(t)
	g := f.gateway(t)
	ctx := context.Background()
	if ip, err := g.LocalIP(); err != nil || ip != "127.0.0.1" {
		t.Errorf("LocalIP = %q, %v", ip, err)
	}
	_, err := g.Mapping(ctx, TCP, 36001)
	wantCode(t, err, CodeNoSuchEntry)
	rule := Rule{Proto: TCP, External: 36001, Port: 36001, Client: "127.0.0.1", Desc: "a<b>&", Lease: time.Hour}
	if err := g.Add(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if f.leases["TCP 36001"] != "3600" {
		t.Errorf("lease = %q", f.leases["TCP 36001"])
	}
	f.with(func() { e := f.rules["TCP 36001"]; e.Desc = "Eminenza"; f.rules["TCP 36001"] = e })
	if e, err := g.Mapping(ctx, TCP, 36001); err != nil || e != (Entry{"127.0.0.1", 36001, true, "Eminenza", time.Hour}) {
		t.Errorf("Mapping = %+v, %v", e, err)
	}
	if err := g.Delete(ctx, TCP, 36001); err != nil {
		t.Error(err)
	}
	if _, ok := f.rule("TCP 36001"); ok {
		t.Error("the rule is still there")
	}
	for _, code := range []int{CodeConflict, CodeOnlyPermanent, CodeNotAuthorized} {
		f.with(func() { f.refuse["AddPortMapping"] = code })
		wantCode(t, g.Add(ctx, rule), code)
	}
	if g.CanAny() {
		t.Error("AddAny on IGD:1")
	}
	f.with(func() { f.service, f.any = serviceIP2, 40112 })
	g = f.gateway(t)
	if p, err := g.AddAny(ctx, rule); !g.CanAny() || err != nil || p != 40112 {
		t.Errorf("AddAny = %d, %v", p, err)
	}
}

// What a router must not make us do: call another host, follow a redirect,
// read without an end, wait without an end.
func TestAnswersNotTrusted(t *testing.T) {
	var elsewhere int
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere++ }))
	defer other.Close()
	stop := make(chan struct{})
	page := func(control, base string) string {
		return `<root>` + base + `<device><serviceList><service><serviceType>` + serviceIP1 + `</serviceType><controlURL>` + control + `</controlURL></service></serviceList></device></root>`
	}
	mux := http.NewServeMux()
	say := func(path, body string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) })
	}
	say("/control", page("http://127.0.0.2/ctl", ""))
	say("/base", page("/ctl", "<URLBase>http://127.0.0.2:80/</URLBase>"))
	say("/https", page("https://127.0.0.1/ctl", ""))
	say("/none", `<root><device/></root>`)
	say("/text", `not xml`)
	say("/huge", page("/ctl", strings.Repeat(" ", maxDescription)))
	say("/good", page("/ctl", ""))
	mux.Handle("/redirect", http.RedirectHandler(other.URL, http.StatusFound))
	mux.HandleFunc("/slow", func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	})
	answer := func(w http.ResponseWriter, _ *http.Request) {
		http.Redirect(w, &http.Request{Method: "GET", URL: &url.URL{Path: "/"}}, other.URL, http.StatusFound)
	}
	mux.HandleFunc("/ctl", func(w http.ResponseWriter, r *http.Request) { answer(w, r) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer close(stop)
	ctx := context.Background()
	c := newHTTP(150 * time.Millisecond)
	for _, path := range []string{"/control", "/base", "/https", "/none", "/text", "/huge", "/redirect"} {
		if _, err := describe(ctx, c, srv.URL+path, loopback); !errors.Is(err, ErrAnswer) {
			t.Errorf("%s: %v, want ErrAnswer", path, err)
		}
	}
	for _, loc := range []string{other.URL, "http://user@127.0.0.9/", "file:///etc/passwd", "http://localhost/", "://"} {
		if _, err := describe(ctx, c, loc, net.IPv4(127, 0, 0, 9)); !errors.Is(err, ErrAnswer) {
			t.Errorf("%s: %v, want ErrAnswer", loc, err)
		}
	}
	start := time.Now()
	if _, err := describe(ctx, c, srv.URL+"/slow", loopback); err == nil || errors.Is(err, ErrAnswer) || time.Since(start) > time.Second {
		t.Errorf("slow: %v in %v, want no answer in its time", err, time.Since(start))
	}
	g, err := describe(ctx, c, srv.URL+"/good", loopback)
	if err != nil {
		t.Fatal(err)
	}
	rule := Rule{Proto: TCP, External: 1, Port: 1, Client: "127.0.0.1"}
	if err := g.Add(ctx, rule); !errors.Is(err, ErrAnswer) {
		t.Errorf("a redirect of a call: %v", err)
	}
	for _, body := range []string{"no xml <", strings.Repeat("<a>", maxAnswer), "", "<html><body>Login</body></html>",
		"<Envelope><Body>", "<Envelope><Fault><faultstring>no</faultstring></Fault></Envelope>"} {
		answer = func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) }
		if err := g.Add(ctx, rule); !errors.Is(err, ErrAnswer) {
			t.Errorf("a wrong answer: %v", err)
		}
	}
	if elsewhere != 0 {
		t.Errorf("another host was called %d times", elsewhere)
	}
}

// A router with two connections: the one in use.
func TestTheConnectionInUse(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/d", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `<root><device><serviceList><service><serviceType>`+servicePPP+`</serviceType><controlURL>ppp</controlURL></service><service><serviceType>`+serviceIP1+`</serviceType><controlURL>ip</controlURL></service></serviceList></device></root>`)
	})
	status := func(path, s string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `<Envelope><NewConnectionStatus>`+s+`</NewConnectionStatus></Envelope>`)
		})
	}
	status("/ip", "Disconnected")
	status("/ppp", "Connected")
	srv := httptest.NewServer(mux)
	defer srv.Close()
	g, err := describe(context.Background(), newHTTP(time.Second), srv.URL+"/d", loopback)
	if err != nil || g.service != servicePPP {
		t.Errorf("service = %+v, %v", g, err)
	}
}

// The search, towards a fake router on 127.0.0.1 and never the real address:
// one router whatever the answers, and none from an answer that names another
// host.
func TestDiscover(t *testing.T) {
	f := newIGD(t)
	ssdp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: loopback})
	if err != nil {
		t.Fatal(err)
	}
	defer ssdp.Close()
	var mu sync.Mutex
	loc := f.srv.URL + "/desc.xml"
	var asked []string
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := ssdp.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, st, _ := strings.Cut(string(buf[:n]), "\r\nST: ")
			mu.Lock()
			asked = append(asked, strings.TrimSpace(st))
			ssdp.WriteToUDP([]byte("rubbish"), from)
			ssdp.WriteToUDP([]byte("HTTP/1.1 200 OK\r\nST: "+strings.TrimSpace(st)+"\r\nLocation: "+loc+"\r\n\r\n"), from)
			mu.Unlock()
		}
	}()
	look := func(ctx context.Context) ([]Router, error) {
		return discover(ctx, ssdp.LocalAddr().(*net.UDPAddr), []net.IP{loopback}, 150*time.Millisecond, newHTTP(time.Second))
	}
	rs, err := look(context.Background())
	if err != nil || len(rs) != 1 || rs[0].Name() != "127.0.0.1" {
		t.Fatalf("discover = %v, %v", rs, err)
	}
	mu.Lock()
	for _, st := range searchTargets {
		if !slices.Contains(asked, st) {
			t.Errorf("%s not searched", st)
		}
	}
	loc = strings.Replace(loc, "127.0.0.1", "127.0.0.2", 1)
	mu.Unlock()
	if rs, err := look(context.Background()); len(rs) != 0 || !errors.Is(err, ErrAnswer) {
		t.Errorf("the address of another host: %v, %v", rs, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if rs, _ := look(ctx); len(rs) != 0 || time.Since(start) > 100*time.Millisecond {
		t.Errorf("stopped: %v after %v", rs, time.Since(start))
	}
}

// A test binary never searches the real network.
func TestNoRealSearchInATest(t *testing.T) {
	if rs, err := Discover(context.Background()); rs != nil || !errors.Is(err, errInTest) {
		t.Errorf("Discover = %v, %v", rs, err)
	}
}

// XML as routers write it: read all the same, and nothing made up.
func TestWrongXMLIsRead(t *testing.T) {
	for body, want := range map[string]string{
		"<e><d>Tom & Jerry</d></e>": "Tom & Jerry",
		"<e><d>Citt\xe0</d></e>":    "Città",
		`<?xml version="1.0" encoding="ISO-8859-1"?>` + "<e><d>Citt\xe0</d></e>": "Città",
		`<?xml version="1.0" encoding="ISO-8859-1"?>` + "<e><d>Città</d></e>":    "Città",
		`<?xml version="1.0" encoding="utf-8"?>` + "<e><d>Citt\xe0</d></e>":      "Città",
		"<e><d>a\x01b</d></e>": "a b",
	} {
		if root, out, err := leaves([]byte(body)); err != nil || root != "e" || out["d"] != want {
			t.Errorf("%q: %q, %q, %v", body, root, out["d"], err)
		}
	}
	for _, body := range []string{"", "text", "<e><d>cut", "<e><d>x</d>"} {
		if _, out, err := leaves([]byte(body)); err == nil {
			t.Errorf("%q: %v and no error", body, out)
		}
	}
}

// The description of a device with a name in no charset at all.
func TestDescriptionInLatin1(t *testing.T) {
	for _, head := range []string{"", `<?xml version="1.0" encoding="utf-8"?>`, `<?xml version="1.0" encoding="windows-1252"?>`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, head+"<root><device><friendlyName>Citt\xe0 & casa</friendlyName><serviceList><service><serviceType>"+serviceIP1+"</serviceType><controlURL>/c</controlURL></service></serviceList></device></root>")
		}))
		if g, err := describe(context.Background(), newHTTP(time.Second), srv.URL, loopback); err != nil || g.control != srv.URL+"/c" {
			t.Errorf("%q: %+v, %v", head, g, err)
		}
		srv.Close()
	}
}

// A fault is one with a 200 too.
func TestFaultInA200(t *testing.T) {
	f := newIGD(t)
	f.says["AddPortMapping"] = "<Envelope><Body><Fault><detail><UPnPError><errorCode>718</errorCode></UPnPError></detail></Fault></Body></Envelope>"
	wantCode(t, f.gateway(t).Add(context.Background(), Rule{Proto: TCP, External: 1, Port: 1}), CodeConflict)
}
