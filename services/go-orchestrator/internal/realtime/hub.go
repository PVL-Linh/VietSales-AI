package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type Hub struct {
	valkey *redis.Client

	mu       sync.Mutex
	channels map[string]*channelRoom
}

type channelRoom struct {
	clients map[chan []byte]struct{}
	cancel  context.CancelFunc
}

func NewHub(valkey *redis.Client) *Hub {
	return &Hub{
		valkey:   valkey,
		channels: make(map[string]*channelRoom),
	}
}

func (h *Hub) Subscribe(tenantID, conversationID uuid.UUID) (<-chan []byte, func()) {
	key := redisChannel(tenantID, conversationID)
	clientCh := make(chan []byte, 64)

	h.mu.Lock()
	room, exists := h.channels[key]
	if !exists {
		subCtx, cancel := context.WithCancel(context.Background())
		room = &channelRoom{
			clients: make(map[chan []byte]struct{}),
			cancel:  cancel,
		}
		h.channels[key] = room
		room.clients[clientCh] = struct{}{}
		h.mu.Unlock()

		if h.valkey != nil {
			pubsub := h.valkey.Subscribe(subCtx, key)
			_, _ = pubsub.Receive(subCtx)
			go h.listenValkey(subCtx, key, pubsub)
		}
	} else {
		room.clients[clientCh] = struct{}{}
		h.mu.Unlock()
	}

	unsubscribe := func() {
		h.mu.Lock()
		if r, ok := h.channels[key]; ok {
			if _, present := r.clients[clientCh]; present {
				delete(r.clients, clientCh)
				close(clientCh)
			}
			if len(r.clients) == 0 {
				r.cancel()
				delete(h.channels, key)
			}
		}
		h.mu.Unlock()
	}

	return clientCh, unsubscribe
}

func (h *Hub) Publish(ctx context.Context, tenantID, conversationID uuid.UUID, event any) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal realtime event: %w", err)
	}
	key := redisChannel(tenantID, conversationID)
	if h.valkey != nil {
		if err := h.valkey.Publish(ctx, key, payload).Err(); err != nil {
			return fmt.Errorf("publish realtime event: %w", err)
		}
		return nil
	}
	h.deliverLocal(key, payload)
	return nil
}

func (h *Hub) listenValkey(ctx context.Context, key string, pubsub *redis.PubSub) {
	defer func() {
		_ = pubsub.Close()
	}()
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			h.deliverLocal(key, []byte(msg.Payload))
		}
	}
}

func (h *Hub) deliverLocal(key string, payload []byte) {
	h.mu.Lock()
	room, ok := h.channels[key]
	if !ok {
		h.mu.Unlock()
		return
	}
	for ch := range room.clients {
		select {
		case ch <- payload:
		default:
		}
	}
	h.mu.Unlock()
}

func redisChannel(tenantID, conversationID uuid.UUID) string {
	return "vietsales:ws:" + tenantID.String() + ":" + conversationID.String()
}
