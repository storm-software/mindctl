package contextbridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// ReadFile returns a text file in workspace. Paths and symlinks that leave the
// workspace are refused.
func ReadFile(workspace, path string, maxBytes int64) (string, error) {
	if filepath.IsAbs(path) {
		relative, err := filepath.Rel(workspace, path)
		if err != nil {
			return "", errors.New("the file is outside the project")
		}
		path = relative
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return "", errors.New("the project directory cannot be read")
	}
	defer root.Close()
	// Opening a pipe or device could block, so look first.
	info, err := root.Stat(path)
	if err != nil {
		return "", errors.New("the file does not exist in the project")
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("only regular files can be indexed")
	}
	file, err := root.Open(path)
	if err != nil {
		return "", errors.New("the file cannot be read")
	}
	defer file.Close()
	return readText(file, maxBytes)
}

func readText(reader io.Reader, maxBytes int64) (string, error) {
	body, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return "", errors.New("the source could not be read")
	}
	if int64(len(body)) > maxBytes {
		return "", fmt.Errorf("the source is over %d bytes", maxBytes)
	}
	if len(body) == 0 || !utf8.Valid(body) || slices.Contains(body, 0) {
		return "", errors.New("the source is empty or not UTF-8 text")
	}
	return string(body), nil
}

// Fetcher downloads text from approved hosts.
type Fetcher struct {
	hosts     []string
	transport *http.Transport
}

// NewFetcher allows only hosts, each host or host:port.
func NewFetcher(hosts []string) *Fetcher { return newFetcher(hosts, publicAddress) }

func newFetcher(hosts []string, allowed func(netip.Addr) bool) *Fetcher {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		// This sees the resolved address of every connection, so an approved
		// name that points into a private network is refused too.
		target, err := netip.ParseAddrPort(address)
		if err != nil || !allowed(target.Addr().Unmap()) {
			return errPrivate
		}
		return nil
	}}
	// No proxy: it would resolve names out of this check's sight.
	return &Fetcher{hosts: hosts, transport: &http.Transport{DialContext: dialer.DialContext, ForceAttemptHTTP2: true, DisableKeepAlives: true}}
}

var (
	errPrivate = errors.New("the address is on a private network")
	errHost    = errors.New("the host is not approved; the user can run `mindctl context allow --fetch HOST` in the project")
)

func (f *Fetcher) check(target *url.URL) error {
	if target.Scheme != "https" || target.User != nil {
		return errors.New("only https URLs without credentials can be fetched")
	}
	if !slices.Contains(f.hosts, strings.ToLower(strings.TrimSuffix(target.Host, ":443"))) {
		return errHost
	}
	return nil
}

// Fetch returns the text at address, checking every redirect like the first URL.
//
// ponytail: HTML is indexed as it is; extract its text if markup crowds out
// search results.
func (f *Fetcher) Fetch(ctx context.Context, address string, maxBytes int64) (string, error) {
	target, err := url.Parse(address)
	if err != nil {
		return "", errors.New("the URL is invalid")
	}
	if err := f.check(target); err != nil {
		return "", err
	}
	client := &http.Client{Transport: f.transport, Timeout: 30 * time.Second, CheckRedirect: func(request *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return f.check(request.URL)
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return "", errors.New("the URL is invalid")
	}
	request.Header.Set("User-Agent", "mindctl")
	response, err := client.Do(request)
	if err != nil {
		// The full error repeats the URL, which can hold a redirect's token.
		var failure *url.Error
		if errors.As(err, &failure) {
			err = failure.Err
		}
		return "", fmt.Errorf("fetch: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch: HTTP %d", response.StatusCode)
	}
	return readText(response.Body, maxBytes)
}

// specialAddresses are global-unicast ranges that do not name a public host:
// shared and reserved IPv4 space, and IPv6 forms that embed an IPv4 address.
var specialAddresses = func() (prefixes []netip.Prefix) {
	for _, prefix := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"2001::/23", "2001:db8::/32", "2002::/16",
	} {
		prefixes = append(prefixes, netip.MustParsePrefix(prefix))
	}
	return prefixes
}()

func publicAddress(address netip.Addr) bool {
	if !address.IsGlobalUnicast() || address.IsPrivate() || address.Zone() != "" {
		return false
	}
	// Public IPv6 is allocated only from here.
	if address.Is6() && !netip.MustParsePrefix("2000::/3").Contains(address) {
		return false
	}
	return !slices.ContainsFunc(specialAddresses, func(prefix netip.Prefix) bool { return prefix.Contains(address) })
}
