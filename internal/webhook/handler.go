// Package webhook receives Knock outbound webhooks and counts them as
// Prometheus metrics.
package webhook

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

const maxBodyBytes = 1 << 20

// Environment pairs a label value with the signing secret of the webhook
// created in that Knock environment. Knock webhooks are per environment.
type Environment struct {
	Name   string
	Secret string
}

type Config struct {
	Environments []Environment
	// Tolerance is how far a signature timestamp may be from the local clock.
	Tolerance time.Duration
	// IncludeTenant adds a tenant label. Off by default: tenants are often
	// one per customer, which is too many series.
	IncludeTenant bool
}

type Handler struct {
	config  Config
	metrics *metrics
	logger  *slog.Logger
	now     func() time.Time
}

func NewHandler(config Config, reg prometheus.Registerer, logger *slog.Logger) *Handler {
	return &Handler{
		config:  config,
		metrics: newMetrics(reg, config.IncludeTenant),
		logger:  logger,
		now:     time.Now,
	}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		h.reject(w, resultInvalidPayload, http.StatusBadRequest, err)
		return
	}

	environment, err := h.verify(r.Header.Get(SignatureHeader), body)
	if err != nil {
		result := resultInvalidSignature
		if errors.Is(err, ErrStaleSignature) {
			result = resultStaleSignature
		}

		// Knock does not retry a 401, which is right for a wrong secret.
		h.reject(w, result, http.StatusUnauthorized, err)

		return
	}

	var event Event
	if err := json.Unmarshal(body, &event); err != nil || event.Type == "" {
		h.reject(w, resultInvalidPayload, http.StatusBadRequest, err)
		return
	}

	h.record(environment, &event)
	h.metrics.requests.WithLabelValues(resultAccepted).Inc()
	w.WriteHeader(http.StatusNoContent)
}

// verify returns the name of the environment whose secret signed the body.
func (h *Handler) verify(header string, body []byte) (string, error) {
	var firstErr error

	for _, environment := range h.config.Environments {
		err := Verify(environment.Secret, header, body, h.now(), h.config.Tolerance)
		if err == nil {
			return environment.Name, nil
		}

		// A stale timestamp means this secret did match, so report that.
		if firstErr == nil || errors.Is(err, ErrStaleSignature) {
			firstErr = err
		}
	}

	if firstErr == nil {
		firstErr = ErrInvalidSignature
	}

	return "", firstErr
}

func (h *Handler) record(environment string, event *Event) {
	h.metrics.events.WithLabelValues(environment, event.Type).Inc()
	h.metrics.lastEvent.WithLabelValues(environment).Set(float64(h.now().UnixMilli()) / float64(time.Second/time.Millisecond))

	switch {
	case isMessageEvent(event.Type):
		h.recordMessage(environment, event)
	case isWorkflowRunEvent(event.Type):
		h.recordWorkflowRun(environment, event)
	}
}

func (h *Handler) recordMessage(environment string, event *Event) {
	var m message
	if err := json.Unmarshal(event.Data, &m); err != nil {
		h.logger.Warn("message event with unreadable data", "type", event.Type, "error", err)
		return
	}

	labels := []string{
		environment,
		strings.TrimPrefix(event.Type, messagePrefix),
		m.Source.Type,
		m.workflowKey(),
		m.channelName(),
		m.Channel.Type,
		m.Channel.Provider,
		undeliveredReason(event),
	}
	if h.metrics.includeTenant {
		labels = append(labels, m.Tenant)
	}

	h.metrics.messages.WithLabelValues(labels...).Inc()
}

func (h *Handler) recordWorkflowRun(environment string, event *Event) {
	var run workflowRun
	if err := json.Unmarshal(event.Data, &run); err != nil {
		h.logger.Warn("workflow run event with unreadable data", "type", event.Type, "error", err)
		return
	}

	labels := []string{environment, strings.TrimPrefix(event.Type, workflowRunPrefix), run.Workflow}
	if h.metrics.includeTenant {
		labels = append(labels, run.Tenant)
	}

	h.metrics.workflowRuns.WithLabelValues(labels...).Inc()
}

func (h *Handler) reject(w http.ResponseWriter, result string, status int, err error) {
	h.metrics.requests.WithLabelValues(result).Inc()
	h.logger.Warn("rejected webhook request", "result", result, "error", err)
	http.Error(w, http.StatusText(status), status)
}
