package config

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
)

// SolverKey is the name of the address of the solver: a setting that counts
// from the next search, with no restart.
const SolverKey = "FLARESOLVERR_URL"

// solverURL checks the address of the solver and gives it without spaces
// around nor a slash at the end; "" is no solver. Its errors never say the
// address: a password can be in it.
func solverURL(raw string, withUser bool) (string, error) {
	v := strings.TrimRight(strings.TrimSpace(raw), "/")
	if v == "" {
		return "", nil
	}
	fail := func(why string) (string, error) { return "", errors.New(SolverKey + ": " + why) }
	u, err := url.Parse(v)
	switch {
	case err != nil:
		return fail("not an address")
	case u.Scheme != "http" && u.Scheme != "https":
		return fail("scheme must be http or https")
	case u.Hostname() == "":
		return fail("missing host")
	case u.User != nil && !withUser:
		return fail("a user and a password are not kept in the settings")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return fail("the address alone, without ? nor #")
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return fail("not a port from 1 to 65535")
		}
	}
	return v, nil
}

// SolverIn is the address of the solver with the settings values of the
// database: env, the one of the environment, when they have none. An empty one
// saved is no solver, whatever the environment says.
func SolverIn(env string, values map[string]string) string {
	v, inDB := values[SolverKey]
	if !inDB {
		return env
	}
	u, err := solverURL(v, false)
	if err != nil {
		return "" // serve would not start with it, nor is it ever saved
	}
	return u
}

// EnvSolverURL is the address of the environment, also after WithSettings.
func (c Config) EnvSolverURL() string {
	if c.envSolverKept {
		return c.envSolver
	}
	return c.FlareSolverrURL
}

// SolverURL is SolverIn over the environment of c.
func (c Config) SolverURL(values map[string]string) string {
	return SolverIn(c.EnvSolverURL(), values)
}

// withoutUser is an address without its user and password, to be shown.
func withoutUser(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}
