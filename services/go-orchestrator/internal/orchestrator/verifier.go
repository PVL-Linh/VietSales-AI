package orchestrator

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/vietsales-ai/go-orchestrator/internal/repository"
)

var ValidV1Intents = map[string]struct{}{
	"greeting":                  {},
	"product_discovery":         {},
	"product_spec_inquiry":      {},
	"dimension_fit_check":       {},
	"price_inquiry":             {},
	"inventory_check":           {},
	"product_comparison":        {},
	"customization_request":     {},
	"warranty_and_policy":       {},
	"delivery_and_installation": {},
	"showroom_booking":          {},
	"lead_capture":              {},
	"human_handoff":             {},
	"out_of_scope":              {},
}

type MentionedPrice struct {
	VariantID uuid.UUID `json:"variant_id"`
	Price     int64     `json:"price"`
}

type MentionedStock struct {
	VariantID uuid.UUID `json:"variant_id"`
	Quantity  int       `json:"quantity"`
}

type Citation struct {
	DocumentID uuid.UUID `json:"document_id"`
	Title      string    `json:"title"`
	Version    int       `json:"version"`
}

type HandoffDecision struct {
	Required bool   `json:"required"`
	Reason   string `json:"reason,omitempty"`
}

type AgentResponse struct {
	Text            string           `json:"text"`
	Intent          string           `json:"intent"`
	ProductIDs      []uuid.UUID      `json:"product_ids"`
	VariantIDs      []uuid.UUID      `json:"variant_ids"`
	MentionedPrices []MentionedPrice `json:"mentioned_prices"`
	MentionedStocks []MentionedStock `json:"mentioned_stocks"`
	Citations       []Citation       `json:"citations"`
	Handoff         HandoffDecision  `json:"handoff"`
}

type VerificationMismatch struct {
	Field   string `json:"field"`
	Target  string `json:"target,omitempty"`
	Claimed string `json:"claimed,omitempty"`
	Reason  string `json:"reason"`
}

