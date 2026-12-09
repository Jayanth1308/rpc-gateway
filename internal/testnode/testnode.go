// Package testnode is a fake JSON-RPC node for tests: it reports a settable
// head block, can fail on demand, and counts the methods it was asked for.
package testnode

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
)

// Node is one fake upstream.
type Node struct {
	*httptest.Server

	mu    sync.Mutex
	head  uint64
	fail  bool
	calls map[string]int
}

// New starts a fake node at the given head.
func New(head uint64) *Node {
	n := &Node{head: head, calls: map[string]int{}}
	n.Server = httptest.NewServer(http.HandlerFunc(n.serve))
	return n
}

// SetHead moves the node's head block.
func (n *Node) SetHead(h uint64) { n.mu.Lock(); n.head = h; n.mu.Unlock() }

// SetFail makes every request return HTTP 502.
func (n *Node) SetFail(f bool) { n.mu.Lock(); n.fail = f; n.mu.Unlock() }

// Calls returns how often a method was requested.
func (n *Node) Calls(method string) int { n.mu.Lock(); defer n.mu.Unlock(); return n.calls[method] }

func (n *Node) serve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	n.mu.Lock()
	n.calls[req.Method]++
	head, fail := n.head, n.fail
	n.mu.Unlock()
	if fail {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	result := fmt.Sprintf(`"0x%x"`, head)
	if req.Method == "eth_sendRawTransaction" {
		result = `"0xabc"`
	}
	fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, orNull(req.ID), result)
}

func orNull(b json.RawMessage) string {
	if len(b) == 0 {
		return "null"
	}
	return string(b)
}
