package fetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	maxURLBytes      = 4096
	maxRequestBytes  = 64 << 10
	maxResponseBytes = 8 << 20
	ocspContentType  = "application/ocsp-request"
)

// Request describes a single external evidence retrieval.
type Request struct {
	URL         string
	Method      string
	Purpose     string
	ContentType string
	Body        []byte
}

var (
	ErrPolicy           = errors.New("external request prohibited")
	ErrUnavailable      = errors.New("external resource unavailable")
	ErrStatus           = errors.New("external HTTP status rejected")
	ErrResponseTooLarge = errors.New("external response too large")
)

type lookupIP func(context.Context, string, string) ([]netip.Addr, error)
type dialContext func(context.Context, string, string) (net.Conn, error)

// Get retrieves evidence through a direct connection using the external request policy.
func Get(ctx context.Context, request Request) ([]byte, error) {
	dialer := net.Dialer{}
	return fetch(ctx, request, net.DefaultResolver.LookupNetIP, dialer.DialContext)
}

func fetch(ctx context.Context, request Request, lookup lookupIP, dial dialContext) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	httpRequest, err := prepare(ctx, request)
	if err != nil {
		return nil, err
	}

	transport := &http.Transport{
		DialContext:            pinnedDial(ctx, lookup, dial),
		MaxResponseHeaderBytes: 64 << 10,
		DisableKeepAlives:      true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: rejectRedirect}
	response, err := client.Do(httpRequest)
	if err != nil {
		return nil, requestFailure(ctx, err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: %d", ErrStatus, response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, requestFailure(ctx, err)
	}
	if len(body) > maxResponseBytes {
		return nil, ErrResponseTooLarge
	}
	return body, nil
}

func rejectRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func requestFailure(ctx context.Context, err error) error {
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	if errors.Is(err, ErrPolicy) {
		return ErrPolicy
	}
	return ErrUnavailable
}

func prepare(ctx context.Context, request Request) (*http.Request, error) {
	if len(request.URL) > maxURLBytes || !allowedPurpose(request) {
		return nil, ErrPolicy
	}
	httpRequest, err := http.NewRequestWithContext(ctx, request.Method, request.URL, bytes.NewReader(request.Body))
	if err != nil || !allowedTarget(httpRequest.URL, request.Purpose) {
		return nil, ErrPolicy
	}
	if request.Method == http.MethodPost {
		httpRequest.Header.Set("Content-Type", ocspContentType)
	}
	return httpRequest, nil
}

func allowedPurpose(request Request) bool {
	switch request.Purpose {
	case "manifest", "crl", "aia", "ocsp":
	default:
		return false
	}
	switch request.Method {
	case http.MethodGet:
		return len(request.Body) == 0 && request.ContentType == ""
	case http.MethodPost:
		return request.Purpose == "ocsp" && len(request.Body) > 0 && len(request.Body) <= maxRequestBytes &&
			(request.ContentType == "" || request.ContentType == ocspContentType)
	default:
		return false
	}
}

func allowedTarget(target *url.URL, purpose string) bool {
	if target.User != nil || target.Opaque != "" || target.Fragment != "" || target.Hostname() == "" {
		return false
	}
	port := target.Port()
	switch target.Scheme {
	case "https":
		return port == "" || port == "443"
	case "http":
		return purpose != "manifest" && (port == "" || port == "80")
	default:
		return false
	}
}

func pinnedDial(ctx context.Context, lookup lookupIP, dial dialContext) dialContext {
	// Transport detaches dial deadlines to share pending connections across requests.
	return func(_ context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, ErrPolicy
		}
		addresses, err := publicAddresses(ctx, lookup, host)
		if err != nil {
			return nil, err
		}
		for _, ip := range addresses {
			// A new hostname lookup could return a different address from the one we vetted.
			attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
			conn, err := dial(attempt, network, net.JoinHostPort(ip.Unmap().String(), port))
			cancel()
			if err == nil {
				return conn, nil
			}
		}
		return nil, ErrUnavailable
	}
}

func publicAddresses(ctx context.Context, lookup lookupIP, host string) ([]netip.Addr, error) {
	address, parseErr := netip.ParseAddr(host)
	if parseErr == nil {
		if !publicAddress(address) {
			return nil, ErrPolicy
		}
		return []netip.Addr{address}, nil
	}

	addresses, err := lookup(ctx, "ip", strings.TrimSuffix(host, ".")+".")
	if err != nil || len(addresses) == 0 {
		return nil, ErrUnavailable
	}
	for _, address := range addresses {
		if !publicAddress(address) {
			return nil, ErrPolicy
		}
	}
	return addresses, nil
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

// Special-purpose space in the IANA address registries is unsuitable for untrusted lookups.
var special = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"),
	netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2620:4f:8000::/48"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicAddress(address netip.Addr) bool {
	if address.Zone() != "" {
		return false
	}
	address = address.Unmap()
	if !address.IsGlobalUnicast() || (address.Is6() && !globalIPv6.Contains(address)) {
		return false
	}
	for _, prefix := range special {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}
