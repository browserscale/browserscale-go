package browserscale

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type rentRequest struct {
	RentDuration  int    `json:"rentDuration"`
	APIKey        string `json:"apiKey"`
	ProxyHost     string `json:"proxyHost"`
	ProxyPort     int    `json:"proxyPort"`
	ProxyUsername string `json:"proxyUsername"`
	ProxyPassword string `json:"proxyPassword"`
	CountryCode   string `json:"countryCode,omitempty"`
	Timezone      string `json:"timezone,omitempty"`
	Fingerprint   string `json:"fingerprint,omitempty"`
	Gpu           string `json:"gpu,omitempty"`
	ProxyScheme   string `json:"proxyScheme,omitempty"`
	MasqueProxy   string `json:"masqueProxy,omitempty"`
}

// apiStatus is how every answer of the rent API says whether it worked.
type apiStatus struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

func (s *apiStatus) status() *apiStatus { return s }

type rentResponse struct {
	apiStatus
	GrpcUrl   string `json:"grpcUrl"`
	SessionId string `json:"sessionId"`
	// SessionToken is what the session is driven with.
	SessionToken   string    `json:"sessionToken"`
	CountryCode    string    `json:"countryCode,omitempty"`
	Timezone       string    `json:"timezone,omitempty"`
	AcceptLanguage string    `json:"acceptLanguage,omitempty"`
	Fingerprint    string    `json:"fingerprint,omitempty"`
	Identity       *Identity `json:"identity,omitempty"`
}

// identity is what the answer says of the session's device. A server from
// before it described the identity names only the token and the region.
func (r *rentResponse) identity() Identity {
	if r.Identity != nil {
		return *r.Identity
	}
	return Identity{Token: r.Fingerprint, Country: r.CountryCode, Timezone: r.Timezone}
}

type stopRequest struct {
	SessionId string `json:"sessionId"`
	APIKey    string `json:"apiKey"`
}

type stopResponse struct {
	apiStatus
	Usage *usageJSON `json:"usage,omitempty"`
}

type usageJSON struct {
	WallTime      float64 `json:"wallTime"`
	CpuTime       float64 `json:"cpuTime"`
	MinMemory     float64 `json:"minMemory"`
	AverageMemory float64 `json:"averageMemory"`
	PeakMemory    float64 `json:"peakMemory"`
	RenderersUsed int     `json:"renderersUsed"`
	FramesCreated int     `json:"framesCreated"`
	BytesReceived float64 `json:"bytesReceived"`
	BytesSent     float64 `json:"bytesSent"`
}

func (u *usageJSON) toSessionUsage() *SessionUsage {
	if u == nil {
		return nil
	}
	return &SessionUsage{
		WallTime:      u.WallTime,
		CpuTime:       u.CpuTime,
		MinMemory:     int64(u.MinMemory),
		AverageMemory: int64(u.AverageMemory),
		PeakMemory:    int64(u.PeakMemory),
		RenderersUsed: u.RenderersUsed,
		FramesCreated: u.FramesCreated,
		BytesReceived: int64(u.BytesReceived),
		BytesSent:     int64(u.BytesSent),
	}
}

// rentAPI is where the rent API is and what reaches it.
type rentAPI struct {
	endpoint string
	http     *http.Client
}

// The calls of the rent API, as RentError.Op names them.
const (
	opRent     = "rent"
	opStop     = "stop"
	opStopAll  = "stopAll"
	opSessions = "sessions"
	opConnect  = "connect"
	opToken    = "sessionToken"
)

// failedTo is how an error says which call did not get through.
func failedTo(op string) string {
	switch op {
	case opRent:
		return "rent browser"
	case opStop:
		return "stop browser"
	case opStopAll:
		return "stop browsers"
	case opSessions:
		return "list browsers"
	case opConnect:
		return "connect to browser"
	case opToken:
		return "get a session token"
	}
	return "call the API"
}