func VerifyAgentResponse(resp AgentResponse, toolCalls []repository.ToolCallRecord) []VerificationMismatch {
	mismatches := make([]VerificationMismatch, 0)

	if strings.TrimSpace(resp.Text) == "" {
		mismatches = append(mismatches, VerificationMismatch{
			Field:  "text",
			Reason: "response text must not be empty",
		})
	}
	if _, ok := ValidV1Intents[resp.Intent]; !ok {
		mismatches = append(mismatches, VerificationMismatch{
			Field:   "intent",
			Claimed: resp.Intent,
			Reason:  "intent is not one of the 14 canonical V1 intents",
		})
	}
	if resp.Handoff.Required && strings.TrimSpace(resp.Handoff.Reason) == "" {
		mismatches = append(mismatches, VerificationMismatch{
			Field:  "handoff.reason",
			Reason: "reason is required when handoff.required is true",
		})
	}

	groundedProducts := make(map[uuid.UUID]struct{})
	groundedVariants := make(map[uuid.UUID]struct{})
	groundedPrices := make(map[uuid.UUID]map[int64]struct{})
	groundedStocks := make(map[uuid.UUID]map[int]struct{})
	groundedCitations := make(map[uuid.UUID]int)

	addPrice := func(vid uuid.UUID, price int64) {
		if groundedPrices[vid] == nil {
			groundedPrices[vid] = make(map[int64]struct{})
		}
		groundedPrices[vid][price] = struct{}{}
	}
	addStock := func(vid uuid.UUID, qty int) {
		if groundedStocks[vid] == nil {
			groundedStocks[vid] = make(map[int]struct{})
		}
		groundedStocks[vid][qty] = struct{}{}
	}

	for _, tc := range toolCalls {
		if tc.Status != "ok" || len(tc.Result) == 0 {
			continue
		}
		switch tc.ToolName {
		case "search_products":
			var out repository.SearchProductsToolOutput
			if err := json.Unmarshal(tc.Result, &out); err == nil {
				for _, v := range out.Variants {
					groundedProducts[v.ProductID] = struct{}{}
					groundedVariants[v.VariantID] = struct{}{}
					addPrice(v.VariantID, v.PriceVND)
					addStock(v.VariantID, v.TotalStock)
				}
			}
		case "get_product_detail":
			var out repository.GetProductDetailToolOutput
			if err := json.Unmarshal(tc.Result, &out); err == nil {
				if out.ProductID != uuid.Nil {
					groundedProducts[out.ProductID] = struct{}{}
				}
				for _, v := range out.Variants {
					groundedVariants[v.VariantID] = struct{}{}
					addPrice(v.VariantID, v.PriceVND)
					addStock(v.VariantID, v.TotalStock)
					for _, wh := range v.Warehouses {
						addStock(v.VariantID, wh.Quantity)
					}
				}
			}
		case "get_product_price":
			var out repository.GetProductPriceToolOutput
			if err := json.Unmarshal(tc.Result, &out); err == nil {
				for _, p := range out.Prices {
					groundedProducts[p.ProductID] = struct{}{}
					groundedVariants[p.VariantID] = struct{}{}
					addPrice(p.VariantID, p.PriceVND)
				}
			}
		case "check_inventory":
			var out repository.CheckInventoryToolOutput
			if err := json.Unmarshal(tc.Result, &out); err == nil {
				for _, item := range out.Items {
					groundedVariants[item.VariantID] = struct{}{}
					addStock(item.VariantID, item.TotalQuantity)
					for _, wh := range item.Warehouses {
						addStock(item.VariantID, wh.Quantity)
					}
				}
			}
		case "search_knowledge":
			var out struct {
				Chunks []repository.KnowledgeChunkHit `json:"chunks"`
			}
			if err := json.Unmarshal(tc.Result, &out); err == nil {
				for _, chunk := range out.Chunks {
					groundedCitations[chunk.DocumentID] = chunk.Version
				}
			}
		}
	}

	for _, pid := range resp.ProductIDs {
		if _, ok := groundedProducts[pid]; !ok {
			mismatches = append(mismatches, VerificationMismatch{
				Field:   "product_ids",
				Target:  pid.String(),
				Claimed: pid.String(),
				Reason:  "product_id was not returned by any tool_call in this agent run",
			})
		}
	}

	for _, vid := range resp.VariantIDs {
		if _, ok := groundedVariants[vid]; !ok {
			mismatches = append(mismatches, VerificationMismatch{
				Field:   "variant_ids",
				Target:  vid.String(),
				Claimed: vid.String(),
				Reason:  "variant_id was not returned by any tool_call in this agent run",
			})
		}
	}

	for _, mp := range resp.MentionedPrices {
		allowed, ok := groundedPrices[mp.VariantID]
		if !ok {
			mismatches = append(mismatches, VerificationMismatch{
				Field:   "mentioned_prices",
				Target:  mp.VariantID.String(),
				Claimed: fmt.Sprintf("%d", mp.Price),
				Reason:  "no price tool output found for variant_id in this agent run",
			})
			continue
		}
		if _, exact := allowed[mp.Price]; !exact {
			mismatches = append(mismatches, VerificationMismatch{
				Field:   "mentioned_prices",
				Target:  mp.VariantID.String(),
				Claimed: fmt.Sprintf("%d", mp.Price),
				Reason:  "claimed VND price does not match exact tool output",
			})
		}
	}

	for _, ms := range resp.MentionedStocks {
		allowed, ok := groundedStocks[ms.VariantID]
		if !ok {
			mismatches = append(mismatches, VerificationMismatch{
				Field:   "mentioned_stocks",
				Target:  ms.VariantID.String(),
				Claimed: fmt.Sprintf("%d", ms.Quantity),
				Reason:  "no inventory tool output found for variant_id in this agent run",
			})
			continue
		}
		if _, exact := allowed[ms.Quantity]; !exact {
			mismatches = append(mismatches, VerificationMismatch{
				Field:   "mentioned_stocks",
				Target:  ms.VariantID.String(),
				Claimed: fmt.Sprintf("%d", ms.Quantity),
				Reason:  "claimed stock quantity does not match exact tool output",
			})
		}
	}

	for _, cit := range resp.Citations {
		expectedVersion, ok := groundedCitations[cit.DocumentID]
		if !ok {
			mismatches = append(mismatches, VerificationMismatch{
				Field:   "citations",
				Target:  cit.DocumentID.String(),
				Claimed: fmt.Sprintf("v%d", cit.Version),
				Reason:  "cited document_id was not returned by approved search_knowledge tool output",
			})
			continue
		}
		if expectedVersion != cit.Version {
			mismatches = append(mismatches, VerificationMismatch{
				Field:   "citations",
				Target:  cit.DocumentID.String(),
				Claimed: fmt.Sprintf("v%d", cit.Version),
				Reason:  fmt.Sprintf("cited version v%d does not match approved version v%d", cit.Version, expectedVersion),
			})
		}
	}

	return mismatches
}
