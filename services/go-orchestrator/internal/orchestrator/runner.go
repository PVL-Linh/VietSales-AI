package orchestrator

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/vietsales-ai/go-orchestrator/internal/auth"
	"github.com/vietsales-ai/go-orchestrator/internal/realtime"
	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

const (
	defaultRunTokenTTL    = 60 * time.Second
	defaultAgentModel     = "vietsales-agent-v1"
	defaultPromptVer      = "v1.0"
	safeFallbackMessageVI = "Để đảm bảo thông tin giá và tồn kho chính xác nhất, em đang kết nối anh/chị với chuyên viên tư vấn trực tiếp của showroom để hỗ trợ ngay ạ."
	safeFallbackMessageEN = "To ensure exact pricing and inventory accuracy, I am connecting you directly with a showroom specialist who will assist you right away."
)

func selectSafeFallbackMessage(userMessage string) string {
	for _, r := range userMessage {
		if (r >= 0x00C0 && r <= 0x024F) || (r >= 0x1E00 && r <= 0x1EFF) {
			return safeFallbackMessageVI
		}
	}
	return safeFallbackMessageEN
}

type AIRunRequest struct {
	TenantID       uuid.UUID
	ConversationID uuid.UUID
	MessageID      uuid.UUID
	Content        string
}

type AIOrchestrator interface {
	HandleCustomerMessage(ctx context.Context, req AIRunRequest) error
	CancelConversation(conversationID uuid.UUID) bool
}

type RunHandler func(ctx context.Context, req AIRunRequest) error

type StubOrchestrator struct {
	valkey  *redis.Client
	handler RunHandler

	mu         sync.Mutex
	activeRuns map[uuid.UUID]context.CancelFunc
}

func NewStubOrchestrator(valkey *redis.Client, handler RunHandler) *StubOrchestrator {
	return &StubOrchestrator{
		valkey:     valkey,
		handler:    handler,
		activeRuns: make(map[uuid.UUID]context.CancelFunc),
	}
}

func (s *StubOrchestrator) HandleCustomerMessage(ctx context.Context, req AIRunRequest) error {
	runCtx, cancel := context.WithCancel(ctx)

	s.mu.Lock()
	if prev, exists := s.activeRuns[req.ConversationID]; exists {
		prev()
	}
	s.activeRuns[req.ConversationID] = cancel
	s.mu.Unlock()

	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.activeRuns, req.ConversationID)
		s.mu.Unlock()
	}()

	if s.valkey != nil {
		sub := s.valkey.Subscribe(runCtx, cancelChannel(req.ConversationID))
		defer func() {
			_ = sub.Close()
		}()
		go func() {
			ch := sub.Channel()
			select {
			case <-runCtx.Done():
			case _, ok := <-ch:
				if ok {
					cancel()
				}
			}
		}()
	}

	if s.handler != nil {
		return s.handler(runCtx, req)
	}
	return nil
}

func (s *StubOrchestrator) CancelConversation(conversationID uuid.UUID) bool {
	s.mu.Lock()
	cancel, exists := s.activeRuns[conversationID]
	if exists {
		delete(s.activeRuns, conversationID)
	}
	s.mu.Unlock()

	if exists {
		cancel()
	}
	if s.valkey != nil {
		_ = s.valkey.Publish(context.Background(), cancelChannel(conversationID), "cancel").Err()
	}
	return exists
}

type ConversationTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type AgentClientRequest struct {
	AgentRunID          uuid.UUID
	RunToken            string
	ConversationID      uuid.UUID
	ConversationHistory []ConversationTurn
	MessageContent      string
	RetryAttempt        int
	Mismatches          []VerificationMismatch
}

type AgentClientResult struct {
	Response     AgentResponse
	Model        string
	InputTokens  int
	OutputTokens int
}

type AgentClient interface {
	RunAgent(ctx context.Context, req AgentClientRequest) (*AgentClientResult, error)
}

type AgentOrchestrator struct {
	toolRepo    *repository.ToolGatewayRepository
	convRepo    *repository.ConversationRepository
	tokens      *auth.TokenManager
	valkey      *redis.Client
	hub         *realtime.Hub
	agentClient AgentClient

	mu         sync.Mutex
	activeRuns map[uuid.UUID]context.CancelFunc
}

