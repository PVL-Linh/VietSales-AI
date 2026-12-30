package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type HTTPAgentClient struct {
	pythonBaseURL      string
	toolGatewayBaseURL string
	serviceSecret      string
	client             *http.Client
}

func NewHTTPAgentClient(pythonBaseURL, toolGatewayBaseURL, serviceSecret string) *HTTPAgentClient {
	return &HTTPAgentClient{
		pythonBaseURL:      strings.TrimRight(strings.TrimSpace(pythonBaseURL), "/"),
		toolGatewayBaseURL: strings.TrimRight(strings.TrimSpace(toolGatewayBaseURL), "/"),
		serviceSecret:      strings.TrimSpace(serviceSecret),
		client: &http.Client{
			Timeout: 45 * time.Second,
		},
	}
}

type pythonAgentRunRequest struct {
	RunToken            string                 `json:"run_token"`
	ToolGatewayBaseURL  string                 `json:"tool_gateway_base_url"`
	ConversationHistory []ConversationTurn     `json:"conversation_history"`
	UserMessage         string                 `json:"user_message"`
	RetryFeedback       []VerificationMismatch `json:"retry_feedback,omitempty"`
}

type pythonAgentRunResponse struct {
	Response     AgentResponse `json:"response"`
	Model        string        `json:"model"`
	InputTokens  int           `json:"input_tokens"`
	OutputTokens int           `json:"output_tokens"`
}

func (c *HTTPAgentClient) RunAgent(ctx context.Context, req AgentClientRequest) (*AgentClientResult, error) {
	history := req.ConversationHistory
	if history == nil {
		history = []ConversationTurn{}
	}

	payload, err := json.Marshal(pythonAgentRunRequest{
		RunToken:            req.RunToken,
		ToolGatewayBaseURL:  c.toolGatewayBaseURL,
		ConversationHistory: history,
		UserMessage:         req.MessageContent,
		RetryFeedback:       req.Mismatches,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal python agent request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.pythonBaseURL+"/internal/v1/agent/run", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("create python agent request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.serviceSecret != "" {
		httpReq.Header.Set("X-Internal-Service-Token", c.serviceSecret)
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("call python agent service: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("python agent service returned status %d", resp.StatusCode)
	}

	var decoded pythonAgentRunResponse
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("decode python agent response: %w", err)
	}

	return &AgentClientResult{
		Response:     decoded.Response,
		Model:        decoded.Model,
		InputTokens:  decoded.InputTokens,
		OutputTokens: decoded.OutputTokens,
	}, nil
}

var _ AgentClient = (*HTTPAgentClient)(nil)
