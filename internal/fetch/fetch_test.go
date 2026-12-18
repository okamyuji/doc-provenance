package fetch

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestGetRejectsUnapprovedRequests(t *testing.T) {
	t.Parallel()
	tests := map[string]Request{
		"manifest plaintext":   {URL: "http://example.test/", Method: "GET", Purpose: "manifest"},
		"unsupported purpose":  {URL: "https://example.test/", Method: "GET", Purpose: "other"},
		"local scheme":         {URL: "file:///tmp/test", Method: "GET", Purpose: "crl"},
		"unsupported scheme":   {URL: "ftp://example.test/", Method: "GET", Purpose: "aia"},
		"malformed":            {URL: "https://%", Method: "GET", Purpose: "manifest"},
		"no host":              {URL: "https:/status", Method: "GET", Purpose: "manifest"},
		"credentials":          {URL: "https://example:example@example.test/", Method: "GET", Purpose: "manifest"},
		"fragment":             {URL: "https://example.test/#fragment", Method: "GET", Purpose: "manifest"},
		"unexpected TLS port":  {URL: "https://example.test:4430/", Method: "GET", Purpose: "manifest"},
		"unexpected HTTP port": {URL: "http://example.test:81/", Method: "GET", Purpose: "ocsp"},
		"opaque URL":           {URL: "https:example.test", Method: "GET", Purpose: "manifest"},
		"manifest post":        {URL: "https://example.test/", Method: "POST", Purpose: "manifest", Body: []byte{1}},
		"CRL post":             {URL: "https://example.test/", Method: "POST", Purpose: "crl", Body: []byte{1}},
		"OCSP HEAD":            {URL: "http://example.test/", Method: "HEAD", Purpose: "ocsp"},
		"GET request body":     {URL: "http://example.test/", Method: "GET", Purpose: "ocsp", Body: []byte{1}},
		"GET content type":     {URL: "http://example.test/", Method: "GET", Purpose: "aia", ContentType: "text/plain"},
		"empty OCSP request":   {URL: "http://example.test/", Method: "POST", Purpose: "ocsp"},
		"OCSP content type":    {URL: "http://example.test/", Method: "POST", Purpose: "ocsp", ContentType: "text/plain", Body: []byte{1}},
		"OCSP request limit":   {URL: "http://example.test/", Method: "POST", Purpose: "ocsp", Body: make([]byte, 65537)},
		"URL length":           {URL: "https://example.test/" + strings.Repeat("a", 4096), Method: "GET", Purpose: "manifest"},
	}
	for name, req := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := Get(t.Context(), req); !errors.Is(err, ErrPolicy) {
				t.Fatalf("got %v, want policy error", err)
			}
		})
	}
}

func TestGetRejectsLocalAndNonPublicAddresses(t *testing.T) {
	t.Parallel()
	for _, host := range []string{
		"0.1.2.3", "10.1.2.3", "100.64.0.1", "127.0.0.1", "169.254.169.254", "172.16.1.1",
		"192.0.0.1", "192.0.2.1", "192.31.196.1", "192.52.193.1", "192.88.99.2", "192.168.1.1",
		"192.175.48.1", "198.18.1.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1",
		"[::1]", "[::ffff:127.0.0.1]", "[64:ff9b::abcd]", "[2001::1]", "[2001:db8::1]",
		"[2002::1]", "[2620:4f:8000::1]", "[3fff::1]", "[fd00::1]", "[fe80::1%25en0]",
	} {
		t.Run(host, func(t *testing.T) {
			req := Request{URL: "https://" + host + "/manifest", Method: "GET", Purpose: "manifest"}
			if _, err := Get(t.Context(), req); !errors.Is(err, ErrPolicy) {
				t.Fatalf("got %v, want policy error", err)
			}
		})
	}
}

func TestFetchPinsValidatedDNSAndDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()
	paths := make(chan string, 3)
	dial := inMemoryHTTP(t, "1.1.1.1:80", func(r *http.Request) (int, string) {
		paths <- r.URL.Path
		if r.Host != "resolver.example.test:80" {
			t.Errorf("request host = %q", r.Host)
		}
		if r.URL.Path == "/redirect" {
			return http.StatusFound, ""
		}
		return http.StatusOK, "evidence"
	})
	makeRequest := func(path string) Request {
		return Request{URL: "http://resolver.example.test:80" + path, Method: "GET", Purpose: "crl"}
	}
	lookup := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		if host != "resolver.example.test." || network != "ip" {
			t.Errorf("lookup %s %s", network, host)
			return nil, errors.New("unexpected lookup")
		}
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	data, err := fetch(t.Context(), makeRequest("/direct"), lookup, dial)
	if err != nil || string(data) != "evidence" {
		t.Fatalf("got %q, %v", data, err)
	}
	_, err = fetch(t.Context(), makeRequest("/redirect"), lookup, dial)
	if !errors.Is(err, ErrStatus) || len(paths) != 2 {
		t.Fatalf("paths count %d, error %v", len(paths), err)
	}
	if first, second := <-paths, <-paths; first != "/direct" || second != "/redirect" {
		t.Fatalf("paths %q, %q", first, second)
	}
}

