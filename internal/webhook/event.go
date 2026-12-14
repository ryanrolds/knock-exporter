package webhook

import (
	"encoding/json"
	"strings"
)

const (
	messagePrefix     = "message."
	workflowRunPrefix = "workflow_recipient_run."
)

// Event is the envelope Knock posts for every outbound webhook.
type Event struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Data      json.RawMessage `json:"data"`
	EventData json.RawMessage `json:"event_data"`
}

// message is the subset of Knock's Message object that becomes labels.
type message struct {
	ChannelID string  `json:"channel_id"`
	Channel   channel `json:"channel"`
	Source    source  `json:"source"`
	// Deprecated by Knock in favour of source.key, still sent.
	Workflow string `json:"workflow"`
	Tenant   string `json:"tenant"`
}

type channel struct {
	Key      string `json:"key"`
	Type     string `json:"type"`
	Provider string `json:"provider"`
}

type source struct {
	Key  string `json:"key"`
	Type string `json:"type"`
}

type failure struct {
	Reason string `json:"failure_reason"`
}

type workflowRun struct {
	Workflow string `json:"workflow"`
	Tenant   string `json:"tenant"`
}

func (m *message) workflowKey() string {
	if m.Source.Key != "" {
		return m.Source.Key
	}

	return m.Workflow
}

// channelName prefers the channel's key, which is stable and readable, over
// its ID.
func (m *message) channelName() string {
	if m.Channel.Key != "" {
		return m.Channel.Key
	}

	return m.ChannelID
}

// undeliveredReason returns the failure reason of a message.undelivered event.
// Other events are left out: Knock documents a fixed set of reasons only for
// undelivered, and a provider's free text would make an unbounded label.
func undeliveredReason(event *Event) string {
	if event.Type != messagePrefix+"undelivered" || len(event.EventData) == 0 {
		return ""
	}

	var f failure
	if err := json.Unmarshal(event.EventData, &f); err != nil {
		return ""
	}

	return f.Reason
}

func isMessageEvent(eventType string) bool {
	return strings.HasPrefix(eventType, messagePrefix)
}

func isWorkflowRunEvent(eventType string) bool {
	return strings.HasPrefix(eventType, workflowRunPrefix)
}
