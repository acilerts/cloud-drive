package events

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestPublisherNilIsSafe(t *testing.T) {
	var p *Publisher
	p.Publish(SubjNodeCreated, &NodeCreated{NodeID: "n"})
}

func TestPublisherWithoutBusLogsAndDoesNotFail(t *testing.T) {
	var buf bytes.Buffer
	p := NewPublisher(slog.New(slog.NewJSONHandler(&buf, nil)))
	p.Publish(SubjNodeCreated, &NodeCreated{NodeID: "n"})
	if !strings.Contains(buf.String(), "bus unavailable") {
		t.Fatalf("očekivano upozorenje, log=%s", buf.String())
	}
}
