package routing

import (
	"encoding/json"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
)

var mioTurnOutcomeHandoffRoutes = []routing.Route{
	routing.RoutePLAN, routing.RouteANALYZE, routing.RouteOPS, routing.RouteRESEARCH,
	routing.RouteCODE, routing.RouteCODE1, routing.RouteCODE2, routing.RouteCODE3,
}

var mioTurnOutcomeRetrievalSources = []any{
	agent.MioRetrievalSourceConversationMemory, agent.MioRetrievalSourceUserMemory,
	agent.MioRetrievalSourceKnowledgeMemory, agent.MioRetrievalSourceCatalog,
	agent.MioRetrievalSourceGlossary, agent.MioRetrievalSourceWebSearch, agent.MioRetrievalSourceResearch,
}

// The schema's property order guides generation: the stream can validate the
// version and route before any answer text arrives.
type mioTurnOutcomeStreamSchemaProperties struct {
	SchemaVersion any `json:"schema_version"`
	Route         any `json:"route"`
	Outcome       any `json:"outcome"`
	Boundary      any `json:"thread_boundary"`
}

func mioTurnOutcomeStreamSchema(allowHandoff bool) (json.RawMessage, error) {
	properties := func(routeSchema, outcomeSchema any) map[string]any {
		return mioOutcomeSchemaObject(mioTurnOutcomeStreamSchemaProperties{
			SchemaVersion: map[string]any{"const": 3},
			Route:         routeSchema,
			Outcome:       outcomeSchema,
			Boundary: map[string]any{"enum": []conversation.ThreadBoundaryProposal{
				conversation.ThreadBoundaryKeep, conversation.ThreadBoundaryNew, conversation.ThreadBoundaryUnknown,
			}},
		}, "schema_version", "route", "outcome", "thread_boundary")
	}
	chatRoute := map[string]any{"const": routing.RouteCHAT}
	branches := []map[string]any{
		properties(chatRoute, mioOutcomeSchemaObject(map[string]any{
			"kind": map[string]any{"const": agent.MioTurnOutcomeAnswer},
			"text": map[string]any{"type": "string", "minLength": 1},
		}, "kind", "text")),
		properties(chatRoute, mioOutcomeSchemaObject(map[string]any{
			"kind":     map[string]any{"const": agent.MioTurnOutcomeRetrieve},
			"requests": mioRetrievalRequestsSchema(),
		}, "kind", "requests")),
	}
	if allowHandoff {
		routeSchema := map[string]any{"enum": mioTurnOutcomeHandoffRoutes}
		branches = append(branches, properties(routeSchema, mioOutcomeSchemaObject(map[string]any{
			"kind": map[string]any{"const": agent.MioTurnOutcomeHandoff},
		}, "kind")))
	}
	return json.Marshal(map[string]any{"oneOf": branches})
}

func mioRetrievalRequestsSchema() map[string]any {
	requests := func(source any, maxItems int) map[string]any {
		return map[string]any{"type": "array", "minItems": 1, "maxItems": maxItems, "items": mioOutcomeSchemaObject(map[string]any{
			"source_kind":        source,
			"query":              map[string]any{"type": "string", "minLength": 1, "maxLength": maxMioRetrievalQueryRunes},
			"information_needed": map[string]any{"type": "string", "minLength": 1, "maxLength": maxMioRetrievalNeedRunes},
			"references":         map[string]any{"type": "array", "maxItems": maxMioRetrievalReferences, "items": map[string]any{"type": "string", "minLength": 1}},
		}, "source_kind", "query", "references", "information_needed")}
	}
	nonResearchSources := make([]any, 0, len(mioTurnOutcomeRetrievalSources)-1)
	for _, source := range mioTurnOutcomeRetrievalSources {
		if source != agent.MioRetrievalSourceResearch {
			nonResearchSources = append(nonResearchSources, source)
		}
	}
	return map[string]any{"oneOf": []map[string]any{
		requests(map[string]any{"const": agent.MioRetrievalSourceResearch}, 1),
		requests(map[string]any{"enum": nonResearchSources}, maxMioRetrievalRequests),
	}}
}

func mioOutcomeSchemaObject(properties any, required ...string) map[string]any {
	return map[string]any{
		"type": "object", "properties": properties, "required": required, "additionalProperties": false,
	}
}
