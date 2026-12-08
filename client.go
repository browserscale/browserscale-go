package browserscale

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client rents browsers for one API key and finds the ones the key holds.
//
// It is the way into the SDK: [Client.Rent] gives a [CloudBrowser],
// [Client.Sessions] lists what runs, [Client.Connect] attaches to one of
// them. A Client holds no connection of its own and is safe for concurrent
// use.
//
// The API key stays with the Client: it rents, lists and stops, and is what
// a session's cost goes to. The browser itself is driven with a session
// token, which each session gets at its rent and which opens that session
// alone. So a session can be handed to a process that must not hold the
// key - see [CloudBrowser.SessionToken] and [ConnectSession].
type Client struct {
	apiKey string
	api    rentAPI
}

// ClientOption adjusts a [Client] as [NewClient] builds it.
type ClientOption func(*Client)

// WithEndpoint points the client at another deployment of the rent API than
// https://api.browserscale.cloud.
//
// @param endpoint - base URL of the API, e.g. "https://browserscale.internal.example.com"
//
// @example
//
//	client := browserscale.NewClient(apiKey, browserscale.WithEndpoint("http://localhost:8080"))
func WithEndpoint(endpoint string) ClientOption {
	return func(c *Client) { c.api.endpoint = strings.TrimRight(endpoint, "/") }
}

// WithHTTPClient has the client reach the rent API through httpClient, for a
// transport of your own: a corporate proxy, a timeout, a test server. The
// browsers themselves are driven over gRPC and are not affected.
//
// @param httpClient - the client the rent API is called with
func WithHTTPClient(httpClient *http.Client) ClientOption {
	return func(c *Client) { c.api.http = httpClient }
}

