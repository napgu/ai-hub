package gatewayplugin

import (
	"sync"
	"time"
)

// attempt is one account allocation of a request. A request has at most one
// live attempt; a failover replaces it.
type attempt struct {
	provider       string
	account        string
	rootKey        string
	bindKey        bindingKey
	bound          bool
	selectionID    string
	controlVersion uint64
	release        func(SlotOutcome)
	// accountFailure records that the upstream blamed this account, so the
	// conversation must not keep holding or reusing it.
	accountFailure bool
}

// requestState tracks one Gateway request from interception to completion.
type requestState struct {
	token     string
	generate  bool
	search    bool
	websocket *webSocketTurn
	created   time.Time
	current   *attempt
}

// finishedAttempt keeps what a late usage report needs after the request
// itself has completed.
type finishedAttempt struct {
	token    string
	attempt  *attempt
	finished time.Time
	released bool
}

// requestTable correlates the hooks of one request. The Gateway's request
// token arrives in headers or through a WebSocket claim at before-auth
// interception. Completion is keyed by host request id and usage by selection id.
type requestTable struct {
	mu          sync.Mutex
	byToken     map[string]*requestState
	byRequestID map[string]string
	bySelection map[string]*finishedAttempt
	now         func() time.Time
	maxAge      time.Duration
	lateWindow  time.Duration
	lastSweep   time.Time
}

func newRequestTable() *requestTable {
	return &requestTable{
		byToken: map[string]*requestState{}, byRequestID: map[string]string{}, bySelection: map[string]*finishedAttempt{},
		now: time.Now, maxAge: 6 * time.Hour, lateWindow: 10 * time.Minute,
	}
}

// Alpha Search bypasses CPA's normal interception and completion hooks. Its
// authenticated frontend opens the dispatch and the Gateway closes it by
// token. Bound abandoned slots even if the Gateway dies mid-request. This
// exceeds the Gateway's two-minute search timeout.
const searchLeaseTTL = 5 * time.Minute

func (t *requestTable) beginSearch(token string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byToken[token] != nil {
		return false
	}
	t.byToken[token] = &requestState{token: token, search: true, created: t.now()}
	return true
}

// A cancellation can arrive while the scheduler is reporting its allocation.
// Never recreate a closed dispatch or allocate a second time for one search.
func (t *requestTable) attachSearch(token string, next *attempt) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.byToken[token]
	if state == nil || !state.search || state.current != nil {
		return false
	}
	state.current = next
	return true
}

func (t *requestTable) completeSearch(token string) *attempt {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.byToken[token]
	if state == nil || !state.search {
		return nil
	}
	delete(t.byToken, token)
	return state.current
}

// begin registers a request at before-auth interception.
func (t *requestTable) begin(token, requestID string, generate bool) {
	if token == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.byToken[token]
	if state != nil && state.websocket != nil {
		return
	}
	if state == nil {
		state = &requestState{token: token, created: t.now()}
		t.byToken[token] = state
	}
	state.generate = state.generate || generate
	if requestID != "" {
		t.byRequestID[requestID] = token
	}
}

// Only the before hook can open a WebSocket turn. Repeated calls for the
// same execution are idempotent, and can never reset a consumed claim.
func (t *requestTable) beginWebSocket(token string, turn webSocketTurn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	id := turn.claim.RequestID
	if current := t.byToken[token]; current != nil {
		return t.byRequestID[id] == token && current.websocket != nil &&
			current.websocket.claim == turn.claim && current.websocket.groups == turn.groups
	}
	if t.byRequestID[id] != "" {
		return false
	}
	t.byRequestID[id] = token
	t.byToken[token] = &requestState{token: token, created: t.now(), generate: turn.claim.Generate, websocket: &turn}
	return true
}

// Even parallel scheduler callbacks may spend a claim only once. A retry
// cannot move an incremental turn to another account or reuse the token on
// the ordinary HTTP path by dropping the WebSocket headers.
func (t *requestTable) authorizePick(token string, turn *webSocketTurn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.byToken[token]
	if turn == nil {
		return state == nil || state.websocket == nil
	}
	if state == nil || state.websocket == nil || state.websocket.picked ||
		state.websocket.claim != turn.claim || state.websocket.groups != turn.groups {
		return false
	}
	state.websocket.picked = true
	return true
}

func (t *requestTable) attachWebSocket(token string, next *attempt) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.byToken[token]
	if state == nil || state.websocket == nil || !state.websocket.picked || state.current != nil {
		return false
	}
	state.current = next
	t.bySelection[next.selectionID] = &finishedAttempt{token: token, attempt: next}
	return true
}

// replace installs next as the request's live attempt and returns the one it
// supersedes. A second pick for the same request is a failover: the previous
// account failed in a way that let CPA move on.
func (t *requestTable) replace(token string, next *attempt) (previous *attempt) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.byToken[token]
	if state == nil {
		state = &requestState{token: token, generate: true, created: t.now()}
		t.byToken[token] = state
	}
	previous = state.current
	state.current = next
	if previous != nil && previous.selectionID != "" {
		t.bySelection[previous.selectionID] = &finishedAttempt{token: token, attempt: previous, finished: t.now(), released: true}
	}
	if next.selectionID != "" {
		t.bySelection[next.selectionID] = &finishedAttempt{token: token, attempt: next}
	}
	return previous
}

// complete removes a request by host request id and returns its state.
func (t *requestTable) complete(requestID string) *requestState {
	t.mu.Lock()
	defer t.mu.Unlock()
	token, ok := t.byRequestID[requestID]
	if !ok {
		return nil
	}
	delete(t.byRequestID, requestID)
	state := t.byToken[token]
	delete(t.byToken, token)
	if state != nil && state.current != nil && state.current.selectionID != "" {
		if finished := t.bySelection[state.current.selectionID]; finished != nil {
			finished.finished, finished.released = t.now(), true
		}
	}
	return state
}

// selection returns the attempt a usage record refers to. released reports
// whether its slot has already been given back.
func (t *requestTable) selection(selectionID string) (found *attempt, released bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	finished := t.bySelection[selectionID]
	if finished == nil {
		return nil, false
	}
	return finished.attempt, finished.released
}

// markAccountFailure flags a live attempt under the table lock.
func (t *requestTable) markAccountFailure(target *attempt) {
	t.mu.Lock()
	target.accountFailure = true
	t.mu.Unlock()
}

func (t *requestTable) accountFailed(target *attempt) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return target.accountFailure
}

// sweep drops state whose terminal event never arrived and returns the
// attempts whose slots must be given back. It is cheap and runs at most once
// a minute, from the request path.
func (t *requestTable) sweep() []*attempt {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if now.Sub(t.lastSweep) < time.Minute {
		return nil
	}
	t.lastSweep = now
	var stale []*attempt
	for token, state := range t.byToken {
		if now.Sub(state.created) > t.maxAge || state.search && now.Sub(state.created) > searchLeaseTTL {
			if state.current != nil {
				stale = append(stale, state.current)
			}
			delete(t.byToken, token)
		}
	}
	for requestID, token := range t.byRequestID {
		if t.byToken[token] == nil {
			delete(t.byRequestID, requestID)
		}
	}
	for selectionID, finished := range t.bySelection {
		if finished.released && now.Sub(finished.finished) > t.lateWindow {
			delete(t.bySelection, selectionID)
		} else if !finished.released && t.byToken[finished.token] == nil {
			delete(t.bySelection, selectionID)
		}
	}
	return stale
}
