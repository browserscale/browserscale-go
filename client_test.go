package browserscale

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/browserscale/browserscale-go/generated"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeRentAPI answers the rent API's calls and keeps what each was sent.
type fakeRentAPI struct {
	t  *testing.T
	mu sync.Mutex
	// calls are the bodies by path, in order.
	calls map[string][]map[string]any
	// answer is what a path answers with; a path without one is 404.
	answer map[string]any
}

func newFakeRentAPI(t *testing.T) (*fakeRentAPI, *Client) {
	f := &fakeRentAPI{t: t, calls: map[string][]map[string]any{}, answer: map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("%s was sent %q", r.URL.Path, raw)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("%s was sent as %q", r.URL.Path, ct)
		}
		f.mu.Lock()
		f.calls[r.URL.Path] = append(f.calls[r.URL.Path], body)
		answer, ok := f.answer[r.URL.Path]
		f.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		if s, isText := answer.(string); isText {
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, s)
			return
		}
		json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	// A trailing slash on the endpoint is the caller's habit, not a path.
	return f, NewClient("bsk_test", WithEndpoint(srv.URL+"/"))
}

func (f *fakeRentAPI) last(path string) map[string]any {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls[path]
	if len(calls) == 0 {
		f.t.Fatalf("%s was not called", path)
	}
	return calls[len(calls)-1]
}

func (f *fakeRentAPI) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls[path])
}

var rented = map[string]any{
	"success": true, "grpcUrl": "grpc://127.0.0.1:1", "sessionId": "s1", "sessionToken": "bst_rent",
	"countryCode": "DE", "timezone": "Europe/Berlin", "acceptLanguage": "de-DE,de;q=0.9",
	"fingerprint": "fp1.c12.m16.g10de-2782.s7f3a9c21e4b8d065",
	"identity": map[string]any{
		"token": "fp1.c12.m16.g10de-2782.s7f3a9c21e4b8d065", "cores": 12, "memoryGB": 16,
		"screenWidth": 1920, "screenHeight": 1080, "gpu": "NVIDIA GeForce RTX 4070 Ti SUPER", "gpuChanged": true,
		"countryCode": "DE", "locale": "de-DE", "timezone": "Europe/Berlin", "languages": []string{"de-DE", "de"},
		"keyboardLayout": "00000407", "userAgent": "Mozilla/5.0", "mouseRate": 125, "keyboardRate": 250,
	},
}

// The zero options are a browser for ten minutes with nothing else asked
// for, and the handle knows the device it got.
func TestRentDefaults(t *testing.T) {
	api, client := newFakeRentAPI(t)
	api.answer["/rent"] = rented
	api.answer["/stop"] = map[string]any{"success": true, "usage": map[string]any{"wallTime": 2.5}}

	browser, err := client.Rent(context.Background(), RentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"apiKey": "bsk_test", "rentDuration": 600.0,
		"proxyHost": "", "proxyPort": 0.0, "proxyUsername": "", "proxyPassword": "",
	}
	if got := api.last("/rent"); !reflect.DeepEqual(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}
	id := browser.Identity()
	wantID := Identity{
		Token: "fp1.c12.m16.g10de-2782.s7f3a9c21e4b8d065", Cores: 12, MemoryGB: 16,
		ScreenWidth: 1920, ScreenHeight: 1080, GPU: "NVIDIA GeForce RTX 4070 Ti SUPER", GPUChanged: true,
		Country: "DE", Locale: "de-DE", Timezone: "Europe/Berlin", Languages: []string{"de-DE", "de"},
		KeyboardLayout: "00000407", UserAgent: "Mozilla/5.0", MouseRate: 125, KeyboardRate: 250,
	}
	if !reflect.DeepEqual(id, wantID) {
		t.Fatalf("identity\n got %+v\nwant %+v", id, wantID)
	}
	if browser.SessionId() != "s1" || browser.CountryCode() != "DE" || browser.AcceptLanguage() != "de-DE,de;q=0.9" {
		t.Fatalf("handle: %q %q %q", browser.SessionId(), browser.CountryCode(), browser.AcceptLanguage())
	}
	// The session is driven with the token of its rent, not with the key.
	if browser.SessionToken() != "bst_rent" || browser.GetPage("p").sessionToken != "bst_rent" {
		t.Fatalf("handle drives with %q, its pages with %q", browser.SessionToken(), browser.GetPage("p").sessionToken)
	}

	// The session is stopped where it was rented.
	usage, err := browser.StopBrowser(context.Background())
	if err != nil || usage == nil || usage.WallTime != 2.5 {
		t.Fatalf("stop: %+v, %v", usage, err)
	}
	if got := api.last("/stop"); got["sessionId"] != "s1" || got["apiKey"] != "bsk_test" {
		t.Fatalf("stop sent %v", got)
	}
}

