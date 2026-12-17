package ipqc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSubmitPaceUsesConfiguredInterval(t *testing.T) {
	submitPace.mu.Lock()
	last, gap := submitPace.last, submitPace.gap
	submitPace.last, submitPace.gap = time.Time{}, 0
	submitPace.mu.Unlock()
	t.Cleanup(func() {
		submitPace.mu.Lock()
		submitPace.last, submitPace.gap = last, gap
		submitPace.mu.Unlock()
	})
	zero := context.WithValue(t.Context(), submitGapKey{}, time.Duration(0))
	if err := waitSubmitPace(zero); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Millisecond)
	defer cancel()
	if err := waitSubmitPace(context.WithValue(ctx, submitGapKey{}, time.Second)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("configured wait did not respect timeout: %v", err)
	}
	if err := waitSubmitPace(context.WithValue(ctx, submitGapKey{}, time.Duration(0))); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled request received a slot: %v", err)
	}
	if err := waitSubmitPace(zero); err != nil {
		t.Fatal(err)
	}
}

func TestSubmitRejectsInvalidInterval(t *testing.T) {
	for _, body := range []string{`{"submitGapMs":-1}`, `{"submitGapMs":10001}`} {
		w := httptest.NewRecorder()
		(&server{}).submit(w, httptest.NewRequest(http.MethodPost, "/api/submit", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	}
}
