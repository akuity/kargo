package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: credential-helper <get|store|erase>")
		os.Exit(1)
	}
	res, err := answer(
		os.Args[1],
		os.Stdin,
		os.Getenv("GIT_CREDENTIAL_ORIGIN"),
		os.Getenv("GIT_USERNAME"),
		os.Getenv("GIT_PASSWORD"),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Print(res)
}

// answer returns the response to a request from git, which runs a credential
// helper with an action as its only argument and writes the request to its
// stdin as key=value lines. For a "get" request whose protocol and host match
// origin (a URL of the form scheme://host[:port]), the response holds the
// username and the password. For any other "get" request, the response is
// empty, so git gets no credentials. "store" and "erase" requests get empty
// responses.
func answer(
	action string,
	input io.Reader,
	origin string,
	username string,
	password string,
) (string, error) {
	switch action {
	case "get":
	case "store", "erase":
		_, err := io.Copy(io.Discard, input)
		return "", err
	default:
		return "", fmt.Errorf("unsupported action %q", action)
	}
	if password == "" {
		return "", errors.New("GIT_PASSWORD must be set")
	}
	req, err := readRequest(input)
	if err != nil {
		return "", err
	}
	if !sameOrigin(origin, req["protocol"], req["host"]) {
		return "", nil
	}
	return fmt.Sprintf(
		"username=%s\npassword=%s\n",
		firstLine(username), firstLine(password),
	), nil
}

// readRequest reads key=value lines from input until EOF or the first blank
// line.
func readRequest(input io.Reader) (map[string]string, error) {
	req := map[string]string{}
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			break
		}
		if key, value, ok := strings.Cut(line, "="); ok {
			req[key] = value
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("error reading request: %w", err)
	}
	return req, nil
}

// sameOrigin returns true if protocol and host, as git describes the server it
// is talking to, name the same scheme, host and port as origin. Only HTTP(S)
// origins can match.
func sameOrigin(origin, protocol, host string) bool {
	allowed, ok := parseOrigin(origin)
	if !ok {
		return false
	}
	requested, ok := parseOrigin(protocol + "://" + host)
	return ok && requested == allowed
}

type httpOrigin struct {
	scheme   string
	hostname string
	port     string
}

// parseOrigin parses an HTTP(S) URL into its scheme, hostname and port, with
// letter case removed and an absent port replaced by the scheme's default.
func parseOrigin(rawURL string) (httpOrigin, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return httpOrigin{}, false
	}
	o := httpOrigin{
		scheme:   strings.ToLower(u.Scheme),
		hostname: strings.ToLower(u.Hostname()),
		port:     u.Port(),
	}
	var defaultPort string
	switch o.scheme {
	case "http":
		defaultPort = "80"
	case "https":
		defaultPort = "443"
	default:
		return httpOrigin{}, false
	}
	if o.port == "" {
		o.port = defaultPort
	}
	return o, true
}

// firstLine returns s up to its first carriage return or newline.
func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}
