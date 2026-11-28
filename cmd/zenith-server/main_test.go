package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequireLLMWithoutProvider(t *testing.T) {
	w := httptest.NewRecorder()
	if requireLLM(w, nil) {
		t.Fatal("requireLLM(nil) = true, want false")
	}
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status %d, want 503", w.Code)
	}
	var resp QueryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || !strings.Contains(resp.Error, "no LLM provider") {
		t.Errorf("body %q (err %v), want a QueryResponse error about the missing provider", w.Body.String(), err)
	}
}
