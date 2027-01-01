// Package upnp asks the router of the house to open the port of the peers
// (UPnP IGD) and says how it went. client: the search (SSDP) and the calls
// (SOAP); Keeper: the rules kept open while the engine runs. A router is a
// device of the network like any other: nothing it answers is trusted (the
// addresses it gives must be its own, its texts reach only the log, cleaned).
package upnp

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Proto is the protocol of a rule, as UPnP writes it.
type Proto string

const (
	TCP Proto = "TCP"
	UDP Proto = "UDP"
)

// The codes of the answers this package tells apart (UPnP WANIPConnection).
const (
	CodeNotAuthorized = 606
	CodeNoSuchEntry   = 714 // no rule for that port
	CodeConflict      = 718 // the port is of another device, or not for this line (Result.Free)
	CodeOnlyPermanent = 725 // no lease: the rule stays until removed
	CodeConflictOther = 729 // the port is taken by something else (IGD:2)
)

// Error is a refusal of the router, with its code.
type Error struct {
	Action string
	Code   int
	Desc   string // the router's words, cleaned and cut: for the log only
}

func (e *Error) Error() string {
	return fmt.Sprintf("upnp: %s: error %d (%s)", e.Action, e.Code, e.Desc)
}

// ErrAnswer: the router answered with something that is not UPnP.
var ErrAnswer = errors.New("upnp: answer not understood")

// Entry is a rule of the router for a port.
type Entry struct {
	Client  string // the device it goes to
	Port    int    // the port of that device
	Enabled bool
	Desc    string
	Lease   time.Duration // what is left of it; 0: permanent, or not said
}

// Rule is a rule to ask for.
type Rule struct {
	Proto    Proto
	External int
	Port     int
	Client   string
	Desc     string
	Lease    time.Duration // 0: permanent
}

// Router is a router that opens ports. An error is an *Error or ErrAnswer
// when it answered; any other says that it did not.
type Router interface {
	// Name is its address, for the log.
	Name() string
	// LocalIP is our address as the router sees it.
	LocalIP() (string, error)
	// Mapping reads the rule of an external port (CodeNoSuchEntry: none).
	Mapping(ctx context.Context, p Proto, external int) (Entry, error)
	Add(ctx context.Context, r Rule) error
	// CanAny reports whether the router has AddAny (IGD:2): it opens the
	// port asked for or another, and says which.
	CanAny() bool
	AddAny(ctx context.Context, r Rule) (external int, err error)
	Delete(ctx context.Context, p Proto, external int) error
}

// Discoverer looks for the routers of the network; none is not an error.
type Discoverer func(ctx context.Context) ([]Router, error)

const (
	maxDescription = 256 << 10
	maxAnswer      = 64 << 10
	callTimeout    = 5 * time.Second
)

// The services that open ports, the preferred first.
const (
	serviceIP2 = "urn:schemas-upnp-org:service:WANIPConnection:2"
	serviceIP1 = "urn:schemas-upnp-org:service:WANIPConnection:1"
	servicePPP = "urn:schemas-upnp-org:service:WANPPPConnection:1"
)

var services = []string{serviceIP2, serviceIP1, servicePPP}

// newHTTP is the client of the calls: no proxy, no redirect, no connection
// kept, every wait bounded.
func newHTTP(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     &http.Transport{DisableKeepAlives: true, DialContext: (&net.Dialer{Timeout: 2 * time.Second}).DialContext},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// ownURL checks an address given by the device at ip: http, and on that very
// address. An answer of the network must not make us call another host.
func ownURL(u *url.URL, ip net.IP) error {
	host := net.ParseIP(u.Hostname())
	if u.Scheme != "http" || u.User != nil || host == nil || !host.Equal(ip) {
		return fmt.Errorf("%w: address %q is not of the device %s", ErrAnswer, clean(u.String()), ip)
	}
	return nil
}

// do sends a request and reads its body, at most limit bytes.
func do(c *http.Client, req *http.Request, limit int64) (int, []byte, error) {
	req.Header.Set("User-Agent", "UPnP/1.1")
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("upnp: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return 0, nil, fmt.Errorf("upnp: read the answer: %w", err)
	}
	if int64(len(body)) > limit {
		return 0, nil, fmt.Errorf("%w: more than %d bytes", ErrAnswer, limit)
	}
	return resp.StatusCode, body, nil
}

// decoder reads the XML of a router, as wrong as routers write it: a bare
// "&", a charset declared wrong or not at all. What is not UTF-8 is read as
// Latin-1 and the control characters are spaces: the names and the numbers
// used here are ASCII. A document cut short is still an error.
func decoder(body []byte) *xml.Decoder {
	if !utf8.Valid(body) {
		latin := make([]rune, len(body))
		for i, c := range body {
			latin[i] = rune(c)
		}
		body = []byte(string(latin))
	}
	body = bytes.Map(func(r rune) rune {
		if r < ' ' && r != '\t' && r != '\n' && r != '\r' || r == 0xFFFE || r == 0xFFFF {
			return ' '
		}
		return r
	}, body)
	d := xml.NewDecoder(bytes.NewReader(body))
	d.Strict = false
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil } // UTF-8 by now
	return d
}

