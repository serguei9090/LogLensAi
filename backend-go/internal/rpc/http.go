package rpc

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"

	"loglensai/backend-go/internal/models"
)

const (
	// EnvAPIToken is the environment variable used to supply a shared bearer
	// token to the sidecar HTTP server.
	EnvAPIToken = "LOGLENS_API_TOKEN"
	// EnvAllowedOrigins is an optional comma-separated list of additional
	// allowed HTTP Origin values.
	EnvAllowedOrigins = "LOGLENS_ALLOWED_ORIGINS"
)

var defaultAllowedOrigins = []string{
	"tauri://localhost",
	"http://tauri.localhost",
	"http://localhost:4000",
	"http://127.0.0.1:4000",
	"http://localhost:5173",
	"http://127.0.0.1:5173",
}

// HTTPSecurityConfig configures Origin allowlisting and Bearer token
// authentication for the sidecar HTTP server.
type HTTPSecurityConfig struct {
	// APIToken is the required shared secret for Authorization: Bearer <token>.
	APIToken string
	// AllowedOrigins overrides the default origin allowlist when non-nil.
	// When nil, DefaultAllowedOrigins() plus EnvAllowedOrigins are used.
	AllowedOrigins []string
}

// DefaultAllowedOrigins returns a copy of the built-in localhost/Tauri origin allowlist.
func DefaultAllowedOrigins() []string {
	out := make([]string, len(defaultAllowedOrigins))
	copy(out, defaultAllowedOrigins)
	return out
}

// ResolveAllowedOrigins merges the built-in allowlist with any valid
// comma-separated origins provided via extraEnv (e.g. LOGLENS_ALLOWED_ORIGINS).
// Wildcard entries ("*") are ignored.
func ResolveAllowedOrigins(extraEnv string) []string {
	seen := make(map[string]struct{}, len(defaultAllowedOrigins))
	origins := make([]string, 0, len(defaultAllowedOrigins))

	add := func(raw string) {
		norm := normalizeOrigin(raw)
		if norm == "" || norm == "*" {
			return
		}
		if _, exists := seen[norm]; exists {
			return
		}
		seen[norm] = struct{}{}
		origins = append(origins, norm)
	}

	for _, o := range defaultAllowedOrigins {
		add(o)
	}
	for _, o := range strings.Split(extraEnv, ",") {
		add(o)
	}
	return origins
}

// GenerateAPIToken returns a cryptographically random 32-byte hex-encoded token.
func GenerateAPIToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("rpc: generate API token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// LoadOrGenerateAPIToken reads LOGLENS_API_TOKEN from the environment, or
// generates a fresh 32-byte random hex token if unset/empty.
func LoadOrGenerateAPIToken() (token string, generated bool, err error) {
	if configured := strings.TrimSpace(os.Getenv(EnvAPIToken)); configured != "" {
		return configured, false, nil
	}
	tok, err := GenerateAPIToken()
	if err != nil {
		return "", false, err
	}
	return tok, true, nil
}

func normalizeOrigin(origin string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(origin), "/"))
}

func buildAllowedOriginSet(origins []string) map[string]struct{} {
	set := make(map[string]struct{}, len(origins))
	for _, raw := range origins {
		norm := normalizeOrigin(raw)
		if norm == "" || norm == "*" {
			continue
		}
		set[norm] = struct{}{}
	}
	return set
}

