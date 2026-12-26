package server

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestSupplierSocketFrameIsolatedFromRouting(t *testing.T) {
	h := wsHistory{model: "gpt-test", responseID: "resp_1"}
	turn, err := h.prepare([]byte(`{"type":"response.append","background":false,"input":[{"type":"function_call_output","call_id":"abc","output":"ok"}],"client_metadata":{"ws_request_header_traceparent":"private"}}`))
	if err != nil {
		t.Fatal(err)
	}
	data, err := supplierSocketFrame(turn.body)
	if err != nil {
		t.Fatal(err)
	}
	in, out := wsObject(turn.body), wsObject(data)
	if string(in["stream"]) != "true" || wsString(in["type"]) != "response.append" ||
		wsString(out["type"]) != "response.create" || wsString(out["previous_response_id"]) != "resp_1" ||
		string(out["store"]) != "false" || out["stream"] != nil || out["background"] != nil || out["client_metadata"] != nil ||
		string(in["input"]) != string(out["input"]) {
		t.Fatal("supplier frame lost tool state or leaked transport metadata")
	}
	warm, err := (&wsHistory{}).prepare([]byte(`{"type":"response.create","model":"gpt-test","generate":false}`))
	if err != nil {
		t.Fatal(err)
	}
	data, err = supplierSocketFrame(warm.body)
	if err != nil || string(wsObject(data)["generate"]) != "false" || string(wsObject(data)["input"]) != "[]" {
		t.Fatalf("invalid supplier prewarm: %v", err)
	}
}

func TestSupplierSocketWatchInvalidation(t *testing.T) {
	s := &Server{}
	a := s.watchSupplierSocket("a", "group")
	b := s.watchSupplierSocket("b", "group")
	other := s.watchSupplierSocket("other", "")
	s.invalidateSupplierSockets("a")
	s.invalidateSupplierSockets("a")
	s.invalidateSupplierSockets("")
	select {
	case <-a.retired:
	default:
		t.Fatal("edited credential did not retire the socket")
	}
	select {
	case <-b.retired:
		t.Fatal("another credential was retired")
	default:
	}
	s.invalidateSupplierSockets("group")
	select {
	case <-b.retired:
	default:
		t.Fatal("membership change failed to retire a socket")
	}
	select {
	case <-other.retired:
		t.Fatal("unrelated socket retired")
	default:
	}
	s.unwatchSupplierSocket(other)
	s.unwatchSupplierSocket(a)
	if len(s.wsConnections.suppliers) != 0 {
		t.Fatal("stale socket watch")
	}
}

func TestSupplierSocketTransportCannotOverrideRules(t *testing.T) {
	s := &Server{}
	s.config.PublicURL, _ = url.Parse("https://hub.example.com")
	supplier := store.ModelSupplier{
		ID: "external", Provider: "codex", Enabled: true, ResponsesWSEnabled: true,
		Models: []string{"gpt-test"}, BaseURL: "https://supplier.example.com",
		Rule: feature.Rule{Only: []string{"stream"}, Policy: "strict"},
	}
	layer := []store.UpstreamLayerEligibility{{Accounts: []store.UpstreamAccountEligibility{
		{ID: "oauth", ConcurrentLimit: 2}, {ID: "external", ConcurrentLimit: 1},
	}}}
	for _, tc := range []struct {
		name   string
		change func(*store.ModelSupplier)
	}{
		{"disabled", func(v *store.ModelSupplier) { v.ResponsesWSEnabled = false }},
		{"local", func(v *store.ModelSupplier) { v.BaseURL = "https://hub.example.com:443/v1/" }},
		{"excluded", func(v *store.ModelSupplier) { v.Rule.Exclude = []string{"input_image"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := supplier
			tc.change(&v)
			x := &wsExchange{wsSession: &wsSession{}}
			p := &preparedAPIRequest{socket: x, endpoint: "responses", model: "gpt-test", features: feature.Facts{Present: map[string]bool{"responses": true, "stream": true, "input_image": true}}}
			sel, failure := p.mixedSelection(layer, map[string]store.ModelSupplier{v.ID: v}, nil)
			if failure == nil {
				failure = x.restrictSocket(t.Context(), s, p, sel, "scope")
			}
			if failure == nil || failure.Code != "upstream_feature_unavailable" || len(sel.limits) != 0 {
				t.Fatalf("strict reservation dropped: %+v, %v", sel.limits, failure)
			}
		})
	}
}

func TestSupplierSocketFrameRejectsDuplicates(t *testing.T) {
	if _, err := supplierSocketFrame(json.RawMessage(`{"type":"response.create","type":"response.append"}`)); err == nil {
		t.Fatal("accepted duplicate type")
	}
}
