package browserscale

import (
	"context"
	"errors"
	"strings"

	"github.com/browserscale/browserscale-go/generated"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// CloudBrowser is the SDK-side handle for an active browserscale browser session.
//
// One CloudBrowser corresponds to exactly one browser context. Its own methods
// act on the context as a whole (proxy, cookies, storage, network, usage);
// everything that acts on a document is on [Page], which
// [CloudBrowser.FocusedPage] returns.
type CloudBrowser struct {
	// sessionToken is what every call on the session is made with. It
	// drives this one session and nothing else of the account.
	sessionToken string
	// apiKey is the account's key, which the session is stopped with on
	// the rent API. Empty on a handle of [ConnectSession], which holds the
	// token alone.
	apiKey string
	// api is the rent API the session was rented from, which is where it
	// is stopped.
	api            rentAPI
	sessionId      string
	grpcUrl        string
	countryCode    string
	timezone       string
	acceptLanguage string
	identity       Identity

	client generated.BrowserClient
	conn   interface{ Close() error }
}

// StopBrowser releases the session and closes the gRPC connection.
//
// Calls the browserscale stop endpoint to release the rental, then closes the
// underlying gRPC connection. Safe to call multiple times — subsequent
// calls on a closed connection return an error from the second close.
//
// @returns *SessionUsage what the session consumed over its whole life, read
//
//	as it was torn down - no [CloudBrowser.GetUsage] call is needed before
//	stopping. Nil when the server could not report it.
//
// Reports a plain error when the stop API or the connection close fails. The
// session is released either way; retrying a stop is safe. On a handle of
// [ConnectSession] it reports [ErrCannotStop] and leaves the handle as it
// is: a session token drives its session but does not end it.
//
// @see [CloudBrowser.Close] - same operation with a background context, for defer
//
// @example
//
//	usage, err := browser.StopBrowser(ctx)
//	if err != nil {
//	    log.Fatal(err)
//	}
//	if usage != nil {
//	    fmt.Printf("ran %.0fs, %.1fs CPU, peak %d MB\n",
//	        usage.WallTime, usage.CpuTime, usage.PeakMemory>>20)
//	}
func (c *CloudBrowser) StopBrowser(ctx context.Context) (*SessionUsage, error) {
	if c.apiKey == "" {
		return nil, ErrCannotStop
	}
	usage, stopErr := c.api.stop(ctx, c.apiKey, c.sessionId)
	closeErr := c.conn.Close()
	if stopErr != nil {
		return nil, stopErr
	}
	return usage, closeErr
}

// Close is the defer-friendly form of [CloudBrowser.StopBrowser]: it uses a
// background context and drops the final usage. Call StopBrowser instead when
// you want the usage.
//
// Reports a plain error when the stop API or the connection close fails. The
// session is released either way; retrying a stop is safe.
//
// On a handle of [ConnectSession], which cannot end the session, Close
// detaches instead, like [CloudBrowser.CloseConn]: the session keeps running
// until whoever rented it stops it.
//
// @example
//
//	browser, err := client.Rent(ctx, browserscale.RentOptions{})
//	if err != nil { log.Fatal(err) }
//	defer browser.Close()
func (c *CloudBrowser) Close() error {
	if c.apiKey == "" {
		return c.conn.Close()
	}
	_, err := c.StopBrowser(context.Background())
	return err
}

// ErrCannotStop is what [CloudBrowser.StopBrowser] reports on a handle of
// [ConnectSession]: a session token drives its session but does not end it.
// The account that rented the session ends it, with [Client.Stop] or the
// handle of its rent.
var ErrCannotStop = errors.New("browserscale: a session token cannot stop its session; the account's API key does (Client.Stop)")

// ConnectSession attaches to a running session with a session token alone,
// without the API key of the account that rented it.
//
// This is the side a session is handed to. Whoever rented it passes on three
// values - [CloudBrowser.GrpcUrl], [CloudBrowser.SessionId] and a token,
// [CloudBrowser.SessionToken] or a further one from [Client.SessionToken] -
// and the receiver drives the session with them. The token opens that one
// session and nothing else of the account: it cannot rent, list, or stop.
//
// Nothing is sent yet; a token the session does not hold shows in the first
// call, as an error with INVALID_SESSION_TOKEN. The handle knows only what
// it was given, so [CloudBrowser.Identity], [CloudBrowser.CountryCode] and
// [CloudBrowser.Timezone] are empty on it.
//
// @param grpcURL - the session's gRPC endpoint, [CloudBrowser.GrpcUrl] of the handle that rented it
// @param sessionID - [CloudBrowser.SessionId] of the session
// @param sessionToken - a token of that session
//
// @returns *CloudBrowser attached to the session; its [CloudBrowser.Close] detaches and leaves the session running
//
// Reports a plain error when a value is missing or the connection cannot be
// opened.
//
// @example
//
//	// The renting side, which holds the API key:
//	grpcURL, id, token := browser.GrpcUrl(), browser.SessionId(), browser.SessionToken()
//
//	// The driving side, which gets only these three:
//	browser, err := browserscale.ConnectSession(grpcURL, id, token)
//	if err != nil {
//	    log.Fatal(err)
//	}
//	defer browser.Close() // detaches; the session keeps running
func ConnectSession(grpcURL, sessionID, sessionToken string) (*CloudBrowser, error) {
	if grpcURL == "" || sessionID == "" || sessionToken == "" {
		return nil, errors.New("browserscale: ConnectSession takes the session's gRPC URL, its id and a session token")
	}
	b := &CloudBrowser{sessionToken: sessionToken, sessionId: sessionID, grpcUrl: grpcURL}
	if err := b.connect(); err != nil {
		return nil, err
	}
	return b, nil
}

// CloseConn closes only the gRPC connection, leaving the server-side session
// running.
//
// Use this to detach without releasing the rental — the common case when you
// attached with [Client.Connect] to act on a session owned elsewhere, or when a
// short-lived handle should not outlive its work but the session must. Contrast
// with [CloudBrowser.Close] / [CloudBrowser.StopBrowser], which also release the
// rental via the stop endpoint.
//
// Reports a plain error when the connection cannot be closed cleanly. The local
// handle is unusable afterwards regardless.
//
// @example
//
//	browser, err := client.Connect(ctx, sessionID)
//	if err != nil { log.Fatal(err) }
//	defer browser.CloseConn() // detach; the session keeps running
func (c *CloudBrowser) CloseConn() error {
	return c.conn.Close()
}

// dialGrpc opens a gRPC client connection, choosing transport security from
// the URL scheme: "grpcs://" dials with TLS against the system root CAs,
// "grpc://" (or no scheme, for older servers) dials plaintext.
func dialGrpc(grpcUrl string, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	target := grpcUrl
	creds := insecure.NewCredentials()
	switch {
	case strings.HasPrefix(grpcUrl, "grpcs://"):
		target = strings.TrimPrefix(grpcUrl, "grpcs://")
		creds = credentials.NewClientTLSFromCert(nil, "")
	case strings.HasPrefix(grpcUrl, "grpc://"):
		target = strings.TrimPrefix(grpcUrl, "grpc://")
	}
	return grpc.NewClient(target, append([]grpc.DialOption{grpc.WithTransportCredentials(creds)}, opts...)...)
}

// connect dials the browser's gRPC endpoint and finishes the handle. The
// handle exists before the connection because the connection's interceptor
// builds Pages of it.
func (c *CloudBrowser) connect() error {
	conn, err := dialGrpc(c.grpcUrl, grpc.WithChainUnaryInterceptor(c.pageClosedInterceptor))
	if err != nil {
		return err
	}
	c.client = generated.NewBrowserClient(conn)
	c.conn = conn
	return nil
}

// --- Getters ---

// SessionId returns the unique server-assigned id for this browser session.
func (c *CloudBrowser) SessionId() string { return c.sessionId }

// SessionToken returns the token this handle drives the session with.
//
// Pass it on, with [CloudBrowser.SessionId] and [CloudBrowser.GrpcUrl], to
// whoever is to drive the session without the account's API key; they attach
// with [ConnectSession]. It opens this one session, cannot stop it, and ends
// with it.
func (c *CloudBrowser) SessionToken() string { return c.sessionToken }

// GrpcUrl returns the gRPC endpoint the session is connected to.
func (c *CloudBrowser) GrpcUrl() string { return c.grpcUrl }

// CountryCode returns the ISO-3166 country code the server allocated for this
// session (drives geo-IP and locale defaults).
func (c *CloudBrowser) CountryCode() string { return c.countryCode }

// Timezone returns the IANA timezone the session was provisioned with
// (e.g. "Europe/Berlin").
func (c *CloudBrowser) Timezone() string { return c.timezone }

// AcceptLanguage returns the Accept-Language header value the session was
// provisioned with.
func (c *CloudBrowser) AcceptLanguage() string { return c.acceptLanguage }

// Identity returns what the session's pages see of its device and of where
// it is: the cores and memory, the screen, the graphics card, the languages,
// timezone and keyboard, the user agent.
//
// Its Token is the device: given to a later rent as [RentOptions.Identity]
// it brings back the same cores and memory, the same mouse and keyboard with
// the same hand on them, and a graphics card of the same model. Keep it with
// whatever the session logged into, so the account meets the device it knows.
//
// The identity is fixed when the session is rented, so this is no call.
//
// @returns Identity of the session
//
// @example
//
//	browser, err := client.Rent(ctx, browserscale.RentOptions{})
//	if err != nil { log.Fatal(err) }
//	id := browser.Identity()
//	fmt.Println(id.Cores, id.MemoryGB, id.GPU, id.Timezone)
//	saveForAccount(id.Token)
//
//	// later, the same device again
//	browser, err = client.Rent(ctx, browserscale.RentOptions{Identity: savedToken})
func (c *CloudBrowser) Identity() Identity { return c.identity }