func TestRentOptions(t *testing.T) {
	api, client := newFakeRentAPI(t)
	api.answer["/rent"] = rented
	ctx := context.Background()

	for name, tc := range map[string]struct {
		opts RentOptions
		want map[string]any
	}{
		"everything": {
			RentOptions{
				Duration: 90*time.Second + time.Millisecond,
				Proxy:    Proxy{Scheme: "socks5h", Host: "proxy.example.com", Port: 1080, Username: "user", Password: "p@ss:word", Masque: "masque.example.com:443"},
				Country:  "DE", Timezone: "Europe/Berlin",
				Identity: " fp1.c8.m16.s7f3a9c21e4b8d065 ",
				GPU:      "NVIDIA GeForce RTX 4070 Ti",
			},
			map[string]any{
				"rentDuration": 91.0, "proxyScheme": "socks5", "proxyHost": "proxy.example.com", "proxyPort": 1080.0,
				"proxyUsername": "user", "proxyPassword": "p@ss:word", "masqueProxy": "masque.example.com:443",
				"countryCode": "DE", "timezone": "Europe/Berlin", "fingerprint": "fp1.c8.m16.s7f3a9c21e4b8d065",
				"gpu": "NVIDIA GeForce RTX 4070 Ti",
			},
		},
		"any card":      {RentOptions{GPU: AnyGPU}, map[string]any{}},
		"no card":       {RentOptions{GPU: "None", Identity: "fp1.c8.m16.g10de-2782.s7f3a9c21e4b8d065"}, map[string]any{"gpu": "none", "fingerprint": "fp1.c8.m16.g10de-2782.s7f3a9c21e4b8d065"}},
		"until stopped": {RentOptions{Duration: UntilStopped}, map[string]any{"rentDuration": -1.0}},
		"http proxy":    {RentOptions{Proxy: Proxy{Scheme: "HTTP", Host: "h", Port: 8080}}, map[string]any{"proxyHost": "h", "proxyPort": 8080.0}},
	} {
		if _, err := client.Rent(ctx, tc.opts); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := map[string]any{
			"apiKey": "bsk_test", "rentDuration": 600.0,
			"proxyHost": "", "proxyPort": 0.0, "proxyUsername": "", "proxyPassword": "",
		}
		for k, v := range tc.want {
			want[k] = v
		}
		if got := api.last("/rent"); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: sent\n %v, want\n %v", name, got, want)
		}
	}

	// What cannot be a proxy is refused before the API is asked.
	before := api.count("/rent")
	for name, opts := range map[string]RentOptions{
		"no port":        {Proxy: Proxy{Host: "proxy.example.com"}},
		"no host":        {Proxy: Proxy{Port: 8080, Username: "user"}},
		"masque alone":   {Proxy: Proxy{Masque: "masque.example.com:443"}},
		"unknown scheme": {Proxy: Proxy{Scheme: "https", Host: "h", Port: 443}},
	} {
		_, err := client.Rent(ctx, opts)
		var refused *RentError
		if !errors.As(err, &refused) || refused.Code != RentInvalidProxy || refused.Op != "rent" || refused.Message == "" {
			t.Errorf("%s: %v, want a RentError with RentInvalidProxy", name, err)
		}
	}
	if api.count("/rent") != before {
		t.Fatal("a proxy that cannot be one was sent to the API")
	}
}