// NewClient returns a [Client] for an API key.
//
// @param apiKey - the key from your panel; every rent is made and billed in its name
// @param opts - optional [WithEndpoint], [WithHTTPClient]
//
// @returns *Client to rent and find browsers with
//
// @example
//
//	client := browserscale.NewClient(os.Getenv("BROWSERSCALE_API_KEY"))
//
//	browser, err := client.Rent(ctx, browserscale.RentOptions{})
//	if err != nil {
//	    log.Fatal(err)
//	}
//	defer browser.Close()
func NewClient(apiKey string, opts ...ClientOption) *Client {
	c := &Client{apiKey: apiKey, api: rentAPI{endpoint: "https://api.browserscale.cloud"}}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Proxy is a proxy a session sends its traffic through: the one given to
// [Client.Rent], and the one [CloudBrowser.GetClientIdentity] reports back.
// The zero Proxy is none.
type Proxy struct {
	// Scheme is "http" (also when empty) or "socks5". A SOCKS5 proxy always
	// resolves host names itself, so "socks5h" means the same.
	Scheme string
	Host   string
	Port   int
	// Username and Password are empty for a proxy that asks for none.
	Username string
	Password string
	// Masque is the "host:port" of a MASQUE proxy (CONNECT-UDP, RFC 9298)
	// that carries the session's HTTP/3, with the same username and
	// password. It has to leave from the same exit IP as the proxy, so the
	// browser shows one address; the rent is refused when they differ.
	// Empty sends HTTP/3 over the proxy as TCP instead.
	Masque string
}

// ProxyScheme is the protocol the browser speaks to its proxy, as
// [ProxyWithScheme] takes it. [Proxy.Scheme] is the same as a string.
type ProxyScheme string

const (
	// ProxyHTTP is an HTTP proxy (CONNECT); the default.
	ProxyHTTP ProxyScheme = "http"
	// ProxySOCKS5 is a SOCKS5 proxy. Host names are always resolved by the
	// proxy, so "socks5h" means the same and is accepted too.
	ProxySOCKS5 ProxyScheme = "socks5"
)

// ParseProxy reads a proxy from the URL a provider hands out.
//
// The scheme is optional and http without one. A username or password with
// characters a URL reserves ("@", ":", "/") has to be percent-encoded in the
// URL; fill a [Proxy] by hand to pass them as they are.
//
// @param proxyURL - "http://user:pass@host:8080", "socks5://host:1080" or "user:pass@host:8080"
//
// @returns Proxy for [RentOptions]
//
// Reports a plain error for a URL without a host or a port, or with a scheme
// that is neither http nor socks5.
//
// @example
//
//	proxy, err := browserscale.ParseProxy("socks5://user:pass@proxy.example.com:1080")
//	if err != nil {
//	    log.Fatal(err)
//	}
//	browser, err := client.Rent(ctx, browserscale.RentOptions{Proxy: proxy})
func ParseProxy(proxyURL string) (Proxy, error) {
	s := strings.TrimSpace(proxyURL)
	if s == "" {
		return Proxy{}, fmt.Errorf("parse proxy: empty")
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		// url.Parse quotes the whole URL in its error, password included.
		return Proxy{}, fmt.Errorf("parse proxy: not a proxy URL")
	}
	var p Proxy
	switch strings.ToLower(u.Scheme) {
	case "http":
		p.Scheme = string(ProxyHTTP)
	case "socks5", "socks5h":
		p.Scheme = string(ProxySOCKS5)
	default:
		return Proxy{}, fmt.Errorf("parse proxy: scheme %q is neither http nor socks5", u.Scheme)
	}
	p.Host = u.Hostname()
	if p.Host == "" {
		return Proxy{}, fmt.Errorf("parse proxy: no host")
	}
	if p.Port, err = strconv.Atoi(u.Port()); err != nil || p.Port < 1 || p.Port > 65535 {
		return Proxy{}, fmt.Errorf("parse proxy: %s has no port", p.Host)
	}
	if u.User != nil {
		p.Username = u.User.Username()
		p.Password, _ = u.User.Password()
	}
	return p, nil
}

const (
	// AnyGPU is [RentOptions.GPU] left empty: a graphics card of whichever
	// model, for an account that rents graphics cards.
	AnyGPU = ""
	// NoGPU is [RentOptions.GPU] for a session without a graphics card of
	// its own, for an account that would get one.
	NoGPU = "none"

	// DefaultRentDuration is the limit of a rent whose [RentOptions] name
	// none.
	DefaultRentDuration = 10 * time.Minute
	// UntilStopped is [RentOptions.Duration] for a session without a limit.
	// Accounts may be held to a longest duration, which refuses it.
	UntilStopped time.Duration = -1
)

// RentOptions is what a rent asks for. The zero value is a browser on a new
// device for ten minutes.
type RentOptions struct {
	// Duration is the limit after which the session ends on its own. It is
	// billed by use, so a session stopped earlier costs what it ran. Zero is
	// [DefaultRentDuration], [UntilStopped] is no limit.
	Duration time.Duration

	// Proxy is your own proxy for the session's traffic. Without one the
	// session gets a managed proxy in Country, where the deployment has
	// them.
	Proxy Proxy

	// Country is the session's country as an ISO 3166 code, e.g. "DE": its
	// languages, locale and keyboard layout, and the country of a managed
	// proxy. With a proxy of your own leave it empty: it follows the exit IP
	// then.
	Country string

	// Timezone is an IANA timezone, e.g. "Europe/Berlin". Empty follows the
	// country or the exit IP.
	Timezone string

	// Identity is the token of an earlier session, [Identity.Token] of
	// [CloudBrowser.Identity], to be that device again: the same cores and
	// memory, the same mouse and keyboard and the hand on them, and a
	// graphics card of the same model where one has room. Empty is a new
	// device.
	Identity string

	// GPU is the graphics card the session would like to render on. Whether
	// it gets one is the account's: an account that rents graphics cards
	// gets one with every session, any other none, whatever GPU says.
	//
	// Empty, which is [AnyGPU], is whichever card has room, or the model
	// Identity had. A name is that model, as [Identity.GPU] gave it, e.g.
	// "NVIDIA GeForce RTX 4070 Ti": a model whose cards are all taken gives
	// another one, and [Identity.GPUChanged] says so; a name no card goes
	// by is refused with [RentUnknownGPU]. [NoGPU] is a session without a
	// card for an account that would get one.
	GPU string
}

// Identity is what the pages of a session see of its device and of where it
// is, with the token that brings the device back.
//
// The device is what stays: Token and what it stands for. The region
// (Country, Locale, Timezone, Languages, KeyboardLayout) comes from the
// rent's country and proxy and is told here as it applies, but a later rent
// with the same token is free to be somewhere else.
type Identity struct {
	// Token is what [RentOptions.Identity] takes to get this device again.
	// It is the whole of it: there is nothing to keep beside the string.
	Token string `json:"token"`
	// Cores is navigator.hardwareConcurrency, MemoryGB navigator.deviceMemory.
	Cores    int `json:"cores"`
	MemoryGB int `json:"memoryGB"`
	// ScreenWidth and ScreenHeight are screen.width and screen.height.
	ScreenWidth  int `json:"screenWidth"`
	ScreenHeight int `json:"screenHeight"`
	// GPU is the model of the graphics card the session renders on, as its
	// driver names it; empty for a session without a card of its own.
	GPU string `json:"gpu,omitempty"`
	// GPUChanged says the rent asked for another card than GPU, by its token
	// or by name, and did not get it: no card of that model had room, or
	// the account gets no card.
	GPUChanged bool `json:"gpuChanged,omitempty"`
	// Country is the country whose languages, locale and keyboard apply.
	Country  string `json:"countryCode"`
	Locale   string `json:"locale"`
	Timezone string `json:"timezone"`
	// Languages is navigator.languages, in order.
	Languages []string `json:"languages"`
	// KeyboardLayout is the Windows layout the session types on, as its
	// KLID, e.g. "00000407" for German.
	KeyboardLayout string `json:"keyboardLayout"`
	UserAgent      string `json:"userAgent"`
	// MouseRate and KeyboardRate are how often the session's mouse and
	// keyboard report per second, which a page sees in the timing of their
	// events.
	MouseRate    int `json:"mouseRate"`
	KeyboardRate int `json:"keyboardRate"`
}

// Rent rents a browser and returns it connected.
//
// The session is billed from here until [CloudBrowser.Close] or the end of
// its duration, whichever comes first. A rent that fails after the session
// was created releases it again.
//
// @param opts - what the rent asks for; the zero [RentOptions] is a browser on a new device for ten minutes
//
// @returns *CloudBrowser to drive the session with; [CloudBrowser.Identity] says which device it is
//
// Reports a [*RentError] with the API's code when the rent is refused -
// [RentInvalidProxy], [RentNoCapacity], [RentInsufficientCredits], ... - and a
// plain error when the API or the session's connection cannot be reached.
//
// @example
//
//	browser, err := client.Rent(ctx, browserscale.RentOptions{
//	    Duration: 30 * time.Minute,
//	    Proxy:    browserscale.Proxy{Host: "proxy.example.com", Port: 8080, Username: "user", Password: "pass"},
//	})
//	var refused *browserscale.RentError
//	if errors.As(err, &refused) && refused.Code == browserscale.RentInvalidProxy {
//	    // the proxy did not connect
//	}
//	if err != nil {
//	    log.Fatal(err)
//	}
//	defer browser.Close()
//
//	token := browser.Identity().Token // keep it to be this device again
func (c *Client) Rent(ctx context.Context, opts RentOptions) (*CloudBrowser, error) {
	req, err := opts.request(c.apiKey)
	if err != nil {
		return nil, err
	}
	return c.api.open(ctx, req)
}

// request is the options as the rent API takes them.
func (o RentOptions) request(apiKey string) (rentRequest, error) {
	invalid := func(code, format string, args ...any) (rentRequest, error) {
		return rentRequest{}, &RentError{Op: opRent, Code: code, Message: fmt.Sprintf(format, args...)}
	}
	req := rentRequest{
		APIKey:      apiKey,
		CountryCode: strings.TrimSpace(o.Country),
		Timezone:    strings.TrimSpace(o.Timezone),
		Fingerprint: strings.TrimSpace(o.Identity),
	}
	switch {
	case o.Duration == 0:
		req.RentDuration = int(DefaultRentDuration / time.Second)
	case o.Duration < 0:
		req.RentDuration = -1
	default:
		req.RentDuration = int(math.Ceil(o.Duration.Seconds()))
	}

	p := o.Proxy
	switch {
	case p.Host == "" && (p.Port != 0 || p.Username != "" || p.Password != "" || p.Masque != ""):
		return invalid(RentInvalidProxy, "the proxy has no host")
	case p.Host != "" && (p.Port < 1 || p.Port > 65535):
		return invalid(RentInvalidProxy, "the proxy %s has no port", p.Host)
	}
	switch strings.ToLower(p.Scheme) {
	case "", "http":
	case "socks5", "socks5h":
		req.ProxyScheme = string(ProxySOCKS5)
	default:
		return invalid(RentInvalidProxy, "the proxy scheme %q is neither http nor socks5", p.Scheme)
	}
	req.ProxyHost, req.ProxyPort = p.Host, p.Port
	req.ProxyUsername, req.ProxyPassword = p.Username, p.Password
	req.MasqueProxy = p.Masque

	switch gpu := strings.TrimSpace(o.GPU); {
	case gpu == AnyGPU:
	case strings.EqualFold(gpu, NoGPU):
		req.Gpu = NoGPU
	default:
		req.Gpu = gpu
	}
	return req, nil
}

// open rents and connects, releasing the session when the connection fails.
func (a rentAPI) open(ctx context.Context, req rentRequest) (*CloudBrowser, error) {
	resp, err := a.rent(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.SessionToken == "" {
		_, _ = a.stop(context.Background(), req.APIKey, resp.SessionId)
		return nil, fmt.Errorf("failed to rent browser: the API at %s returned no session token; it is older than this SDK", strings.TrimRight(a.endpoint, "/"))
	}
	b := &CloudBrowser{
		sessionToken:   resp.SessionToken,
		apiKey:         req.APIKey,
		api:            a,
		sessionId:      resp.SessionId,
		grpcUrl:        resp.GrpcUrl,
		countryCode:    resp.CountryCode,
		timezone:       resp.Timezone,
		acceptLanguage: resp.AcceptLanguage,
		identity:       resp.identity(),
	}
	if err := b.connect(); err != nil {
		// The caller's context may be the reason the connection failed, and
		// the session is paid for either way.
		_, _ = a.stop(context.Background(), req.APIKey, resp.SessionId)
		return nil, err
	}
	return b, nil
}

// Session is a running session as [Client.Sessions] lists it.
type Session struct {
	// ID is what [Client.Connect] and [Client.Stop] take.
	ID        string
	StartedAt time.Time
	// Duration is the limit the session was rented with, 0 for none.
	Duration time.Duration
	// ExpiresAt is when the session ends on its own, the zero time for one
	// without a limit.
	ExpiresAt time.Time
	Country   string
	Timezone  string
	// ProxyHost is the host of the session's proxy, PublicIP the address
	// its traffic leaves from.
	ProxyHost string
	PublicIP  string
	// Identity is the device the session is; its Token is empty on a
	// deployment that does not list it yet.
	Identity Identity

	grpcURL string
}

// Sessions lists the sessions the client's key holds, oldest first.
//
// Use it to find sessions the process lost - after a restart, or from
// another machine. Without it a rental is only reachable through the handle
// that created it, so a crash between rent and stop leaves a paid session
// running with nothing able to name it.
//
// Only live sessions are listed; a stopped one is gone, not reported as
// ended.
//
// @returns []Session oldest first, empty when the key holds none
//
// Reports a [*RentError] when the API refuses the call. A key without
// running sessions is an empty list, not a failure.
//
// @example
//
//	sessions, err := client.Sessions(ctx)
//	if err != nil {
//	    log.Fatal(err)
//	}
//	for _, s := range sessions {
//	    fmt.Println(s.ID, s.Country, time.Until(s.ExpiresAt).Round(time.Second))
//	}
func (c *Client) Sessions(ctx context.Context) ([]Session, error) {
	infos, err := c.api.sessions(ctx, c.apiKey)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := make([]Session, len(infos))
	for i, info := range infos {
		out[i] = info.session(now)
	}
	return out, nil
}

func (b sessionInfo) session(now time.Time) Session {
	s := Session{
		ID:        b.SessionId,
		StartedAt: time.Unix(b.StartTime, 0),
		Duration:  time.Duration(b.RentDuration) * time.Second,
		Country:   b.CountryCode,
		Timezone:  b.Timezone,
		ProxyHost: b.ProxyHost,
		PublicIP:  b.PublicIp,
		grpcURL:   b.GrpcUrl,
	}
	if b.RemainingSeconds != nil {
		s.ExpiresAt = now.Add(time.Duration(*b.RemainingSeconds) * time.Second)
	}
	if b.Identity != nil {
		s.Identity = *b.Identity
	}
	return s
}

// Connect attaches to a running session of the client's key.
//
// The returned handle did not rent the session: detach from it with
// [CloudBrowser.CloseConn], which leaves the session running, or end the
// session with [CloudBrowser.Close].
//
// @param sessionID - [Session.ID] of [Client.Sessions], or [CloudBrowser.SessionId] of the handle that rented it
//
// @returns *CloudBrowser attached to the session
//
// Reports a [*RentError] with [RentSessionNotFound] when the key holds no
// running session by that id, and a plain error when the connection cannot
// be opened.
//
// @see [ConnectSession] - attaches with a session token alone, for a process that does not hold the API key
//
// @example
//
//	sessions, _ := client.Sessions(ctx)
//	browser, err := client.Connect(ctx, sessions[0].ID)
//	if err != nil {
//	    log.Fatal(err)
//	}
//	defer browser.CloseConn() // detach; the session keeps running
func (c *Client) Connect(ctx context.Context, sessionID string) (*CloudBrowser, error) {
	infos, err := c.api.sessions(ctx, c.apiKey)
	if err != nil {
		return nil, err
	}
	for _, info := range infos {
		if info.SessionId != sessionID {
			continue
		}
		token, err := c.api.sessionToken(ctx, opConnect, c.apiKey, sessionID)
		if err != nil {
			return nil, err
		}
		b := &CloudBrowser{
			sessionToken: token,
			apiKey:       c.apiKey,
			api:          c.api,
			sessionId:    info.SessionId,
			grpcUrl:      info.GrpcUrl,
			countryCode:  info.CountryCode,
			timezone:     info.Timezone,
		}
		if info.Identity != nil {
			b.identity = *info.Identity
		} else {
			b.identity = Identity{Country: info.CountryCode, Timezone: info.Timezone}
		}
		if err := b.connect(); err != nil {
			return nil, err
		}
		return b, nil
	}
	return nil, &RentError{Op: opConnect, Code: RentSessionNotFound}
}

// SessionToken returns a further token for a running session of the
// client's key, to pass on to whoever is to drive that session.
//
// The token drives the one session and nothing else: it cannot rent, list
// or stop, and it ends with the session. The receiver attaches with
// [ConnectSession], which also takes the session's id and gRPC URL
// ([CloudBrowser.GrpcUrl] of a handle on it). The handle a rent returns
// already carries a token, [CloudBrowser.SessionToken]; this is for a
// session there is no handle on, or to give each receiver a token of its
// own.
//
// @param sessionID - [Session.ID] or [CloudBrowser.SessionId] of the session
//
// @returns string the token; it is not shown again
//
// Reports a [*RentError] with [RentSessionNotFound] when the key holds no
// running session by that id.
//
// @example
//
//	token, err := client.SessionToken(ctx, browser.SessionId())
//	if err != nil {
//	    log.Fatal(err)
//	}
//	// hand grpcURL, sessionID and token to the process that drives it
func (c *Client) SessionToken(ctx context.Context, sessionID string) (string, error) {
	return c.api.sessionToken(ctx, opToken, c.apiKey, sessionID)
}

// Stop ends a session by its id, without a handle on it.
//
// @param sessionID - [Session.ID] or [CloudBrowser.SessionId] of the session to end
//
// @returns *SessionUsage what the session consumed over its whole life; nil when the server could not report it
//
// Reports a [*RentError] when the API refuses the call, with
// [RentSessionNotFound] for a session that is already gone.
//
// @example
//
//	usage, err := client.Stop(ctx, sessionID)
func (c *Client) Stop(ctx context.Context, sessionID string) (*SessionUsage, error) {
	return c.api.stop(ctx, c.apiKey, sessionID)
}

// StopAll ends every session the client's key holds.
//
// The blunt instrument, for cleaning up after a run that leaked sessions - a
// crashed worker pool, an interrupted test. It ends sessions this process
// never created, including ones another machine is using, so it is not a way
// to tidy up "my" sessions in a shared account.
//
// @returns int how many sessions were stopped
//
// Reports a [*RentError] when the API refuses the call.
//
// @example
//
//	stopped, err := client.StopAll(ctx)
func (c *Client) StopAll(ctx context.Context) (int, error) {
	return c.api.stopAll(ctx, c.apiKey)
}

// RentError is the rent API refusing a call: a rent, a stop, a listing.
// Recover it with errors.As and branch on Code:
//
//	var refused *browserscale.RentError
//	if errors.As(err, &refused) {
//	    switch refused.Code {
//	    case browserscale.RentNoCapacity:
//	        // try again later
//	    case browserscale.RentInvalidProxy, browserscale.RentProxyConnectionFailed:
//	        // another proxy
//	    }
//	}
//
// An API that cannot be reached at all is a plain error instead.
type RentError struct {
	// Op is the call that was refused: "rent", "stop", "stopAll",
	// "sessions", "connect" or "sessionToken".
	Op string
	// Code is the API's code, one of the Rent… constants. Codes are added
	// over time, so handle the ones you know and treat the rest as a
	// failure.
	Code string
	// Message says why, where the code alone does not. Often empty.
	Message string
}

// Error is the message the SDK gave before RentError, with the code in the
// same place, so code that reads it out of the text keeps working.
func (e *RentError) Error() string {
	what := "failed to " + failedTo(e.Op)
	if e.Op == opRent {
		what = "rent session failed"
	}
	if e.Message == "" {
		return what + ": " + e.Code
	}
	return what + ": " + e.Code + ": " + e.Message
}

// The codes of a [RentError].
const (
	// The key: missing, unknown, of a suspended account, or of one without
	// a feature the rent needs.
	RentAPIKeyRequired    = "API_KEY_REQUIRED"
	RentInvalidAPIKey     = "INVALID_API_KEY"
	RentAccountSuspended  = "ACCOUNT_SUSPENDED"
	RentFeatureNotEnabled = "FEATURE_NOT_ENABLED"

	// The account: its balance does not carry another browser, or it runs
	// as many as it may at once.
	RentInsufficientCredits = "INSUFFICIENT_CREDITS"
	RentSessionLimitReached = "SESSION_LIMIT_REACHED"

	// The options. RentInvalidDuration is a duration the account may not
	// rent for, RentInvalidIdentity a token that is none, RentUnknownGPU a
	// graphics card by a name none goes by.
	RentInvalidDuration = "INVALID_RENT_DURATION"
	RentInvalidIdentity = "INVALID_FINGERPRINT"
	RentUnknownGPU      = "UNKNOWN_GPU"

	// The proxy. RentInvalidProxy is one that cannot be a proxy as given,
	// RentProxyRequired a rent without one on a deployment that has no
	// managed proxies, RentProxyConnectionFailed one that did not connect,
	// RentProxyNotReady one that stopped answering while the browser was
	// built, RentProxyIPInUse an exit IP another account is on, and
	// RentProxyCheckUnavailable the proxy could not be checked right now.
	RentInvalidProxy          = "INVALID_PROXY"
	RentProxyRequired         = "PROXY_SERVER_NOT_CONFIGURED"
	RentProxyConnectionFailed = "PROXY_CONNECTION_FAILED"
	RentProxyNotReady         = "PROXY_NOT_READY"
	RentProxyIPInUse          = "PROXY_IP_IN_USE"
	RentProxyCheckUnavailable = "PROXY_CHECK_UNAVAILABLE"

	// The service, all of them worth another try later: no browser is free,
	// the browser could not be built, rents are paused or the service is
	// down for maintenance, restarting, or could not record the rent.
	RentNoCapacity            = "NO_CAPACITY_AVAILABLE"
	RentBrowserCreationFailed = "BROWSER_CREATION_FAILED"
	RentPaused                = "RENTS_PAUSED"
	RentMaintenance           = "MAINTENANCE"
	RentShuttingDown          = "SERVER_SHUTTING_DOWN"
	RentUnavailable           = "SERVICE_UNAVAILABLE"

	// A session: the key holds none by that id, or it is another account's.
	RentSessionNotFound = "SESSION_NOT_FOUND"
	RentUnauthorized    = "UNAUTHORIZED"
)