type device struct {
	Services []struct {
		Type    string `xml:"serviceType"`
		Control string `xml:"controlURL"`
	} `xml:"serviceList>service"`
	Devices []device `xml:"deviceList>device"`
}

// gateway is a Router over SOAP.
type gateway struct {
	http    *http.Client
	ip      net.IP
	service string
	control string
}

// describe reads the description at location, given by the device at ip, and
// returns its service that opens ports.
func describe(ctx context.Context, c *http.Client, location string, ip net.IP) (*gateway, error) {
	base, err := url.Parse(location)
	if err != nil {
		return nil, fmt.Errorf("%w: address of the description", ErrAnswer)
	}
	if err := ownURL(base, ip); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("upnp: %w", err)
	}
	status, body, err := do(c, req, maxDescription)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("%w: description: status %d", ErrAnswer, status)
	}
	var root struct {
		URLBase string `xml:"URLBase"`
		Device  device `xml:"device"`
	}
	if err := decoder(body).Decode(&root); err != nil {
		return nil, fmt.Errorf("%w: description: %s", ErrAnswer, clean(err.Error()))
	}
	if s := strings.TrimSpace(root.URLBase); s != "" {
		if u, err := url.Parse(s); err == nil && u.IsAbs() {
			base = u // checked with the address made from it
		}
	}
	var found []*gateway
	var walk func(d device) error
	walk = func(d device) error {
		for _, s := range d.Services {
			typ := strings.TrimSpace(s.Type)
			if !slices.Contains(services, typ) {
				continue
			}
			ref, err := url.Parse(strings.TrimSpace(s.Control))
			if err != nil {
				return fmt.Errorf("%w: control address", ErrAnswer)
			}
			u := base.ResolveReference(ref)
			if err := ownURL(u, ip); err != nil {
				return err
			}
			found = append(found, &gateway{http: c, ip: ip, service: typ, control: u.String()})
		}
		for _, sub := range d.Devices {
			if err := walk(sub); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(root.Device); err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("%w: no service that opens ports", ErrAnswer)
	}
	slices.SortStableFunc(found, func(a, b *gateway) int {
		return slices.Index(services, a.service) - slices.Index(services, b.service)
	})
	if len(found) > 1 {
		// A router may have a connection of each kind, one of them in use.
		for _, g := range found[:min(len(found), 4)] {
			if out, err := g.call(ctx, "GetStatusInfo"); err == nil && out["NewConnectionStatus"] == "Connected" {
				return g, nil
			}
		}
	}
	return found[0], nil
}

// call runs an action, its arguments in pairs name, value, and returns the
// fields of the answer.
func (g *gateway) call(ctx context.Context, action string, args ...string) (map[string]string, error) {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0"?>` + "\r\n" +
		`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>` +
		`<u:` + action + ` xmlns:u="` + g.service + `">`)
	for i := 0; i+1 < len(args); i += 2 {
		b.WriteString("<" + args[i] + ">")
		if err := xml.EscapeText(&b, []byte(args[i+1])); err != nil {
			return nil, fmt.Errorf("upnp: %s: %w", action, err)
		}
		b.WriteString("</" + args[i] + ">")
	}
	b.WriteString(`</u:` + action + `></s:Body></s:Envelope>`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.control, &b)
	if err != nil {
		return nil, fmt.Errorf("upnp: %s: %w", action, err)
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	// As written in the standard: some routers look at the case.
	req.Header["SOAPAction"] = []string{`"` + g.service + "#" + action + `"`}
	status, body, err := do(g.http, req, maxAnswer)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", action, err)
	}
	root, out, perr := leaves(body)
	// A fault is one with any status: some routers send it with a 200.
	if code, err := strconv.Atoi(out["errorCode"]); err == nil && code > 0 {
		return nil, &Error{Action: action, Code: code, Desc: clean(out["errorDescription"])}
	}
	switch {
	case status != http.StatusOK:
		return nil, fmt.Errorf("%w: %s: status %d", ErrAnswer, action, status)
	case perr != nil:
		return nil, fmt.Errorf("%w: %s: %s", ErrAnswer, action, clean(perr.Error()))
	case root != "Envelope": // the page of a login, say
		return nil, fmt.Errorf("%w: %s: not SOAP", ErrAnswer, action)
	case out["faultcode"] != "" || out["faultstring"] != "":
		return nil, fmt.Errorf("%w: %s: a fault without a code", ErrAnswer, action)
	}
	return out, nil
}

