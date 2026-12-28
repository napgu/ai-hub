package proxy

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

const MaxSocketTurns = 2048

const wsConnectionHeader = "X-Codex-Gateway-WS-Connection"

// ErrWebSocketUnsupported indicates an explicit refusal of native WS, not
// an unknown dispatch, a failed management probe or a network error.
var ErrWebSocketUnsupported = errors.New("proxy: native WebSocket unavailable")

// ResponseSocket is a dedicated link to CPA. The socket itself grants no
// dispatch rights. A single pending turn is registered only after admission.
type ResponseSocket struct {
	Conn               *websocket.Conn
	client             *Client
	id, user, affinity string
	// Accessed under ledger.mu. Bound the replay set by rotating long sessions.
	used map[string]bool
}

type WebSocketClaim struct {
	ConnectionID string `json:"connection_id"`
	RequestID    string `json:"request_id"`
	UserID       string `json:"user_id"`
	Affinity     string `json:"affinity"`
	Model        string `json:"model"`
	Generate     *bool  `json:"generate"`
}

type WebSocketGrant struct {
	Token  string `json:"token"`
	Groups string `json:"groups"`
}

type SocketDispatch struct {
	*dispatch
	socket                   *ResponseSocket
	model, groups, requestID string
	generate                 bool
}

// CheckWebSocket checks the live plugin and credential pool. Do not cache
// across upgrades, credential changes or individual turns.
func (c *Client) CheckWebSocket(ctx context.Context) error {
	if c == nil || c.AccountProvider() != "codex" || c.token == "" || c.ledger == nil {
		return ErrUnknownDispatch
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var cap struct {
		Protocol string `json:"protocol"`
		Ready    *bool  `json:"ready"`
	}
	if err := c.accountJSON(ctx, http.MethodGet, "websocket", &cap); err != nil {
		return err
	}
	if cap.Protocol != "responses_websocket_v1" || cap.Ready == nil {
		return ErrUnknownDispatch
	}
	if !*cap.Ready {
		return ErrWebSocketUnsupported
	}
	return nil
}

func (c *Client) DialResponsesWebSocket(ctx context.Context, src http.Header, user, affinity string) (*ResponseSocket, error) {
	if c.AccountProvider() != "codex" || c.ledger == nil || !gatewayUserPattern.MatchString(user) || !affinityScopePattern.MatchString(affinity) {
		return nil, errors.New("invalid websocket identity")
	}
	target := *c.baseURL
	switch target.Scheme {
	case "http":
		target.Scheme = "ws"
	case "https":
		target.Scheme = "wss"
	default:
		return nil, errors.New("invalid sidecar scheme")
	}
	target.Path = strings.TrimRight(target.Path, "/") + "/v1/responses"
	target.RawPath, target.RawQuery, target.Fragment = "", "", ""
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	id := base64.RawURLEncoding.EncodeToString(nonce[:])
	h := make(http.Header)
	c.copyAllowedHeaders(h, src)
	for name := range h {
		if strings.EqualFold(strings.ReplaceAll(name, "_", "-"), "X-Client-Request-Id") {
			h.Del(name)
		}
	}
	h.Del("Content-Type")
	h.Del("Accept")
	for _, name := range []string{"Version", "X-Codex-Turn-State"} {
		if v := src.Get(name); v != "" && len(v) <= 4096 && !strings.ContainsAny(v, "\r\n") {
			h.Set(name, v)
		}
	}
	// CPA keys its tool-call repair cache by this header before considering
	// session IDs. Never allow two API keys to choose the same cache key.
	h.Set("X-Client-Request-Id", uuid.NewString())
	h.Set("Authorization", "Bearer "+c.token)
	h.Set(affinityHeader, affinity)
	h.Set(gatewayUserHeader, user)
	h.Set(wsConnectionHeader, id)
	// Dial only the configured sidecar, without ambient proxies or redirects.
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second}
	conn, response, err := dialer.DialContext(ctx, target.String(), h)
	if response != nil {
		_ = response.Body.Close()
		if response.StatusCode == http.StatusUpgradeRequired {
			return nil, ErrWebSocketUnsupported
		}
	}
	if err != nil {
		return nil, err
	}
	return &ResponseSocket{Conn: conn, client: c, id: id, user: user, affinity: affinity, used: make(map[string]bool)}, nil
}

// Begin opens an ordinary, layer-scoped dispatch. A continuation may only be
// reported on the account that owns the upstream context, even on a retry.
func (s *ResponseSocket) Begin(ctx context.Context, options ForwardOptions, model string, generate bool, pinned string) (*SocketDispatch, error) {
	c := s.client
	if options.UserID != s.user || options.AffinityScope != s.affinity || model == "" {
		return nil, ErrUnknownDispatch
	}
	if err := c.CheckWebSocket(ctx); err != nil {
		return nil, err
	}
	if err := c.prepareAccountScope(ctx, &options); err != nil {
		return nil, err
	}
	headers := make(http.Header)
	if err := setGroupAccountScope(headers, options); err != nil {
		return nil, err
	}
	d, err := c.openDispatch(headers, options)
	if err != nil {
		return nil, err
	}
	turn := &SocketDispatch{dispatch: d, socket: s, model: model, groups: headers.Get(gatewayGroupsHeader), generate: generate}
	l := c.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	// Reject a continuation before sending its frame if the current turn's
	// channel has removed the pinned account. Record checks the attempt too.
	entry := l.entries[d.token]
	if entry == nil || (pinned != "" && !entry.personal && !entry.scope[pinned]) ||
		l.sockets[s.id] != nil || len(s.used) >= MaxSocketTurns {
		delete(l.entries, d.token)
		return nil, ErrUnknownDispatch
	}
	entry.pinned = pinned
	l.sockets[s.id] = turn
	return turn, nil
}

// ClaimWebSocket binds the unique CPA execution ID to the one pending
// generation. A retry of that callback is idempotent until Finish.
func (l *AllocationLedger) ClaimWebSocket(req WebSocketClaim) (WebSocketGrant, bool) {
	if l == nil || len(req.RequestID) != 36 || uuid.Validate(req.RequestID) != nil || req.Generate == nil {
		return WebSocketGrant{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.sockets[req.ConnectionID]
	if t == nil || t.socket.user != req.UserID || t.socket.affinity != req.Affinity || t.model != req.Model || t.generate != *req.Generate {
		return WebSocketGrant{}, false
	}
	if t.requestID == "" && !t.socket.used[req.RequestID] {
		t.socket.used[req.RequestID] = true
		t.requestID = req.RequestID
	}
	if t.requestID != req.RequestID {
		return WebSocketGrant{}, false
	}
	return WebSocketGrant{Token: t.token, Groups: t.groups}, true
}

// Attribute rejects unclaimed, synthetic or unattributed successful events.
func (t *SocketDispatch) Attribute(r *Result) bool {
	t.apply(r)
	return r.UpstreamAccountID != ""
}

// Finish invalidates the claim before the next turn can be admitted.
func (t *SocketDispatch) Finish(r *Result, failure *Failure) *Failure {
	l := t.ledger
	l.mu.Lock()
	delete(l.sockets, t.socket.id)
	l.mu.Unlock()
	t.apply(r)
	failure = t.failure(failure, 0)
	t.close()
	return failure
}
