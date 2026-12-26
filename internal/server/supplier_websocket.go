package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wsw/codex-gateway/internal/cpaprotocol"
	"github.com/wsw/codex-gateway/internal/egress"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
	"github.com/wsw/codex-gateway/internal/security"
	"github.com/wsw/codex-gateway/internal/store"
)

// The validated gateway frame is also the input to routing. Only adapt the
// outgoing copy, after model rewriting and the same-connection history check.
func supplierSocketFrame(body []byte) ([]byte, error) {
	fields, err := cpaprotocol.Object(body)
	if err != nil {
		return nil, err
	}
	fields["type"] = json.RawMessage(`"response.create"`)
	fields["store"] = json.RawMessage("false")
	delete(fields, "stream")
	delete(fields, "background")
	// Codex/CPA metadata may include per-turn request headers.
	delete(fields, "client_metadata")
	return json.Marshal(fields)
}

func supplierSocketUnavailable() *gatewayproxy.Failure {
	return wsFailure(502, "supplier_egress_unavailable", "供应商 WebSocket 连接暂时不可用")
}

// Gorilla reads the CONNECT and 101 responses without http.Transport's
// MaxResponseHeaderBytes. Bound the entire handshake, including TLS records.
// Only the dialer reads the connection until it returns successfully.
type supplierHandshakeConn struct {
	net.Conn
	limit *io.LimitedReader
}

func (c *supplierHandshakeConn) Read(b []byte) (int, error) {
	if c.limit != nil {
		return c.limit.Read(b)
	}
	return c.Conn.Read(b)
}

func (s *Server) dialSupplierSocket(ctx context.Context, value store.ModelSupplier, route egress.Resolution) (*websocket.Conn, *gatewayproxy.Failure) {
	if !value.ResponsesWSEnabled || !s.supplierWebSocketAvailable(value) {
		return nil, featureUnavailable()
	}
	target, ok := egress.SupplierBaseURL(value.BaseURL, "v1")
	if !ok {
		return nil, supplierSocketUnavailable()
	}
	transport, err := s.supplierTransport(value.ID, target.Hostname(), route)
	if err != nil {
		return nil, supplierSocketUnavailable()
	}
	key, err := security.DecryptSupplierKey(s.config.APIKeyEncryptionKey, value.ID, value.Ciphertext)
	if err != nil || key == "" {
		return nil, supplierSocketUnavailable()
	}
	target.Scheme = "wss"
	target.Path += "/responses"
	headers := make(http.Header)
	supplierHeaders(headers, value.Provider, key)
	// Gorilla normalizes wss to https before invoking Proxy. Reuse the
	// supplier transport's exact origin check and signed CONNECT ticket.
	// Never use DefaultDialer (which accepts ambient proxy settings).
	dialer := websocket.Dialer{
		HandshakeTimeout: 15 * time.Second,
		Proxy:            transport.Proxy, NetDialContext: transport.DialContext,
	}
	if s.config.EgressControlURL.Scheme == "https" {
		// Gorilla's CONNECT implementation speaks HTTP. For a TLS control
		// origin wrap that hop as well, keeping end-to-end supplier TLS.
		control := s.config.EgressControlURL
		dialer.Proxy = func(req *http.Request) (*url.URL, error) {
			u, err := transport.Proxy(req)
			if err != nil {
				return nil, err
			}
			u.Scheme = "http"
			if u.Port() == "" {
				u.Host = net.JoinHostPort(u.Hostname(), "443")
			}
			return u, nil
		}
		dialer.NetDialContext = (&tls.Dialer{
			NetDialer: &net.Dialer{Timeout: 5 * time.Second},
			Config:    &tls.Config{ServerName: control.Hostname(), MinVersion: tls.VersionTLS12},
		}).DialContext
	}
	var handshake *supplierHandshakeConn
	var stop func() bool
	dial := dialer.NetDialContext
	dialer.NetDialContext = func(dialCtx context.Context, network, address string) (net.Conn, error) {
		raw, err := dial(dialCtx, network, address)
		if err != nil {
			return nil, err
		}
		stop = context.AfterFunc(ctx, func() { _ = raw.Close() })
		handshake = &supplierHandshakeConn{Conn: raw, limit: &io.LimitedReader{R: raw, N: 256 << 10}}
		return handshake, nil
	}
	conn, resp, err := dialer.DialContext(ctx, target.String(), headers)
	if stop != nil {
		stop()
	}
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if resp != nil {
			return nil, gatewayproxy.SanitizeSupplierFailure(resp)
		}
		return nil, supplierSocketUnavailable()
	}
	handshake.limit = nil
	return conn, nil
}
