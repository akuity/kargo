package telemetry

import (
	"net/url"
	"regexp"
	"strings"
)

// SanitizeURL returns raw without userinfo, query and fragment, and with the
// names in secretPathPattern redacted. raw may be a URL, an scp-like Git
// address or a bare reference. When raw doesn't parse cleanly, everything up
// to its last '@' is dropped.
func SanitizeURL(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Scheme != "" && u.Host != "" && !missedUserinfo(u, raw) {
		u.User = nil
		u.RawQuery = ""
		u.ForceQuery = false
		u.Fragment = ""
		u.RawFragment = ""
		return secretPathPattern.ReplaceAllString(u.String(), "${1}{redacted}")
	}
	s := raw
	if i := strings.Index(s, "://"); i >= 0 {
		if at := userinfoEnd(s[i+3:]); at >= 0 {
			s = s[:i+3] + s[i+3+at+1:]
		}
	} else if at := strings.LastIndex(s, "@"); at >= 0 && looksLikeUserinfo(s[:at]) {
		s = s[at+1:]
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	return secretPathPattern.ReplaceAllString(s, "${1}{redacted}")
}

// secretPathPattern matches the object name in a Kubernetes API path to a
// secretLike resource, and the segment after "secrets" in any other path.
var secretPathPattern = regexp.MustCompile(
	`((?:/api|/apis/[^/]+)/v[^/]*(?:/watch)?(?:/namespaces/[^/]+)?/[^/]*[Ss]ecret[^/]*/|/secrets/)[^/]+`,
)

// secretLike returns whether a resource or kind, such as secrets, Secret,
// externalsecrets or ClusterSecretStore, has its object names redacted: a
// name can say whose credentials it holds.
func secretLike(s string) bool {
	return strings.Contains(s, "secret") || strings.Contains(s, "Secret")
}

// missedUserinfo returns whether url.Parse read userinfo as host and port, as
// it does for user:12/ss@host.
func missedUserinfo(u *url.URL, raw string) bool {
	if u.User != nil || u.Port() == "" || !strings.Contains(raw, "@") {
		return false
	}
	if u.Path == "" {
		return true
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	return strings.Index(first, "@") > 0
}

// userinfoEnd returns the index of the '@' ending the userinfo of rest, the
// part after "://", or -1: the last '@' before the first '/' or, without one,
// the last '@' of all.
func userinfoEnd(rest string) int {
	authority, _, _ := strings.Cut(rest, "/")
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		return at
	}
	return strings.LastIndex(rest, "@")
}

// looksLikeUserinfo returns whether s, a scheme-less reference up to its last
// '@', is userinfo: no path, or a ':' before one.
func looksLikeUserinfo(s string) bool {
	slash := strings.Index(s, "/")
	if slash < 0 {
		return true
	}
	colon := strings.Index(s, ":")
	return colon >= 0 && colon < slash
}

// urlPattern matches URLs with a scheme in free text. A URL ends at
// whitespace, a quote (\x60 is a backtick) or an angle bracket, except in a
// password. It over-matches "https://host:80 for a@b" as "https://b".
var urlPattern = regexp.MustCompile(
	schemePattern.String() +
		`(?:[^\s:/?#@"'\x60<>]+:[^\r\n/?#@"'\x60<>]*@)?` +
		`[^\s"'\x60<>]+`,
)

// schemePattern matches the start of a URL with a scheme.
var schemePattern = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://`)

// RedactURLs returns s with every URL in it passed through SanitizeURL. A URL
// within another, such as after a comma or a proxy's address, is passed
// through on its own.
func RedactURLs(s string) string {
	if !strings.Contains(s, "://") {
		return s
	}
	return urlPattern.ReplaceAllStringFunc(s, func(u string) string {
		if loc := schemePattern.FindAllStringIndex(u, 2); len(loc) == 2 {
			return SanitizeURL(u[:loc[1][0]]) + RedactURLs(u[loc[1][0]:])
		}
		return SanitizeURL(u)
	})
}

// requestURLPattern matches the operation and quoted URL a *url.Error's message
// starts with. "parse" needs a scheme, as it can precede a quoted file path.
var requestURLPattern = regexp.MustCompile(
	`\b(?:(?:Get|Head|Post|Put|Patch|Delete|Connect|Options|Trace) "|parse "` +
		schemePattern.String() + `)(?:[^"\\]|\\.)*"`,
)

// redactRequestPaths returns s with the path of every failed request's URL
// redacted.
func redactRequestPaths(s string) string {
	return requestURLPattern.ReplaceAllStringFunc(s, func(m string) string {
		start := strings.Index(m, `"`) + 1
		if i := strings.Index(m, "://"); i >= 0 {
			start = i + len("://")
		}
		i := strings.IndexAny(m[start:], "/?#")
		if i < 0 || start+i+1 == len(m)-1 {
			return m
		}
		return m[:start+i+1] + redactedPathSegment + `"`
	})
}

// bearerTokenPattern matches a Bearer token. Its minimum length spares prose
// such as "invalid bearer token".
var bearerTokenPattern = regexp.MustCompile(`(?i)\b(bearer\s+)[\w.~+/=-]{8,}`)

// redactBearerTokens returns s with every Bearer token in it redacted.
func redactBearerTokens(s string) string {
	return bearerTokenPattern.ReplaceAllString(s, "${1}{redacted}")
}

// secretNamePattern matches a quoted name after a secretLike word, as in an
// API error: secrets "x", Secret "x" or externalsecrets.external-secrets.io "x".
var secretNamePattern = regexp.MustCompile(`\b([\w.-]*[Ss]ecret[\w.-]* )"[^"\s]+"`)

// redactSecretNames returns s with every quoted secretLike name in it
// redacted.
func redactSecretNames(s string) string {
	if !strings.Contains(s, "ecret") {
		return s
	}
	return secretNamePattern.ReplaceAllString(s, `${1}"{redacted}"`)
}

// redactedPathSegment replaces a path segment that is a credential.
const redactedPathSegment = "{redacted}"

// RedactLastPathSegment returns path with its last segment, a secret such as
// an external webhook receiver's hash, replaced.
func RedactLastPathSegment(path string) string {
	trimmed := strings.TrimRight(path, "/")
	i := strings.LastIndex(trimmed, "/")
	if i < 0 || i == len(trimmed)-1 {
		return path
	}
	return trimmed[:i+1] + redactedPathSegment
}