func NewAgentOrchestrator(
	toolRepo *repository.ToolGatewayRepository,
	convRepo *repository.ConversationRepository,
	tokens *auth.TokenManager,
	valkey *redis.Client,
	hub *realtime.Hub,
	agentClient AgentClient,
) *AgentOrchestrator {
	return &AgentOrchestrator{
		toolRepo:    toolRepo,
		convRepo:    convRepo,
		tokens:      tokens,
		valkey:      valkey,
		hub:         hub,
		agentClient: agentClient,
		activeRuns:  make(map[uuid.UUID]context.CancelFunc),
	}
}

func (o *AgentOrchestrator) HandleCustomerMessage(ctx context.Context, req AIRunRequest) error {
	if o.agentClient == nil {
		return nil
	}

	start := time.Now()
	runCtx, cancel := context.WithCancel(ctx)

	o.mu.Lock()
	if prev, exists := o.activeRuns[req.ConversationID]; exists {
		prev()
	}
	o.activeRuns[req.ConversationID] = cancel
	o.mu.Unlock()

	defer func() {
		cancel()
		o.mu.Lock()
		delete(o.activeRuns, req.ConversationID)
		o.mu.Unlock()
	}()

	if o.valkey != nil {
		sub := o.valkey.Subscribe(runCtx, cancelChannel(req.ConversationID))
		_, _ = sub.Receive(runCtx)
		defer func() {
			_ = sub.Close()
		}()
		go func() {
			ch := sub.Channel()
			select {
			case <-runCtx.Done():
			case _, ok := <-ch:
				if ok {
					cancel()
				}
			}
		}()
	}

	conv, err := o.convRepo.GetConversation(runCtx, req.TenantID, req.ConversationID)
	if err != nil || conv.Status != "ai_active" {
		return err
	}

	agentRun, err := o.toolRepo.CreateAgentRun(runCtx, req.TenantID, req.ConversationID, defaultAgentModel, defaultPromptVer)
	if err != nil {
		return err
	}

	runToken, err := o.tokens.GenerateRunToken(agentRun.ID, req.TenantID, req.ConversationID, conv.CustomerID, defaultRunTokenTTL)
	if err != nil {
		_ = o.toolRepo.UpdateAgentRunStatus(context.Background(), req.TenantID, agentRun.ID, "failed", 0, 0, int(time.Since(start).Milliseconds()))
		return err
	}

	history := make([]ConversationTurn, 0)
	if msgs, _, hErr := o.convRepo.ListMessages(runCtx, req.TenantID, req.ConversationID, 1, 10); hErr == nil {
		for _, m := range msgs {
			if m.ID == req.MessageID {
				continue
			}
			role := "user"
			if m.SenderType == "ai" || m.SenderType == "agent" {
				role = "assistant"
			}
			history = append(history, ConversationTurn{Role: role, Content: m.Content})
		}
	}

	var lastResult *AgentClientResult
	var lastMismatches []VerificationMismatch
	var runErr error
	totalInTokens := 0
	totalOutTokens := 0
	retried := false

	for attempt := 0; attempt < 2; attempt++ {
		if runCtx.Err() != nil {
			_ = o.toolRepo.UpdateAgentRunStatus(context.Background(), req.TenantID, agentRun.ID, "cancelled", totalInTokens, totalOutTokens, int(time.Since(start).Milliseconds()))
			return runCtx.Err()
		}

		res, err := o.agentClient.RunAgent(runCtx, AgentClientRequest{
			AgentRunID:          agentRun.ID,
			RunToken:            runToken,
			ConversationID:      req.ConversationID,
			ConversationHistory: history,
			MessageContent:      req.Content,
			RetryAttempt:        attempt,
			Mismatches:          lastMismatches,
		})
		if runCtx.Err() != nil {
			_ = o.toolRepo.UpdateAgentRunStatus(context.Background(), req.TenantID, agentRun.ID, "cancelled", totalInTokens, totalOutTokens, int(time.Since(start).Milliseconds()))
			return runCtx.Err()
		}
		if err != nil {
			runErr = err
			break
		}

		totalInTokens += res.InputTokens
		totalOutTokens += res.OutputTokens
		lastResult = res

		toolCalls, tcErr := o.toolRepo.ListToolCallsByRun(runCtx, req.TenantID, agentRun.ID)
		if tcErr != nil {
			runErr = tcErr
			break
		}

		lastMismatches = VerifyAgentResponse(res.Response, toolCalls)
		if len(lastMismatches) == 0 {
			break
		}

		if attempt == 0 {
			retried = true
			_ = o.toolRepo.UpdateAgentRunStatus(runCtx, req.TenantID, agentRun.ID, "retried", totalInTokens, totalOutTokens, int(time.Since(start).Milliseconds()))
		}
	}

	latencyMS := int(time.Since(start).Milliseconds())

	if runCtx.Err() != nil {
		_ = o.toolRepo.UpdateAgentRunStatus(context.Background(), req.TenantID, agentRun.ID, "cancelled", totalInTokens, totalOutTokens, latencyMS)
		return runCtx.Err()
	}

	if runErr == nil && lastResult != nil && len(lastMismatches) == 0 {
		finalStatus := "completed"
		if retried {
			finalStatus = "retried"
		}
		meta := map[string]any{
			"agent_run_id": agentRun.ID.String(),
			"intent":       lastResult.Response.Intent,
			"product_ids":  lastResult.Response.ProductIDs,
			"variant_ids":  lastResult.Response.VariantIDs,
			"citations":    lastResult.Response.Citations,
		}
		msg, saved, err := o.toolRepo.SaveAIMessageIfActive(
			runCtx, req.TenantID, req.ConversationID, agentRun.ID,
			lastResult.Response.Text, meta, finalStatus, totalInTokens, totalOutTokens, latencyMS,
		)
		if err != nil || !saved {
			return err
		}

		if o.hub != nil {
			_ = o.hub.Publish(runCtx, req.TenantID, req.ConversationID, map[string]any{
				"type":          "message.completed",
				"message_id":    msg.ID,
				"sender_type":   "ai",
				"content":       msg.Content,
				"product_cards": []any{},
				"citations":     lastResult.Response.Citations,
				"created_at":    msg.CreatedAt.UTC().Format(time.RFC3339),
			})
		}

		if lastResult.Response.Handoff.Required {
			handoffRes, hErr := o.toolRepo.RequestHandoffFromTool(
				runCtx, req.TenantID, req.ConversationID, "",
				"ai", lastResult.Response.Handoff.Reason, lastResult.Response.Text,
			)
			if hErr == nil && o.hub != nil {
				_ = o.hub.Publish(runCtx, req.TenantID, req.ConversationID, map[string]any{
					"type":            "handoff.triggered",
					"conversation_id": req.ConversationID,
					"from_status":     handoffRes.FromStatus,
					"to_status":       handoffRes.ConversationStatus,
					"version":         handoffRes.NewVersion,
					"reason":          lastResult.Response.Handoff.Reason,
					"triggered_at":    time.Now().UTC().Format(time.RFC3339),
				})
			}
		}
		return nil
	}

	fallbackMeta := map[string]any{
		"agent_run_id": agentRun.ID.String(),
		"fallback":     true,
		"mismatches":   lastMismatches,
	}
	msg, saved, err := o.toolRepo.SaveAIMessageIfActive(
		context.Background(), req.TenantID, req.ConversationID, agentRun.ID,
		selectSafeFallbackMessage(req.Content), fallbackMeta, "fallback", totalInTokens, totalOutTokens, latencyMS,
	)
	if err != nil || !saved {
		return err
	}

	handoffRes, hErr := o.toolRepo.RequestHandoffFromTool(
		context.Background(), req.TenantID, req.ConversationID, "",
		"system", "verification_fallback", "Deterministic verification failed after retry",
	)
	if o.hub != nil {
		_ = o.hub.Publish(context.Background(), req.TenantID, req.ConversationID, map[string]any{
			"type":                "fallback.notice",
			"message_id":          msg.ID,
			"content":             msg.Content,
			"conversation_status": "waiting_human",
			"reason":              "verification_fallback",
			"created_at":          msg.CreatedAt.UTC().Format(time.RFC3339),
		})
		if hErr == nil {
			_ = o.hub.Publish(context.Background(), req.TenantID, req.ConversationID, map[string]any{
				"type":            "handoff.triggered",
				"conversation_id": req.ConversationID,
				"from_status":     handoffRes.FromStatus,
				"to_status":       handoffRes.ConversationStatus,
				"version":         handoffRes.NewVersion,
				"reason":          "verification_fallback",
				"triggered_at":    time.Now().UTC().Format(time.RFC3339),
			})
		}
	}
	return nil
}

func (o *AgentOrchestrator) CancelConversation(conversationID uuid.UUID) bool {
	o.mu.Lock()
	cancel, exists := o.activeRuns[conversationID]
	if exists {
		delete(o.activeRuns, conversationID)
	}
	o.mu.Unlock()

	if exists {
		cancel()
	}
	if o.valkey != nil {
		_ = o.valkey.Publish(context.Background(), cancelChannel(conversationID), "cancel").Err()
	}
	return exists
}

func cancelChannel(conversationID uuid.UUID) string {
	return "vietsales:ai:cancel:" + conversationID.String()
}