func TestRentRefused(t *testing.T) {
	api, client := newFakeRentAPI(t)
	ctx := context.Background()

	api.answer["/rent"] = map[string]any{"success": false, "error": "UNKNOWN_GPU", "message": `no graphics card is named "RTX 9090"`}
	_, err := client.Rent(ctx, RentOptions{GPU: "RTX 9090"})
	var refused *RentError
	if !errors.As(err, &refused) || refused.Code != RentUnknownGPU || refused.Message == "" {
		t.Fatalf("got %v", err)
	}
	if want := `rent session failed: UNKNOWN_GPU: no graphics card is named "RTX 9090"`; err.Error() != want {
		t.Fatalf("message %q, want %q", err, want)
	}

	// The message code that reads the code out of the text relies on.
	api.answer["/rent"] = map[string]any{"success": false, "error": "NO_CAPACITY_AVAILABLE"}
	_, err = client.Rent(ctx, RentOptions{})
	if err == nil || err.Error() != "rent session failed: NO_CAPACITY_AVAILABLE" {
		t.Fatalf("message %q", err)
	}

	// An answer that is not the API's is told as such, with nothing of it.
	api.answer["/rent"] = "<html>bad gateway</html>"
	_, err = client.Rent(ctx, RentOptions{})
	if err == nil || errors.As(err, &refused) || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("an error page: %v", err)
	}

	// The call ends with its context.
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = client.Rent(done, RentOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled context: %v", err)
	}

	// A browser that cannot be reached is released again.
	api.answer["/rent"] = map[string]any{"success": true, "grpcUrl": "grpc://\x00", "sessionId": "s9", "sessionToken": "bst_s9"}
	api.answer["/stop"] = map[string]any{"success": true}
	if _, err = client.Rent(ctx, RentOptions{}); err == nil || strings.Contains(err.Error(), "session token") {
		t.Fatalf("connected to a URL that is none: %v", err)
	}
	if got := api.last("/stop"); got["sessionId"] != "s9" {
		t.Fatalf("the session was not released: %v", got)
	}

	// So is one of a server that gives no token to drive it with.
	api.answer["/rent"] = map[string]any{"success": true, "grpcUrl": "grpc://127.0.0.1:1", "sessionId": "s10"}
	if _, err = client.Rent(ctx, RentOptions{}); err == nil || !strings.Contains(err.Error(), "no session token") {
		t.Fatalf("a rent without a session token: %v", err)
	}
	if got := api.last("/stop"); got["sessionId"] != "s10" {
		t.Fatalf("the session without a token was not released: %v", got)
	}
}