// post sends one call and reads its answer into out. An answer that says it
// failed is a *RentError.
func (a rentAPI) post(ctx context.Context, op, path string, in any, out interface{ status() *apiStatus }) error {
	what := failedTo(op)
	if ctx == nil {
		ctx = context.Background()
	}
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("failed to %s: %v", what, err)
	}
	endpoint := strings.TrimRight(a.endpoint, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to %s: %v", what, err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := a.http
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to %s: %w", what, err)
	}
	defer resp.Body.Close()

	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		// Named explicitly, because an endpoint can be missing on a
		// deployment from before it: letting that fall through would report
		// a JSON decode failure against an error page, which says nothing
		// about the actual problem.
		if resp.StatusCode == http.StatusNotFound {
			return fmt.Errorf("failed to %s: the API at %s does not have %s", what, endpoint, path)
		}
		return fmt.Errorf("failed to %s: the API at %s answered HTTP %d with something that is not its JSON", what, endpoint, resp.StatusCode)
	}
	if st := out.status(); !st.Success {
		code := st.Error
		if code == "" {
			code = fmt.Sprintf("HTTP_%d", resp.StatusCode)
		}
		return &RentError{Op: op, Code: code, Message: st.Message}
	}
	return nil
}

func (a rentAPI) rent(ctx context.Context, req rentRequest) (*rentResponse, error) {
	var resp rentResponse
	if err := a.post(ctx, opRent, "/rent", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

type stopAllResponse struct {
	apiStatus
	Stopped int `json:"stopped"`
}

func (a rentAPI) stopAll(ctx context.Context, apiKey string) (int, error) {
	var resp stopAllResponse
	if err := a.post(ctx, opStopAll, "/stopAll", listSessionsRequest{APIKey: apiKey}, &resp); err != nil {
		return 0, err
	}
	return resp.Stopped, nil
}

type listSessionsRequest struct {
	APIKey string `json:"apiKey"`
}

// sessionInfo is one running session as the API lists it.
type sessionInfo struct {
	SessionId string `json:"sessionId"`
	// GrpcUrl is the endpoint the session is driven from.
	GrpcUrl string `json:"grpcUrl"`
	// StartTime is unix seconds.
	StartTime int64 `json:"startTime"`
	// RentDuration is the rental length in seconds; 0 means unlimited.
	RentDuration int `json:"rentDuration"`
	// RemainingSeconds counts down to the end of the rental, and is nil for
	// an unlimited one.
	RemainingSeconds *int   `json:"remainingSeconds"`
	CountryCode      string `json:"countryCode"`
	Timezone         string `json:"timezone"`
	ProxyHost        string `json:"proxyHost"`
	// PublicIp is the address the session egresses from.
	PublicIp string `json:"publicIp"`
	// Identity is the device the session is, nil on a deployment that does
	// not list it yet.
	Identity *Identity `json:"identity,omitempty"`
}

type listSessionsResponse struct {
	apiStatus
	Sessions []sessionInfo `json:"sessions"`
}

func (a rentAPI) sessions(ctx context.Context, apiKey string) ([]sessionInfo, error) {
	var resp listSessionsResponse
	if err := a.post(ctx, opSessions, "/sessions", listSessionsRequest{APIKey: apiKey}, &resp); err != nil {
		return nil, err
	}
	return resp.Sessions, nil
}

type sessionTokenResponse struct {
	apiStatus
	GrpcUrl      string `json:"grpcUrl"`
	SessionToken string `json:"sessionToken"`
}

// sessionToken asks for a further token of a running session of the key's
// account. op is the call it is made for, which is what a refusal names.
func (a rentAPI) sessionToken(ctx context.Context, op, apiKey, sessionId string) (string, error) {
	var resp sessionTokenResponse
	if err := a.post(ctx, op, "/sessionToken", stopRequest{SessionId: sessionId, APIKey: apiKey}, &resp); err != nil {
		return "", err
	}
	if resp.SessionToken == "" {
		return "", fmt.Errorf("failed to %s: the API at %s returned no session token", failedTo(op), strings.TrimRight(a.endpoint, "/"))
	}
	return resp.SessionToken, nil
}

func (a rentAPI) stop(ctx context.Context, apiKey string, sessionId string) (*SessionUsage, error) {
	var resp stopResponse
	if err := a.post(ctx, opStop, "/stop", stopRequest{SessionId: sessionId, APIKey: apiKey}, &resp); err != nil {
		return nil, err
	}
	return resp.Usage.toSessionUsage(), nil
}