func extractBearerToken(authHeader string) (string, bool) {
	parts := strings.SplitN(strings.TrimSpace(authHeader), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	token := strings.TrimSpace(parts[1])
	if token == "" {
		return "", false
	}
	return token, true
}

// WithHTTPSecurity wraps an http.Handler (such as the mux serving /rpc and
// /api/stream_chat) with strict Origin allowlisting and constant-time Bearer
// token authentication.
func WithHTTPSecurity(next http.Handler, cfg HTTPSecurityConfig) http.Handler {
	origins := cfg.AllowedOrigins
	if origins == nil {
		origins = ResolveAllowedOrigins(os.Getenv(EnvAllowedOrigins))
	}
	allowedSet := buildAllowedOriginSet(origins)
	expectedToken := []byte(cfg.APIToken)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			if _, ok := allowedSet[normalizeOrigin(origin)]; !ok {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			applyCORS(w, origin)
		}

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		provided, ok := extractBearerToken(r.Header.Get("Authorization"))
		if len(expectedToken) == 0 || !ok || subtle.ConstantTimeCompare([]byte(provided), expectedToken) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="LogLensAi"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// NewHTTPHandler builds the POST /rpc handler, mirroring aiohttp_handler in
// sidecar/src/api.py: read the whole body, decode as a JSONRPCRequest,
// Dispatch it, write the response back as JSON.
//
// Callers serving HTTP MUST wrap the returned *http.ServeMux with
// WithHTTPSecurity (after mounting any extra routes such as MountStreamChat)
// so both /rpc and /api/stream_chat enforce Origin allowlisting and Bearer
// token authentication.
func NewHTTPHandler(reg *Registry) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusMethodNotAllowed)
			_ = json.NewEncoder(w).Encode(models.NewErrorResponse(nil, &models.RPCError{
				Code:    CodeInvalidRequest,
				Message: "Invalid Request",
			}))
			return
		}

		body, err := io.ReadAll(r.Body)
		if err != nil {
			// Mirrors aiohttp_handler's generic `except Exception` branch
			// (a body read failure is not a pydantic ValidationError).
			writeJSON(w, http.StatusInternalServerError, models.NewErrorResponse(nil, &models.RPCError{
				Code:    CodeInternalError,
				Message: "Internal error: " + err.Error(),
			}))
			return
		}

		// Mirrors `await request.json()` raising JSONDecodeError, which
		// aiohttp_handler's `except Exception` catches as -32603/500 (it is
		// NOT a pydantic ValidationError, so it does not hit the -32600 path).
		if !json.Valid(body) {
			writeJSON(w, http.StatusInternalServerError, models.NewErrorResponse(nil, &models.RPCError{
				Code:    CodeInternalError,
				Message: "Internal error: invalid JSON",
			}))
			return
		}

		// Mirrors `JSONRPCRequest(**body)` raising ValidationError (e.g. a
		// missing required "method" field) -> -32600/400.
		var req models.JSONRPCRequest
		if err := json.Unmarshal(body, &req); err != nil || req.Method == "" {
			writeJSON(w, http.StatusBadRequest, models.NewErrorResponse(nil, &models.RPCError{
				Code:    CodeInvalidRequest,
				Message: "Invalid Request",
			}))
			return
		}

		// Disable disk-writing export_logs over HTTP even if the caller passed
		// a stdio-configured Registry directly to NewHTTPHandler.
		if req.Method == "export_logs" {
			writeJSON(w, http.StatusOK, models.NewErrorResponse(req.ID, &models.RPCError{
				Code:    CodeMethodNotFound,
				Message: "export_logs is disabled over HTTP transport",
			}))
			return
		}

		resp := reg.Dispatch(req)
		writeJSON(w, http.StatusOK, resp)
	})
	return mux
}

func applyCORS(w http.ResponseWriter, allowedOrigin string) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", allowedOrigin)
	h.Add("Vary", "Origin")
	h.Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Accept")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("rpc: failed to write JSON response: %v", err)
	}
}

// ListenAndServe starts the secured HTTP transport on the given address (e.g.
// "127.0.0.1:5000"), binding to 127.0.0.1 by default.
func ListenAndServe(addr string, reg *Registry) error {
	token, _, err := LoadOrGenerateAPIToken()
	if err != nil {
		return err
	}
	handler := WithHTTPSecurity(NewHTTPHandler(reg), HTTPSecurityConfig{
		APIToken:       token,
		AllowedOrigins: ResolveAllowedOrigins(os.Getenv(EnvAllowedOrigins)),
	})
	log.Printf("rpc: HTTP server listening on %s", addr)
	return http.ListenAndServe(addr, handler)
}
