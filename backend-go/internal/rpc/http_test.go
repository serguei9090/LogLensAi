package rpc

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"loglensai/backend-go/internal/ai/graph"
	"loglensai/backend-go/internal/models"
)

const testAPIToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func newSecuredTestServer(t *testing.T, reg *Registry, mountExtra func(*http.ServeMux)) *httptest.Server {
	t.Helper()
	mux := NewHTTPHandler(reg)
	if mountExtra != nil {
		mountExtra(mux)
	}
	handler := WithHTTPSecurity(mux, HTTPSecurityConfig{
		APIToken:       testAPIToken,
		AllowedOrigins: DefaultAllowedOrigins(),
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func doAuthedPOST(t *testing.T, url string, body []byte, origin string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testAPIToken)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s failed: %v", url, err)
	}
	return resp
}

func TestHTTPHandlerRPCRoundTrip(t *testing.T) {
	r := newTestRegistry()
	srv := newSecuredTestServer(t, r, nil)

	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"get_health","params":{}}`)
	resp := doAuthedPOST(t, srv.URL+"/rpc", body, "http://localhost:5173")
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, "http://localhost:5173")
	}
	if got := resp.Header.Get("Vary"); got != "Origin" {
		t.Errorf("Vary = %q, want %q", got, "Origin")
	}
	if got := resp.Header.Get("Access-Control-Allow-Credentials"); got != "" {
		t.Errorf("Access-Control-Allow-Credentials = %q, want empty", got)
	}

	var decoded models.JSONRPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if decoded.Error != nil {
		t.Fatalf("unexpected error: %+v", decoded.Error)
	}
	// JSON numbers decode as float64 in Go's encoding/json.
	if idFloat, ok := decoded.ID.(float64); !ok || idFloat != 1 {
		t.Errorf("id = %v (%T), want 1", decoded.ID, decoded.ID)
	}
}

func TestHTTPHandlerMalformedJSONBody(t *testing.T) {
	r := newTestRegistry()
	srv := newSecuredTestServer(t, r, nil)

	resp := doAuthedPOST(t, srv.URL+"/rpc", []byte(`{not valid json`), "")
	defer resp.Body.Close()

	// Mirrors aiohttp_handler: a JSON decode failure is caught by the
	// generic `except Exception` branch -> 500 / -32603, not -32600.
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}
	var decoded models.JSONRPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		t.Fatalf("failed to decode error response: %v", err)
	}
	if decoded.Error == nil || decoded.Error.Code != CodeInternalError {
		t.Fatalf("error = %+v, want code %d", decoded.Error, CodeInternalError)
	}
}

func TestHTTPHandlerMissingMethodField(t *testing.T) {
	r := newTestRegistry()
	srv := newSecuredTestServer(t, r, nil)

	// Valid JSON, but missing the required "method" field -> shape/validation
	// error, mirrored as -32600/400 (Python: pydantic ValidationError).
	resp := doAuthedPOST(t, srv.URL+"/rpc", []byte(`{"jsonrpc":"2.0","id":1}`), "")
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	var decoded models.JSONRPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		t.Fatalf("failed to decode error response: %v", err)
	}
	if decoded.Error == nil || decoded.Error.Code != CodeInvalidRequest {
		t.Fatalf("error = %+v, want code %d", decoded.Error, CodeInvalidRequest)
	}
}

func TestHTTPHandlerMethodNotFound(t *testing.T) {
	r := newTestRegistry()
	srv := newSecuredTestServer(t, r, nil)

	body := []byte(`{"jsonrpc":"2.0","id":5,"method":"nope"}`)
	resp := doAuthedPOST(t, srv.URL+"/rpc", body, "")
	defer resp.Body.Close()

	var decoded models.JSONRPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if decoded.Error == nil || decoded.Error.Code != CodeMethodNotFound {
		t.Fatalf("error = %+v, want code %d", decoded.Error, CodeMethodNotFound)
	}
}

func TestHTTPSecurity_AllowedOriginPreflight(t *testing.T) {
	a := newTestApp(t)
	provider := &fakeAIProvider{}
	tools := graph.NewToolRegistry(a, nil)
	r := newTestRegistry()
	srv := newSecuredTestServer(t, r, func(mux *http.ServeMux) {
		MountStreamChat(mux, a, provider, tools)
	})

	routes := []string{"/rpc", "/api/stream_chat"}
	origins := []string{
		"tauri://localhost",
		"http://tauri.localhost",
		"http://localhost:4000",
		"http://127.0.0.1:4000",
		"http://localhost:5173",
		"http://127.0.0.1:5173",
	}

	for _, route := range routes {
		for _, origin := range origins {
			req, err := http.NewRequest(http.MethodOptions, srv.URL+route, nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			req.Header.Set("Origin", origin)
			req.Header.Set("Access-Control-Request-Method", "POST")
			req.Header.Set("Access-Control-Request-Headers", "content-type, authorization")

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("OPTIONS %s (%s): %v", route, origin, err)
			}
			resp.Body.Close()

			if resp.StatusCode != http.StatusNoContent {
				t.Errorf("OPTIONS %s (%s): status = %d, want 204", route, origin, resp.StatusCode)
			}
			if got := resp.Header.Get("Access-Control-Allow-Origin"); got != origin {
				t.Errorf("OPTIONS %s (%s): ACAO = %q, want %q", route, origin, got, origin)
			}
			if got := resp.Header.Get("Vary"); got != "Origin" {
				t.Errorf("OPTIONS %s (%s): Vary = %q, want Origin", route, origin, got)
			}
			if got := resp.Header.Get("Access-Control-Allow-Methods"); got != "POST, OPTIONS" {
				t.Errorf("OPTIONS %s (%s): ACAM = %q, want %q", route, origin, got, "POST, OPTIONS")
			}
			if got := resp.Header.Get("Access-Control-Allow-Headers"); got != "Content-Type, Authorization, Accept" {
				t.Errorf("OPTIONS %s (%s): ACAH = %q, want %q", route, origin, got, "Content-Type, Authorization, Accept")
			}
			if got := resp.Header.Get("Access-Control-Allow-Credentials"); got != "" {
				t.Errorf("OPTIONS %s (%s): ACAC = %q, want empty", route, origin, got)
			}
		}
	}
}

func TestHTTPSecurity_UntrustedOriginRejected(t *testing.T) {
	a := newTestApp(t)
	provider := &fakeAIProvider{}
	tools := graph.NewToolRegistry(a, nil)
	r := newTestRegistry()
	srv := newSecuredTestServer(t, r, func(mux *http.ServeMux) {
		MountStreamChat(mux, a, provider, tools)
	})

	untrustedOrigins := []string{
		"https://example.invalid",
		"http://localhost:5173.evil.com",
		"http://evil-localhost:5173",
		"null",
	}
	routes := []string{"/rpc", "/api/stream_chat"}

	for _, route := range routes {
		for _, origin := range untrustedOrigins {
			// Preflight OPTIONS must return 403 and no ACAO header.
			optReq, _ := http.NewRequest(http.MethodOptions, srv.URL+route, nil)
			optReq.Header.Set("Origin", origin)
			optResp, err := http.DefaultClient.Do(optReq)
			if err != nil {
				t.Fatalf("OPTIONS %s (%s): %v", route, origin, err)
			}
			optResp.Body.Close()

			if optResp.StatusCode != http.StatusForbidden {
				t.Errorf("OPTIONS %s (%s): status = %d, want 403", route, origin, optResp.StatusCode)
			}
			if got := optResp.Header.Get("Access-Control-Allow-Origin"); got != "" {
				t.Errorf("OPTIONS %s (%s): ACAO = %q, want empty", route, origin, got)
			}

			// POST (even with valid bearer token) must return 403 and no ACAO header.
			postResp := doAuthedPOST(t, srv.URL+route, []byte(`{"jsonrpc":"2.0","id":1,"method":"get_health","params":{}}`), origin)
			postBody, _ := io.ReadAll(postResp.Body)
			postResp.Body.Close()

			if postResp.StatusCode != http.StatusForbidden {
				t.Errorf("POST %s (%s): status = %d, want 403", route, origin, postResp.StatusCode)
			}
			if got := postResp.Header.Get("Access-Control-Allow-Origin"); got != "" {
				t.Errorf("POST %s (%s): ACAO = %q, want empty", route, origin, got)
			}
			if strings.Contains(string(postBody), `"result"`) {
				t.Errorf("POST %s (%s): leaked JSON-RPC result in 403 body: %s", route, origin, string(postBody))
			}
		}
	}
}

func TestHTTPSecurity_MissingOrInvalidBearerToken(t *testing.T) {
	a := newTestApp(t)
	provider := &fakeAIProvider{}
	tools := graph.NewToolRegistry(a, nil)
	r := newTestRegistry()
	srv := newSecuredTestServer(t, r, func(mux *http.ServeMux) {
		MountStreamChat(mux, a, provider, tools)
	})

	authCases := []struct {
		name   string
		header string
	}{
		{"missing", ""},
		{"wrong_scheme", "Basic dXNlcjpwYXNz"},
		{"empty_bearer", "Bearer "},
		{"wrong_token", "Bearer deadbeef"},
	}

	routes := []struct {
		path string
		body string
	}{
		{"/rpc", `{"jsonrpc":"2.0","id":1,"method":"get_health","params":{}}`},
		{"/api/stream_chat", `{"workspace_id":"ws1","message":"hello"}`},
	}

	for _, route := range routes {
		for _, tc := range authCases {
			t.Run(route.path+"_"+tc.name, func(t *testing.T) {
				req, err := http.NewRequest(http.MethodPost, srv.URL+route.path, strings.NewReader(route.body))
				if err != nil {
					t.Fatalf("NewRequest: %v", err)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Origin", "http://localhost:5173")
				if tc.header != "" {
					req.Header.Set("Authorization", tc.header)
				}

				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("POST %s: %v", route.path, err)
				}
				respBody, _ := io.ReadAll(resp.Body)
				resp.Body.Close()

				if resp.StatusCode != http.StatusUnauthorized {
					t.Errorf("status = %d, want 401", resp.StatusCode)
				}
				if strings.Contains(string(respBody), testAPIToken) {
					t.Errorf("error response leaked API token")
				}
			})
		}
	}
}

func TestHTTPSecurity_StreamChatValidBearerAndOrigin(t *testing.T) {
	a := newTestApp(t)
	provider := &fakeAIProvider{}
	tools := graph.NewToolRegistry(a, nil)
	r := newTestRegistry()
	srv := newSecuredTestServer(t, r, func(mux *http.ServeMux) {
		MountStreamChat(mux, a, provider, tools)
	})

	body := []byte(`{"workspace_id":"ws1","message":"investigate errors"}`)
	resp := doAuthedPOST(t, srv.URL+"/api/stream_chat", body, "tauri://localhost")
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "tauri://localhost" {
		t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, "tauri://localhost")
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", got)
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading stream body: %v", err)
	}
	if !strings.Contains(string(raw), "data: [DONE]") {
		t.Errorf("expected SSE [DONE] marker, got: %s", string(raw))
	}
}

func TestResolveAllowedOrigins_CustomAndNoWildcard(t *testing.T) {
	origins := ResolveAllowedOrigins("http://localhost:3000/, *, http://127.0.0.1:8080")
	set := buildAllowedOriginSet(origins)

	if _, ok := set["*"]; ok {
		t.Fatal("wildcard '*' must never be allowed")
	}
	if _, ok := set["http://localhost:3000"]; !ok {
		t.Errorf("expected custom origin http://localhost:3000 in allowlist: %v", origins)
	}
	if _, ok := set["http://127.0.0.1:8080"]; !ok {
		t.Errorf("expected custom origin http://127.0.0.1:8080 in allowlist: %v", origins)
	}
	if _, ok := set["tauri://localhost"]; !ok {
		t.Errorf("expected default origin tauri://localhost to remain in allowlist")
	}
}

func TestGenerateAPIToken(t *testing.T) {
	t1, err := GenerateAPIToken()
	if err != nil {
		t.Fatalf("GenerateAPIToken: %v", err)
	}
	t2, err := GenerateAPIToken()
	if err != nil {
		t.Fatalf("GenerateAPIToken: %v", err)
	}
	if len(t1) != 64 || len(t2) != 64 {
		t.Fatalf("token lengths = %d, %d; want 64 hex chars", len(t1), len(t2))
	}
	if t1 == t2 {
		t.Fatal("expected two generated tokens to be distinct")
	}
}