// A server from before the identity names only the token and the region.
func TestRentBeforeIdentity(t *testing.T) {
	api, client := newFakeRentAPI(t)
	api.answer["/rent"] = map[string]any{
		"success": true, "grpcUrl": "grpc://127.0.0.1:1", "sessionId": "s1", "sessionToken": "bst_rent",
		"countryCode": "DE", "timezone": "Europe/Berlin", "fingerprint": "3-0-1",
	}
	browser, err := client.Rent(context.Background(), RentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := browser.Identity(), (Identity{Token: "3-0-1", Country: "DE", Timezone: "Europe/Berlin"}); !reflect.DeepEqual(got, want) {
		t.Fatalf("identity %+v, want %+v", got, want)
	}
}

func TestSessionsAndConnect(t *testing.T) {
	api, client := newFakeRentAPI(t)
	ctx := context.Background()

	if _, err := client.Sessions(ctx); err == nil || !strings.Contains(err.Error(), "does not have /sessions") {
		t.Fatalf("a deployment without the listing: %v", err)
	}

	left := 120
	api.answer["/sessions"] = map[string]any{"success": true, "sessions": []map[string]any{
		{"sessionId": "s1", "grpcUrl": "grpc://127.0.0.1:1", "startTime": 1700000000, "rentDuration": 600,
			"remainingSeconds": left, "countryCode": "DE", "timezone": "Europe/Berlin", "proxyHost": "proxy.example.com",
			"publicIp": "203.0.113.7", "identity": rented["identity"]},
		{"sessionId": "s2", "grpcUrl": "grpc://127.0.0.1:1", "startTime": 1700000100, "rentDuration": 0},
	}}
	sessions, err := client.Sessions(ctx)
	if err != nil || len(sessions) != 2 {
		t.Fatalf("%d sessions, %v", len(sessions), err)
	}
	s := sessions[0]
	if s.ID != "s1" || !s.StartedAt.Equal(time.Unix(1700000000, 0)) || s.Duration != 10*time.Minute ||
		s.Country != "DE" || s.Timezone != "Europe/Berlin" || s.ProxyHost != "proxy.example.com" || s.PublicIP != "203.0.113.7" ||
		s.Identity.Cores != 12 || s.Identity.Token == "" {
		t.Fatalf("session %+v", s)
	}
	if until := time.Until(s.ExpiresAt); until < 110*time.Second || until > 121*time.Second {
		t.Fatalf("expires in %v, want about two minutes", until)
	}
	if s2 := sessions[1]; s2.Duration != 0 || !s2.ExpiresAt.IsZero() || s2.Identity.Token != "" {
		t.Fatalf("a session without a limit and identity: %+v", s2)
	}

	// Attaching takes a token of the session, which the key asks for.
	if _, err := client.Connect(ctx, "s1"); err == nil || !strings.Contains(err.Error(), "does not have /sessionToken") {
		t.Fatalf("a deployment without session tokens: %v", err)
	}
	api.answer["/sessionToken"] = map[string]any{"success": true, "grpcUrl": "grpc://127.0.0.1:1", "sessionToken": "bst_more"}
	browser, err := client.Connect(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if browser.SessionId() != "s1" || browser.Identity().GPU != "NVIDIA GeForce RTX 4070 Ti SUPER" || browser.Timezone() != "Europe/Berlin" {
		t.Fatalf("connected: %q, %+v", browser.SessionId(), browser.Identity())
	}
	if got := api.last("/sessionToken"); got["sessionId"] != "s1" || got["apiKey"] != "bsk_test" || browser.SessionToken() != "bst_more" {
		t.Fatalf("asked for a token with %v, drives with %q", got, browser.SessionToken())
	}
	if token, err := client.SessionToken(ctx, "s2"); err != nil || token != "bst_more" || api.last("/sessionToken")["sessionId"] != "s2" {
		t.Fatalf("a token to pass on: %q, %v", token, err)
	}
	if err := browser.CloseConn(); err != nil {
		t.Fatal(err)
	}
	if api.count("/stop") != 0 {
		t.Fatal("detaching stopped the session")
	}

	_, err = client.Connect(ctx, "nope")
	var refused *RentError
	if !errors.As(err, &refused) || refused.Code != RentSessionNotFound || refused.Op != "connect" {
		t.Fatalf("a session the key does not hold: %v", err)
	}

	api.answer["/sessionToken"] = map[string]any{"success": false, "error": "SESSION_NOT_FOUND"}
	if _, err = client.SessionToken(ctx, "gone"); !errors.As(err, &refused) || refused.Code != RentSessionNotFound || refused.Op != "sessionToken" ||
		err.Error() != "failed to get a session token: SESSION_NOT_FOUND" {
		t.Fatalf("a token for a session that is gone: %v", err)
	}

	api.answer["/stop"] = map[string]any{"success": false, "error": "SESSION_NOT_FOUND"}
	if _, err = client.Stop(ctx, "gone"); !errors.As(err, &refused) || refused.Code != RentSessionNotFound ||
		err.Error() != "failed to stop browser: SESSION_NOT_FOUND" {
		t.Fatalf("stopping a session that is gone: %v", err)
	}
	api.answer["/stopAll"] = map[string]any{"success": true, "stopped": 2}
	if n, err := client.StopAll(ctx); err != nil || n != 2 {
		t.Fatalf("stop all: %d, %v", n, err)
	}
}

// tokenChecker is a browser service that admits one session token, as the
// server does, and keeps what each call was made with.
type tokenChecker struct {
	generated.UnimplementedBrowserServer
	mu   sync.Mutex
	seen []string
}

func (s *tokenChecker) GetPages(_ context.Context, in *generated.GetPagesRequest) (*generated.GetPagesResponse, error) {
	s.mu.Lock()
	s.seen = append(s.seen, in.GetSessionId()+" "+in.GetSessionToken())
	s.mu.Unlock()
	if in.GetSessionToken() != "bst_handed_on" {
		return nil, status.Error(codes.PermissionDenied, "INVALID_SESSION_TOKEN")
	}
	return &generated.GetPagesResponse{Success: true, Pages: []*generated.PageInfo{{PageId: "p1"}}}, nil
}

// A session is driven with its token alone, over the wire, and a handle
// that holds only the token detaches instead of stopping.
func TestConnectSession(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	checker := &tokenChecker{}
	srv := grpc.NewServer()
	generated.RegisterBrowserServer(srv, checker)
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)
	grpcURL := "grpc://" + lis.Addr().String()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	browser, err := ConnectSession(grpcURL, "s1", "bst_handed_on")
	if err != nil {
		t.Fatal(err)
	}
	pages, err := browser.Pages(ctx)
	if err != nil || len(pages) != 1 {
		t.Fatalf("pages with the session's token: %v, %v", pages, err)
	}
	if got := checker.seen[len(checker.seen)-1]; got != "s1 bst_handed_on" {
		t.Fatalf("the call was made with %q", got)
	}
	if browser.SessionToken() != "bst_handed_on" || browser.SessionId() != "s1" || browser.GrpcUrl() != grpcURL {
		t.Fatalf("handle: %q %q %q", browser.SessionToken(), browser.SessionId(), browser.GrpcUrl())
	}

	// The token drives the session but does not end it.
	if _, err := browser.StopBrowser(ctx); !errors.Is(err, ErrCannotStop) {
		t.Fatalf("stopping with a token alone: %v", err)
	}
	if _, err := browser.Pages(ctx); err != nil {
		t.Fatalf("the handle after a refused stop: %v", err)
	}
	if err := browser.Close(); err != nil {
		t.Fatalf("detaching: %v", err)
	}
	if _, err := browser.Pages(ctx); err == nil {
		t.Fatal("the handle still calls after Close")
	}

	// Another token, or the account's key in its place, is turned away.
	for _, token := range []string{"bst_other", "bsk_account_key"} {
		other, err := ConnectSession(grpcURL, "s1", token)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := other.Pages(ctx); status.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "INVALID_SESSION_TOKEN") {
			t.Fatalf("%s: %v", token, err)
		}
		other.Close()
	}

	for _, missing := range [][3]string{{"", "s1", "t"}, {grpcURL, "", "t"}, {grpcURL, "s1", ""}} {
		if _, err := ConnectSession(missing[0], missing[1], missing[2]); err == nil {
			t.Fatalf("ConnectSession(%q, %q, %q) made a handle", missing[0], missing[1], missing[2])
		}
	}
}
func TestParseProxy(t *testing.T) {
	for in, want := range map[string]Proxy{
		"http://user:pass@proxy.example.com:8080": {Scheme: "http", Host: "proxy.example.com", Port: 8080, Username: "user", Password: "pass"},
		"proxy.example.com:8080":                  {Scheme: "http", Host: "proxy.example.com", Port: 8080},
		"user:pass@proxy.example.com:8080":        {Scheme: "http", Host: "proxy.example.com", Port: 8080, Username: "user", Password: "pass"},
		" SOCKS5://proxy.example.com:1080 ":       {Scheme: "socks5", Host: "proxy.example.com", Port: 1080},
		"socks5h://user@10.0.0.1:1080":            {Scheme: "socks5", Host: "10.0.0.1", Port: 1080, Username: "user"},
		"http://user-country-de:p%40ss%3Aw@h:1/":  {Scheme: "http", Host: "h", Port: 1, Username: "user-country-de", Password: "p@ss:w"},
		"http://user:pass@[2001:db8::1]:8080":     {Scheme: "http", Host: "2001:db8::1", Port: 8080, Username: "user", Password: "pass"},
	} {
		got, err := ParseProxy(in)
		if err != nil || got != want {
			t.Errorf("ParseProxy(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "proxy.example.com", "http://proxy.example.com", "https://proxy.example.com:443",
		"http://:8080", "http://proxy.example.com:0", "http://proxy.example.com:99999", "http://user:se cret@h:1",
	} {
		got, err := ParseProxy(in)
		if err == nil {
			t.Errorf("ParseProxy(%q) = %+v, want an error", in, got)
			continue
		}
		if strings.Contains(err.Error(), "se cret") {
			t.Errorf("ParseProxy(%q) quotes the password: %v", in, err)
		}
	}
}
