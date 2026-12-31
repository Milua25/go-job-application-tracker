package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/resume"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnsureBridgeToken(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "ext")
	tok1, err := EnsureBridgeToken(dir, 48271)
	require.NoError(t, err)
	assert.Len(t, tok1, 64)

	info, err := os.Stat(filepath.Join(dir, "token.json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// Second call reuses token and updates port.
	tok2, err := EnsureBridgeToken(dir, 49000)
	require.NoError(t, err)
	assert.Equal(t, tok1, tok2)

	var cfg bridgeConfig
	raw, err := os.ReadFile(filepath.Join(dir, "token.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &cfg))
	assert.Equal(t, 49000, cfg.Port)
}

func TestBridge_AuthAndOriginChecks(t *testing.T) {
	t.Parallel()
	b := NewBridge("secret-token")
	h := b.Handler()

	// Missing token -> 401
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	// Wrong origin -> 403
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("X-Autopilot-Token", "secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// Valid extension origin + token -> 200
	req = httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("Origin", "chrome-extension://abcdefghijklmnop")
	req.Header.Set("X-Autopilot-Token", "secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, b.Connected())
}

func TestBridge_RoundTripFillAndDraft(t *testing.T) {
	t.Parallel()
	b := NewBridge("tok")
	b.markSeen()
	h := b.Handler()

	// Simulate extension polling once and returning result.
	respond := func(data any) <-chan bridgeCommand {
		got := make(chan bridgeCommand, 1)
		go func() {
			pollReq := httptest.NewRequest(http.MethodGet, "/poll", nil)
			pollReq.Header.Set("X-Autopilot-Token", "tok")
			pollRec := httptest.NewRecorder()
			h.ServeHTTP(pollRec, pollReq)

			var cmd bridgeCommand
			_ = json.Unmarshal(pollRec.Body.Bytes(), &cmd)
			got <- cmd

			rawData, _ := json.Marshal(data)
			body, _ := json.Marshal(bridgeResult{ID: cmd.ID, OK: true, Data: rawData})
			resReq := httptest.NewRequest(http.MethodPost, "/result", bytes.NewReader(body))
			resReq.Header.Set("X-Autopilot-Token", "tok")
			resRec := httptest.NewRecorder()
			h.ServeHTTP(resRec, resReq)
		}()
		return got
	}

	gotFill := respond(map[string]any{"supported": true, "filled": []string{"email", "EEO (gender)"}})
	res, err := b.Fill(context.Background(), resume.Contact{Email: "a@b.com", EEOOptOut: true})
	require.NoError(t, err)
	assert.True(t, res.Supported)
	assert.Equal(t, []string{"email", "EEO (gender)"}, res.Filled)
	assert.Equal(t, "fill", (<-gotFill).Action)

	gotQs := respond([]Question{{ID: "0:q1", Label: "Why us?", Multiline: true}})
	qs, err := b.ExtractQuestions(context.Background())
	require.NoError(t, err)
	require.Len(t, qs, 1)
	assert.Equal(t, "0:q1", qs[0].ID)
	assert.Equal(t, "extract_questions", (<-gotQs).Action)

	gotAns := respond([]string{"0:q1"})
	filled, err := b.FillAnswers(context.Background(), map[string]string{"0:q1": "Because!"})
	require.NoError(t, err)
	assert.Equal(t, []string{"0:q1"}, filled)
	assert.Equal(t, "fill_answers", (<-gotAns).Action)
}
