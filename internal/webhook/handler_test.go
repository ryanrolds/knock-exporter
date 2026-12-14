package webhook

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

const testSecret = "test-secret"

var testNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

func sign(secret string, at time.Time, body string) string {
	timestamp := fmt.Sprintf("%d", at.UnixMilli())
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "." + body))

	return "t=" + timestamp + ",s=" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func newTestHandler(t *testing.T, includeTenant bool) (*Handler, *prometheus.Registry) {
	t.Helper()

	registry := prometheus.NewRegistry()
	handler := NewHandler(Config{
		Environments: []Environment{
			{Name: "development", Secret: "other-secret"},
			{Name: "production", Secret: testSecret},
		},
		Tolerance:     5 * time.Minute,
		IncludeTenant: includeTenant,
	}, registry, slog.New(slog.NewTextHandler(io.Discard, nil)))
	handler.now = func() time.Time { return testNow }

	return handler, registry
}

func post(handler http.Handler, body, signature string) int {
	request := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewBufferString(body))
	request.Header.Set(SignatureHeader, signature)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	return recorder.Code
}

func TestVerify(t *testing.T) {
	body := `{"type":"message.sent"}`
	valid := sign(testSecret, testNow, body)

	tests := []struct {
		name   string
		secret string
		header string
		body   string
		want   error
	}{
		{"valid", testSecret, valid, body, nil},
		{"wrong secret", "nope", valid, body, ErrInvalidSignature},
		{"body changed", testSecret, valid, body + " ", ErrInvalidSignature},
		{"too old", testSecret, sign(testSecret, testNow.Add(-6*time.Minute), body), body, ErrStaleSignature},
		{"from the future", testSecret, sign(testSecret, testNow.Add(6*time.Minute), body), body, ErrStaleSignature},
		{"no signature part", testSecret, "t=123", body, ErrMalformedSignature},
		{"empty", testSecret, "", body, ErrMalformedSignature},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Verify(tt.secret, tt.header, []byte(tt.body), testNow, 5*time.Minute)
			if got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMessageEvent(t *testing.T) {
	handler, registry := newTestHandler(t, false)

	body := `{"__typename":"Event","type":"message.undelivered","created_at":"2026-12-14T12:00:00Z",
		"data":{"__typename":"Message","id":"msg_1","channel_id":"chan-uuid","status":"undelivered","tenant":"acme",
			"channel":{"id":"chan-uuid","key":"postmark","type":"email","provider":"postmark"},
			"source":{"key":"plant-alert","type":"workflow","categories":["alerts"]},"workflow":"plant-alert"},
		"event_data":{"failure_reason":"retries_exhausted","failure_details":"timeout"}}`

	if code := post(handler, body, sign(testSecret, testNow, body)); code != http.StatusNoContent {
		t.Fatalf("got status %d", code)
	}

	want := `
# HELP knock_message_events_total Knock message events (sent, delivered, undelivered, bounced, read, ...).
# TYPE knock_message_events_total counter
knock_message_events_total{channel="postmark",channel_type="email",environment="production",event="undelivered",failure_reason="retries_exhausted",provider="postmark",source_type="workflow",workflow="plant-alert"} 1
# HELP knock_webhook_events_total Verified Knock webhook events, by event type.
# TYPE knock_webhook_events_total counter
knock_webhook_events_total{environment="production",type="message.undelivered"} 1
`
	err := testutil.GatherAndCompare(registry, strings.NewReader(want),
		"knock_message_events_total", "knock_webhook_events_total")
	if err != nil {
		t.Fatal(err)
	}
}

// Older payloads carry only the deprecated top-level fields.
func TestMessageEventFallbackFields(t *testing.T) {
	handler, registry := newTestHandler(t, true)

	body := `{"type":"message.sent","data":{"channel_id":"chan-uuid","workflow":"daily-report","tenant":"acme"},"event_data":null}`
	if code := post(handler, body, sign(testSecret, testNow, body)); code != http.StatusNoContent {
		t.Fatalf("got status %d", code)
	}

	want := `
# HELP knock_message_events_total Knock message events (sent, delivered, undelivered, bounced, read, ...).
# TYPE knock_message_events_total counter
knock_message_events_total{channel="chan-uuid",channel_type="",environment="production",event="sent",failure_reason="",provider="",source_type="",tenant="acme",workflow="daily-report"} 1
`
	if err := testutil.GatherAndCompare(registry, strings.NewReader(want), "knock_message_events_total"); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowRunAndOtherEvents(t *testing.T) {
	handler, registry := newTestHandler(t, false)

	bodies := []string{
		`{"type":"workflow_recipient_run.error","data":{"workflow":"plant-alert","status":"completed"},"event_data":null}`,
		`{"type":"commits.promoted","data":{"id":"commit_1"},"event_data":null}`,
	}
	for _, body := range bodies {
		if code := post(handler, body, sign(testSecret, testNow, body)); code != http.StatusNoContent {
			t.Fatalf("got status %d", code)
		}
	}

	want := `
# HELP knock_webhook_events_total Verified Knock webhook events, by event type.
# TYPE knock_webhook_events_total counter
knock_webhook_events_total{environment="production",type="commits.promoted"} 1
knock_webhook_events_total{environment="production",type="workflow_recipient_run.error"} 1
# HELP knock_workflow_recipient_run_events_total Knock workflow recipient run events (started, completed, error).
# TYPE knock_workflow_recipient_run_events_total counter
knock_workflow_recipient_run_events_total{environment="production",event="error",workflow="plant-alert"} 1
`
	err := testutil.GatherAndCompare(registry, strings.NewReader(want),
		"knock_webhook_events_total", "knock_workflow_recipient_run_events_total")
	if err != nil {
		t.Fatal(err)
	}
}

func TestRejections(t *testing.T) {
	handler, registry := newTestHandler(t, false)
	body := `{"type":"message.sent","data":{}}`

	tests := []struct {
		name      string
		body      string
		signature string
		status    int
		result    string
	}{
		{"unsigned", body, "", http.StatusUnauthorized, resultInvalidSignature},
		{"unknown secret", body, sign("nope", testNow, body), http.StatusUnauthorized, resultInvalidSignature},
		{"replayed", body, sign(testSecret, testNow.Add(-time.Hour), body), http.StatusUnauthorized, resultStaleSignature},
		{"not json", "nope", sign(testSecret, testNow, "nope"), http.StatusBadRequest, resultInvalidPayload},
		{"no type", `{}`, sign(testSecret, testNow, `{}`), http.StatusBadRequest, resultInvalidPayload},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := testutil.ToFloat64(handler.metrics.requests.WithLabelValues(tt.result))

			if code := post(handler, tt.body, tt.signature); code != tt.status {
				t.Fatalf("got status %d, want %d", code, tt.status)
			}

			if got := testutil.ToFloat64(handler.metrics.requests.WithLabelValues(tt.result)) - before; got != 1 {
				t.Fatalf("%s counted %v times, want 1", tt.result, got)
			}
		})
	}

	if count := testutil.CollectAndCount(registry, "knock_webhook_events_total"); count != 0 {
		t.Fatalf("rejected requests recorded %d event series", count)
	}
}

func TestRejectionLogs(t *testing.T) {
	handler, _ := newTestHandler(t, false)
	body := `{"type":"message.sent","data":{}}`

	tests := []struct {
		name      string
		signature string
		want      []string
	}{
		{"stale", sign(testSecret, testNow.Add(-time.Hour), body), []string{
			"result=stale_signature", "environment=production", "signature_age=1h0m0s", "tolerance=5m0s",
			"signature_time=2026-12-14T11:00:00Z", "server_time=2026-12-14T12:00:00Z",
		}},
		{"from the future", sign(testSecret, testNow.Add(time.Hour), body), []string{"signature_age=-1h0m0s"}},
		{"unknown secret", sign("nope", testNow, body), []string{"result=invalid_signature", "signature_age=0s"}},
		{"unsigned", "", []string{"signature_header=missing"}},
		{"malformed", "nope", []string{"signature_header=malformed"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			handler.logger = slog.New(slog.NewTextHandler(&logs, nil))

			post(handler, body, tt.signature)

			for _, want := range tt.want {
				if !strings.Contains(logs.String(), want) {
					t.Errorf("log missing %q: %s", want, logs.String())
				}
			}

			if strings.Contains(logs.String(), testSecret) {
				t.Errorf("log leaks the secret: %s", logs.String())
			}
		})
	}
}

func TestAcceptedLog(t *testing.T) {
	handler, _ := newTestHandler(t, false)
	body := `{"id":"evt_1","type":"message.sent","data":{}}`

	var logs bytes.Buffer
	handler.logger = slog.New(slog.NewTextHandler(&logs, nil))

	if code := post(handler, body, sign(testSecret, testNow.Add(-2*time.Second), body)); code != http.StatusNoContent {
		t.Fatalf("got status %d", code)
	}

	for _, want := range []string{
		"level=INFO", "result=accepted", "status=204", "environment=production",
		"type=message.sent", "event_id=evt_1", "signature_age=2s",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log missing %q: %s", want, logs.String())
		}
	}
}
