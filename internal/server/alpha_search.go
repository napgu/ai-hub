package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/httpx"
)

const maxSearchIDBytes = 4096

// Only inspect the controls used for session selection or transport. Keep the
// original input, commands, settings and any future fields intact upstream.
func validateAlphaSearch(w http.ResponseWriter, r *http.Request, prepared *preparedAPIRequest, limit int64) bool {
	// A model route can increase the length after the incoming size check.
	if prepared.body.replayBytes > limit {
		badJSON(w, r, &http.MaxBytesError{Limit: limit})
		return false
	}
	if config.ModelFamilyOf(prepared.model) != config.ModelFamilyGPT {
		if prepared.requestedModel != "" {
			writeModelRouteIncompatible(w, r, prepared.requestedModel, prepared.model, "Alpha Search 只能路由到 Codex 模型")
		} else {
			httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "model_provider_mismatch", "Alpha Search 仅支持 Codex 模型")
		}
		return false
	}

	// The routing scanner already enforced a single top-level object and
	// model. Validate JSON syntax as CPA ignores search decode errors and
	// copies id into the scheduler's X-Session-ID header.
	var controls struct {
		ID     searchControl[string] `json:"id"`
		Stream searchControl[bool]   `json:"stream"`
	}
	if err := json.NewDecoder(prepared.body.replay()).Decode(&controls); err != nil {
		badJSON(w, r, err)
		return false
	}
	if id := controls.ID.value; id != nil {
		if len(*id) > maxSearchIDBytes || strings.IndexFunc(*id, unicode.IsControl) >= 0 {
			httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_search_id", "搜索会话 ID 无效")
			return false
		}
		prepared.searchID = strings.TrimSpace(*id)
	}
	if stream := controls.Stream.value; stream != nil && *stream {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "stream_not_supported", "Alpha Search 不支持流式响应")
		return false
	}
	return true
}

// Only Codex session hints and the validated search id participate. The
// caller-scoped hash stays local to the Gateway, including for large bodies.
func alphaSearchConversation(header http.Header, id, scope string) string {
	for _, name := range []string{"X-Codex-Parent-Thread-Id", "Thread-Id", "Thread_id", "Session-Id", "Session_id"} {
		value := strings.TrimSpace(header.Get(name))
		if value != "" && len(value) <= maxSearchIDBytes && strings.IndexFunc(value, unicode.IsControl) < 0 {
			return mixedConversationHash(scope, value)
		}
	}
	return mixedConversationHash(scope, id)
}

// A control may be omitted, but must have one unambiguous, non-null value
// when supplied. encoding/json also calls this for case-folded duplicates.
type searchControl[T string | bool] struct {
	value *T
}

func (c *searchControl[T]) UnmarshalJSON(data []byte) error {
	if c.value != nil || json.Unmarshal(data, &c.value) != nil || c.value == nil {
		return errors.New("invalid search control")
	}
	return nil
}
