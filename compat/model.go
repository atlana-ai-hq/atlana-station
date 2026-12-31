package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// model is a fake OpenAI-compatible server. Asked with Basalto's tools, it
// searches once and then answers.
type model struct {
	srv *httptest.Server

	mu    sync.Mutex
	calls []chat
}

type chat struct {
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	Tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
	Stream bool `json:"stream"`
}

func startModel() *model {
	m := &model{}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"fake"}]}`)
	})
	mux.HandleFunc("/v1/chat/completions", m.chat)
	m.srv = httptest.NewServer(mux)
	return m
}

func (m *model) url() string { return m.srv.URL + "/v1" }
func (m *model) close()      { m.srv.Close() }

func (m *model) chat(w http.ResponseWriter, r *http.Request) {
	var c chat
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	m.calls = append(m.calls, c)
	m.mu.Unlock()
	msg := map[string]any{"role": "assistant", "content": "The widget is painted."}
	if c.offers("basalto__search") && c.text("tool") == "" {
		msg = map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{
			"id": "call_1", "type": "function",
			"function": map[string]any{"name": "basalto__search", "arguments": `{"query":"widget"}`}}}}
	}
	usage := map[string]any{"prompt_tokens": 10, "completion_tokens": 5}
	if c.Stream {
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": msg, "finish_reason": "stop"}}, "usage": usage})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", b)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg}}, "usage": usage})
}

func (c chat) offers(tool string) bool {
	for _, t := range c.Tools {
		if t.Function.Name == tool {
			return true
		}
	}
	return false
}

func (c chat) text(role string) string {
	var out []string
	for _, m := range c.Messages {
		if m.Role == role {
			out = append(out, m.Content)
		}
	}
	return strings.Join(out, "\n")
}

// check says whether the task's model got the brief and the search result.
func (m *model) check() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	brief, search := false, false
	for _, c := range m.calls {
		brief = brief || strings.Contains(c.text("system"), "teal")
		search = search || strings.Contains(c.text("tool"), "teal")
	}
	switch {
	case !brief:
		return errors.New("the model didn't get Basalto's brief")
	case !search:
		return errors.New("the model's search in Basalto didn't return the decision")
	}
	return nil
}

func (m *model) seen() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return fmt.Sprintf("the fake model got %d calls", len(m.calls))
}
