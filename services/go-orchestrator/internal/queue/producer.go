package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	KBStreamName    = "vietsales:kb:events"
	KBStreamMaxLen  = 10000
	EventKBIngest   = "kb.ingest"
	EventKBUpsert   = "kb.pinecone_upsert"
	EventKBDelete   = "kb.pinecone_delete"
)

type KBEvent struct {
	EventType    string    `json:"event_type"`
	TenantID     uuid.UUID `json:"tenant_id"`
	DocumentID   uuid.UUID `json:"document_id"`
	Title        string    `json:"title,omitempty"`
	Version      int       `json:"version"`
	FileKey      string    `json:"file_key,omitempty"`
	FileSHA256   string    `json:"file_sha256,omitempty"`
	Category     string    `json:"category,omitempty"`
	VectorPrefix string    `json:"vector_prefix,omitempty"`
	Timestamp    string    `json:"timestamp"`
}

type StreamProducer struct {
	valkey *redis.Client
}

func NewStreamProducer(valkey *redis.Client) *StreamProducer {
	return &StreamProducer{valkey: valkey}
}

func (p *StreamProducer) PublishKBEvent(ctx context.Context, evt KBEvent) (string, error) {
	if p.valkey == nil {
		return "", fmt.Errorf("valkey client is nil")
	}
	if evt.Timestamp == "" {
		evt.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	payload, err := json.Marshal(evt)
	if err != nil {
		return "", fmt.Errorf("marshal kb event: %w", err)
	}
	id, err := p.valkey.XAdd(ctx, &redis.XAddArgs{
		Stream: KBStreamName,
		MaxLen: KBStreamMaxLen,
		Approx: true,
		Values: map[string]any{
			"event_type":  evt.EventType,
			"tenant_id":   evt.TenantID.String(),
			"document_id": evt.DocumentID.String(),
			"payload":     string(payload),
		},
	}).Result()
	if err != nil {
		return "", fmt.Errorf("xadd kb event: %w", err)
	}
	return id, nil
}