func TestResolvedDestinationFailsClosed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		addresses []netip.Addr
		err       error
		want      error
	}{
		{want: ErrUnavailable},
		{err: errors.New("no DNS"), want: ErrUnavailable},
		{addresses: []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("127.0.0.1")}, want: ErrPolicy},
	} {
		req := Request{URL: "https://resolver.example.test/", Method: "GET", Purpose: "manifest"}
		lookup := func(context.Context, string, string) ([]netip.Addr, error) { return tc.addresses, tc.err }
		dial := func(_ context.Context, _, address string) (net.Conn, error) {
			t.Errorf("attempted to dial %s", address)
			return nil, errors.New("unexpected dial")
		}
		_, err := fetch(t.Context(), req, lookup, dial)
		if !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
	}
}

func TestFetchOCSPRequestAndResponseLimit(t *testing.T) {
	t.Parallel()
	dial := inMemoryHTTP(t, "[2606:4700:4700::1111]:80", func(r *http.Request) (int, string) {
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/ocsp-request" {
			t.Errorf("method %q type %q", r.Method, r.Header.Get("Content-Type"))
		}
		data, _ := io.ReadAll(r.Body)
		if string(data) != "request" {
			t.Errorf("body %q", data)
		}
		if r.URL.Path == "/over" {
			return http.StatusOK, strings.Repeat("a", 8<<20+1)
		}
		return http.StatusOK, strings.Repeat("a", 8<<20)
	})
	failLookup := func(context.Context, string, string) ([]netip.Addr, error) {
		t.Error("literal address should not trigger DNS")
		return nil, errors.New("unexpected DNS")
	}
	req := Request{URL: "http://[2606:4700:4700::1111]/ok", Method: "POST", Purpose: "ocsp", Body: []byte("request")}
	data, err := fetch(t.Context(), req, failLookup, dial)
	if err != nil || len(data) != 8<<20 {
		t.Fatalf("got %d bytes, %v", len(data), err)
	}
	req.URL = "http://[2606:4700:4700::1111]/over"
	req.ContentType = "application/ocsp-request"
	data, err = fetch(t.Context(), req, failLookup, dial)
	if !errors.Is(err, ErrResponseTooLarge) || data != nil {
		t.Fatalf("got %d bytes, %v", len(data), err)
	}
}

func TestFetchHonorsCancellationAndSanitizesErrors(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Get(ctx, Request{URL: "https://resolver.example.test/?secret=x", Method: "GET", Purpose: "manifest"})
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("got %v", err)
	}
}

func TestPinnedDialTriesOnlyValidatedAddresses(t *testing.T) {
	t.Parallel()
	var used []string
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("2606:4700:4700::1111")}, nil
	}
	dial := func(_ context.Context, _, address string) (net.Conn, error) {
		used = append(used, address)
		return nil, errors.New("server not available")
	}
	connect := pinnedDial(t.Context(), lookup, dial)
	if _, err := connect(t.Context(), "tcp", "unqualified.example.test"); !errors.Is(err, ErrPolicy) || len(used) != 0 {
		t.Fatalf("bad address: got %v and connections %q", err, used)
	}
	if _, err := connect(t.Context(), "tcp", "resolver.example.test:443"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got error %v", err)
	}
	if order := strings.Join(used, ","); order != "1.1.1.1:443,[2606:4700:4700::1111]:443" {
		t.Fatalf("attempts %s", order)
	}
}

func TestFetchRejectsTruncatedResponse(t *testing.T) {
	t.Parallel()
	expected := "1.1.1.1:80"
	dial := func(_ context.Context, _, address string) (net.Conn, error) {
		if address != expected {
			return nil, fmt.Errorf("dial %s, want %s", address, expected)
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			if _, err := http.ReadRequest(bufio.NewReader(server)); err == nil {
				_, _ = io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 7\r\nConnection: close\r\n\r\nshort")
			}
		}()
		return client, nil
	}
	req := Request{URL: "http://1.1.1.1/", Method: "GET", Purpose: "aia"}
	body, err := fetch(t.Context(), req, nil, dial)
	if !errors.Is(err, ErrUnavailable) || body != nil {
		t.Fatalf("got %q, %v", body, err)
	}
}

