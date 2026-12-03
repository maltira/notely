package kafka

import (
	"encoding/json"
	"testing"
)

func TestEnvelopeEncodeDecode(t *testing.T) {
	env := NewEnvelope(TopicPublicationPublished, "req-1", PublicationPublishedPayload{
		PublicationID: "pub-1",
		AuthorID:      "user-1",
		Title:         "Hello Notely",
	})

	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	decoded, err := DecodeEnvelope[PublicationPublishedPayload](raw)
	if err != nil {
		t.Fatalf("DecodeEnvelope failed: %v", err)
	}
	if decoded.EventID == "" || decoded.EventID != env.EventID {
		t.Fatalf("unexpected event_id: %q", decoded.EventID)
	}
	if decoded.RequestID != "req-1" || decoded.Payload.PublicationID != "pub-1" {
		t.Fatalf("unexpected decoded envelope: %+v", decoded)
	}
}

func TestDecodeEnvelopeMissingEventID(t *testing.T) {
	if _, err := DecodeEnvelope[UserDeletedPayload]([]byte(`{"payload":{"user_id":"u1"}}`)); err == nil {
		t.Fatal("expected error when event_id is missing")
	}
}