// leaves are the texts of the elements of an XML document, by name without
// the namespace, and the name of its first element.
func leaves(body []byte) (root string, out map[string]string, err error) {
	out = map[string]string{}
	d := decoder(body)
	var text strings.Builder
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) && root != "" {
			return root, out, nil
		}
		if err != nil {
			return root, out, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if root == "" {
				root = t.Name.Local
			}
			text.Reset()
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			if s := strings.TrimSpace(text.String()); s != "" {
				out[t.Name.Local] = s
			}
			text.Reset()
		}
	}
}

func (g *gateway) Name() string { return g.ip.String() }

func (g *gateway) CanAny() bool { return g.service == serviceIP2 }

// LocalIP asks the system which address leaves towards the router: a UDP
// socket is only connected, nothing is sent.
func (g *gateway) LocalIP() (string, error) {
	c, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: g.ip, Port: 9})
	if err != nil {
		return "", fmt.Errorf("upnp: our address: %w", err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String(), nil
}

func (g *gateway) Mapping(ctx context.Context, p Proto, external int) (Entry, error) {
	const action = "GetSpecificPortMappingEntry"
	out, err := g.call(ctx, action, "NewRemoteHost", "", "NewExternalPort", strconv.Itoa(external), "NewProtocol", string(p))
	if err != nil {
		return Entry{}, err
	}
	port, err := strconv.Atoi(out["NewInternalPort"])
	if err != nil || out["NewInternalClient"] == "" {
		return Entry{}, fmt.Errorf("%w: %s: no device or port", ErrAnswer, action)
	}
	lease, err := strconv.ParseUint(out["NewLeaseDuration"], 10, 32)
	if err != nil {
		lease = 0
	}
	return Entry{Client: out["NewInternalClient"], Port: port, Desc: out["NewPortMappingDescription"],
		Lease:   time.Duration(lease) * time.Second,
		Enabled: out["NewEnabled"] != "0" && !strings.EqualFold(out["NewEnabled"], "false")}, nil
}

func ruleArgs(r Rule) []string {
	return []string{"NewRemoteHost", "", "NewExternalPort", strconv.Itoa(r.External), "NewProtocol", string(r.Proto),
		"NewInternalPort", strconv.Itoa(r.Port), "NewInternalClient", r.Client, "NewEnabled", "1",
		"NewPortMappingDescription", r.Desc, "NewLeaseDuration", strconv.Itoa(int(r.Lease.Seconds()))}
}

func (g *gateway) Add(ctx context.Context, r Rule) error {
	_, err := g.call(ctx, "AddPortMapping", ruleArgs(r)...)
	return err
}

func (g *gateway) AddAny(ctx context.Context, r Rule) (int, error) {
	const action = "AddAnyPortMapping"
	out, err := g.call(ctx, action, ruleArgs(r)...)
	if err != nil {
		return 0, err
	}
	port, err := strconv.Atoi(out["NewReservedPort"])
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("%w: %s: no port", ErrAnswer, action)
	}
	return port, nil
}

func (g *gateway) Delete(ctx context.Context, p Proto, external int) error {
	_, err := g.call(ctx, "DeletePortMapping", "NewRemoteHost", "", "NewExternalPort", strconv.Itoa(external), "NewProtocol", string(p))
	return err
}

// maxText is how much of a text of the router goes in the log.
const maxText = 80

// clean makes a text of the router fit for the log: one line of printable
// characters, cut.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) || r == unicode.ReplacementChar {
			return ' '
		}
		return r
	}, s)
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > maxText {
		return string(r[:maxText]) + "…"
	}
	return string(r)
}