func TestNetworkOperationsKeepDeadline(t *testing.T) {
	t.Parallel()
	req := Request{URL: "http://resolver.example.test/", Method: "GET", Purpose: "aia"}
	for _, test := range []struct {
		name   string
		parent time.Duration
		lookup time.Duration
		dial   time.Duration
	}{
		{name: "default", parent: time.Minute, lookup: 10 * time.Second, dial: 3 * time.Second},
		{name: "shorter caller deadline", parent: 2 * time.Second, lookup: 2 * time.Second, dial: 2 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			started := time.Now()
			ctx, cancel := context.WithDeadline(t.Context(), started.Add(test.parent))
			defer cancel()
			lookup := func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
				assertDeadline(t, ctx, started, test.lookup)
				return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
			}
			connect := inMemoryHTTP(t, "1.1.1.1:80", func(*http.Request) (int, string) {
				return http.StatusOK, "issuer"
			})
			dial := func(ctx context.Context, network, address string) (net.Conn, error) {
				assertDeadline(t, ctx, started, test.dial)
				return connect(ctx, network, address)
			}
			if body, err := fetch(ctx, req, lookup, dial); err != nil || string(body) != "issuer" {
				t.Fatalf("got %q, %v", body, err)
			}
		})
	}
}

func assertDeadline(t *testing.T, ctx context.Context, started time.Time, limit time.Duration) {
	t.Helper()
	deadline, ok := ctx.Deadline()
	if !ok || deadline.Before(started.Add(limit)) || deadline.After(time.Now().Add(limit)) {
		t.Errorf("deadline in %v, want %v from operation start", deadline.Sub(started), limit)
	}
}

func TestFetchAcceptsExactRequestLimits(t *testing.T) {
	t.Parallel()
	const baseURL = "http://1.1.1.1/"
	path := strings.Repeat("a", 4096-len(baseURL))
	requestBody := strings.Repeat("b", 65536)
	dial := inMemoryHTTP(t, "1.1.1.1:80", func(r *http.Request) (int, string) {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.URL.Path != "/"+path || string(body) != requestBody {
			t.Errorf("request path has %d bytes and body has %d bytes, error %v", len(r.URL.Path), len(body), err)
		}
		return http.StatusOK, "evidence"
	})
	req := Request{URL: baseURL + path, Method: http.MethodPost, Purpose: "ocsp", Body: []byte(requestBody)}
	if body, err := fetch(t.Context(), req, nil, dial); err != nil || string(body) != "evidence" {
		t.Fatalf("got %q, %v", body, err)
	}
}

func TestHTTPSUsesHostnameForTLSAndRejectsUnknownSigner(t *testing.T) {
	t.Parallel()
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     []string{"resolver.example.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	cert, err := x509.CreateCertificate(nil, template, template, public, key)
	if err != nil {
		t.Fatal(err)
	}
	hostname := make(chan string, 1)
	tlsConfig := &tls.Config{
		MaxVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{cert}, PrivateKey: key}},
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			hostname <- hello.ServerName
			return nil, nil
		},
	}
	dial := func(ctx context.Context, _, address string) (net.Conn, error) {
		if address != "1.1.1.1:443" {
			return nil, fmt.Errorf("unexpected dial address %s", address)
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			_ = tls.Server(server, tlsConfig).HandshakeContext(t.Context())
		}()
		return client, nil
	}
	req := Request{URL: "https://resolver.example.test:443/", Method: "GET", Purpose: "manifest"}
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	if _, err := fetch(t.Context(), req, lookup, dial); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v, want failed TLS verification", err)
	}
	select {
	case name := <-hostname:
		if name != "resolver.example.test" {
			t.Fatalf("TLS server name %q", name)
		}
	default:
		t.Fatal("no TLS handshake")
	}
}

func TestFetchDoesNotUseAmbientProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.example.test:80")
	req := Request{URL: "http://1.1.1.1/", Method: "GET", Purpose: "ocsp"}
	dial := inMemoryHTTP(t, "1.1.1.1:80", func(*http.Request) (int, string) {
		return http.StatusOK, "ocsp"
	})
	if body, err := fetch(t.Context(), req, nil, dial); err != nil || string(body) != "ocsp" {
		t.Fatalf("got %q, %v", body, err)
	}
}

func inMemoryHTTP(t *testing.T, expected string, respond func(*http.Request) (int, string)) dialContext {
	t.Helper()
	return func(_ context.Context, network, address string) (net.Conn, error) {
		if address != expected || network != "tcp" {
			return nil, fmt.Errorf("dial %s %s, want tcp %s", network, address, expected)
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			request, err := http.ReadRequest(bufio.NewReader(server))
			if err != nil {
				return
			}
			defer request.Body.Close()
			status, body := respond(request)
			response := &http.Response{
				StatusCode: status,
				ProtoMajor: 1, ProtoMinor: 1,
				Header:        http.Header{"Location": {"/direct"}},
				ContentLength: int64(len(body)),
				Body:          io.NopCloser(strings.NewReader(body)), Close: true,
			}
			_ = response.Write(server)
		}()
		return client, nil
	}
}

func TestPublicAddressesRejectsAnEmptyLookup(t *testing.T) {
	empty := func(context.Context, string, string) ([]netip.Addr, error) { return nil, nil }
	if addresses, err := publicAddresses(t.Context(), empty, "resolver.example.test"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("addresses %v, error %v", addresses, err)
	}
}
