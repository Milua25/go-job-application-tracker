package browser

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
)

const (
	bridgePollWait    = 25 * time.Second
	bridgeCommandWait = 15 * time.Second
	bridgeSeenWindow  = 35 * time.Second
	maxBridgeBody     = 2 << 20
)

type bridgeConfig struct {
	Token string `json:"token"`
	Port  int    `json:"port"`
}

type bridgeCommand struct {
	ID      string `json:"id"`
	Action  string `json:"action"`
	Payload any    `json:"payload,omitempty"`
}

type bridgeResult struct {
	ID    string          `json:"id"`
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// EnsureBridgeToken reads or creates token.json inside extDir so the unpacked
// Chrome extension and `autopilot review` share a local loopback secret.
func EnsureBridgeToken(extDir string, port int) (string, error) {
	if err := os.MkdirAll(extDir, 0o700); err != nil {
		return "", fmt.Errorf("create extension directory %s: %w", extDir, err)
	}
	path := filepath.Join(extDir, "token.json")
	var cfg bridgeConfig
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	changed := false
	if strings.TrimSpace(cfg.Token) == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("generate bridge token: %w", err)
		}
		cfg.Token = hex.EncodeToString(buf)
		changed = true
	}
	if cfg.Port != port {
		cfg.Port = port
		changed = true
	}
	if changed {
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return "", err
		}
		data = append(data, '\n')
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return "", fmt.Errorf("write %s: %w", path, err)
		}
	}
	return cfg.Token, nil
}

// Bridge runs a loopback-only HTTP command queue that lets `autopilot review`
// trigger [f]ill and [d]raft inside the user's regular Chrome via the local
// unpacked extension (without DevTools / CDP automation).
type Bridge struct {
	token string
	port  int
	srv   *http.Server
	cmdCh chan bridgeCommand

	mu       sync.Mutex
	pending  map[string]chan bridgeResult
	lastSeen time.Time
}

// NewBridge creates a Bridge handler without binding a TCP port.
func NewBridge(token string) *Bridge {
	return &Bridge{
		token:   token,
		cmdCh:   make(chan bridgeCommand, 8),
		pending: map[string]chan bridgeResult{},
	}
}

// StartBridge ensures token.json exists in extDir, binds strictly to
// 127.0.0.1:<port>, and serves until ctx is cancelled or Close is called.
func StartBridge(ctx context.Context, port int, extDir string) (*Bridge, error) {
	token, err := EnsureBridgeToken(extDir, port)
	if err != nil {
		return nil, err
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", addr, err)
	}
	b := NewBridge(token)
	b.port = port
	b.srv = &http.Server{
		Handler:           b.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = b.srv.Serve(ln)
	}()
	go func() {
		<-ctx.Done()
		b.Close()
	}()
	return b, nil
}

// Close shuts down the bridge server.
func (b *Bridge) Close() {
	if b == nil || b.srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = b.srv.Shutdown(ctx)
}

// Connected reports whether the Chrome extension polled recently.
func (b *Bridge) Connected() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.lastSeen.IsZero() && time.Since(b.lastSeen) < bridgeSeenWindow
}

func (b *Bridge) markSeen() {
	b.mu.Lock()
	b.lastSeen = time.Now()
	b.mu.Unlock()
}

// Handler returns the HTTP handler enforcing chrome-extension:// origin checks
// and constant-time X-Autopilot-Token validation.
func (b *Bridge) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		b.markSeen()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("GET /poll", b.handlePoll)
	mux.HandleFunc("POST /result", b.handleResult)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && !strings.HasPrefix(origin, "chrome-extension://") {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		got := r.Header.Get("X-Autopilot-Token")
		if len(b.token) == 0 || subtle.ConstantTimeCompare([]byte(got), []byte(b.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (b *Bridge) handlePoll(w http.ResponseWriter, r *http.Request) {
	b.markSeen()
	timer := time.NewTimer(bridgePollWait)
	defer timer.Stop()

	select {
	case cmd := <-b.cmdCh:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cmd)
	case <-timer.C:
		w.WriteHeader(http.StatusNoContent)
	case <-r.Context().Done():
		w.WriteHeader(http.StatusNoContent)
	}
}

func (b *Bridge) handleResult(w http.ResponseWriter, r *http.Request) {
	b.markSeen()
	var res bridgeResult
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBridgeBody)).Decode(&res); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	b.mu.Lock()
	ch, ok := b.pending[res.ID]
	if ok {
		delete(b.pending, res.ID)
	}
	b.mu.Unlock()
	if ok {
		select {
		case ch <- res:
		default:
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (b *Bridge) dispatch(ctx context.Context, action string, payload any, out any) error {
	if !b.Connected() {
		return errors.New("Chrome extension is not connected")
	}
	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return err
	}
	id := hex.EncodeToString(idBytes)
	ch := make(chan bridgeResult, 1)

	b.mu.Lock()
	b.pending[id] = ch
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
	}()

	cmd := bridgeCommand{ID: id, Action: action, Payload: payload}
	waitCtx, cancel := context.WithTimeout(ctx, bridgeCommandWait)
	defer cancel()

	select {
	case b.cmdCh <- cmd:
	case <-waitCtx.Done():
		return fmt.Errorf("timed out sending %s to Chrome extension", action)
	}

	select {
	case res := <-ch:
		if !res.OK {
			if res.Error != "" {
				return errors.New(res.Error)
			}
			return fmt.Errorf("Chrome extension %s failed", action)
		}
		if out != nil && len(res.Data) > 0 {
			return json.Unmarshal(res.Data, out)
		}
		return nil
	case <-waitCtx.Done():
		return fmt.Errorf("timed out waiting for Chrome extension (%s)", action)
	}
}

// Fill triggers form autofill across the active tab and its iframes in regular Chrome.
func (b *Bridge) Fill(ctx context.Context, c resume.Contact) (Result, error) {
	var data struct {
		Supported bool     `json:"supported"`
		Filled    []string `json:"filled"`
	}
	payload := buildFillPayload(genericATS.fields, c)
	if err := b.dispatch(ctx, "fill", payload, &data); err != nil {
		return Result{}, err
	}
	return Result{Supported: data.Supported, Filled: data.Filled}, nil
}

// ExtractQuestions scans the active tab and its iframes for empty custom questions.
func (b *Bridge) ExtractQuestions(ctx context.Context) ([]Question, error) {
	var qs []Question
	if err := b.dispatch(ctx, "extract_questions", nil, &qs); err != nil {
		return nil, err
	}
	return qs, nil
}

// FillAnswers fills drafted answers into fields tagged by ExtractQuestions.
func (b *Bridge) FillAnswers(ctx context.Context, answers map[string]string) ([]string, error) {
	if len(answers) == 0 {
		return nil, nil
	}
	var filled []string
	if err := b.dispatch(ctx, "fill_answers", map[string]any{"answers": answers}, &filled); err != nil {
		return nil, err
	}
	return filled, nil
}
