package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResponsesTransientAffinityID(t *testing.T) {
	const raw = `{"id":"resp_private","model":"m","usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`
	const stream = "data: " + `{"type":"response.completed","response":` + raw + "}\n\ndata: [DONE]\n\n"
	for _, supplier := range []bool{false, true} {
		for media, payload := range map[string]string{"application/json": raw, "text/event-stream": stream} {
			w := httptest.NewRecorder()
			var result Result
			var err error
			if supplier {
				var fail *Failure
				result, fail = forwardSupplierResponses(t.Context(), w, &http.Response{Body: io.NopCloser(strings.NewReader(payload))}, media, Result{})
				if fail != nil {
					t.Fatal(fail)
				}
			} else if media == "application/json" {
				_, _, _, err = streamJSON(w, strings.NewReader(payload), &result.ResponseID)
			} else {
				_, _, _, _, err = streamSSE(w, strings.NewReader(payload), &result.ResponseID)
			}
			if err != nil || result.ResponseID != "resp_private" || w.Body.String() != payload {
				t.Fatalf("incorrect %s forwarding (supplier=%v): %v", media, supplier, err)
			}
			out, err := json.Marshal(result)
			if err != nil || strings.Contains(string(out), "resp_private") {
				t.Fatal("leaked transient id")
			}
		}
	}
	id := "response"
	parseSSEData([]byte(`{"type":"response.output_text.delta","id":"event-id"}`), &id)
	if id != "response" {
		t.Fatal("event id replaced the response id")
	}
}
