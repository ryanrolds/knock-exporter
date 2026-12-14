package webhook

import "github.com/prometheus/client_golang/prometheus"

const (
	resultAccepted         = "accepted"
	resultInvalidSignature = "invalid_signature"
	resultStaleSignature   = "stale_signature"
	resultInvalidPayload   = "invalid_payload"
)

type metrics struct {
	requests     *prometheus.CounterVec
	events       *prometheus.CounterVec
	messages     *prometheus.CounterVec
	workflowRuns *prometheus.CounterVec
	lastEvent    *prometheus.GaugeVec

	includeTenant bool
}

func newMetrics(reg prometheus.Registerer, includeTenant bool) *metrics {
	messageLabels := []string{
		"environment", "event", "source_type", "workflow", "channel", "channel_type", "provider", "failure_reason",
	}
	workflowRunLabels := []string{"environment", "event", "workflow"}

	if includeTenant {
		messageLabels = append(messageLabels, "tenant")
		workflowRunLabels = append(workflowRunLabels, "tenant")
	}

	m := &metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "knock_webhook_requests_total",
			Help: "Webhook requests received, by outcome.",
		}, []string{"result"}),
		events: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "knock_webhook_events_total",
			Help: "Verified Knock webhook events, by event type.",
		}, []string{"environment", "type"}),
		messages: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "knock_message_events_total",
			Help: "Knock message events (sent, delivered, undelivered, bounced, read, ...).",
		}, messageLabels),
		workflowRuns: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "knock_workflow_recipient_run_events_total",
			Help: "Knock workflow recipient run events (started, completed, error).",
		}, workflowRunLabels),
		lastEvent: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "knock_webhook_last_event_timestamp_seconds",
			Help: "Unix time the last verified webhook event was received.",
		}, []string{"environment"}),
		includeTenant: includeTenant,
	}

	reg.MustRegister(m.requests, m.events, m.messages, m.workflowRuns, m.lastEvent)

	// So a rate() over these exists before the first failure.
	for _, result := range []string{resultAccepted, resultInvalidSignature, resultStaleSignature, resultInvalidPayload} {
		m.requests.WithLabelValues(result)
	}

	return m
}
