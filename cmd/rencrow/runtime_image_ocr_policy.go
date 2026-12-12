package main

import (
	"context"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
)

// imageOCRPolicyDispatcher routes only the CORE-owned image.ocr call through
// PolicyRunner when global Worker security is disabled. Tool discovery and all
// other Worker calls retain their existing runner path.
type imageOCRPolicyDispatcher struct {
	worker tool.RunnerV2
	policy tool.RunnerV2
}

func newImageOCRPolicyDispatcher(worker, policy tool.RunnerV2) *imageOCRPolicyDispatcher {
	return &imageOCRPolicyDispatcher{worker: worker, policy: policy}
}

func (r *imageOCRPolicyDispatcher) ExecuteV2(ctx context.Context, toolName string, args map[string]any) (*tool.ToolResponse, error) {
	if toolName == tool.ImageOCRToolID {
		return r.policy.ExecuteV2(ctx, toolName, args)
	}
	return r.worker.ExecuteV2(ctx, toolName, args)
}

func (r *imageOCRPolicyDispatcher) ListTools(ctx context.Context) ([]tool.ToolMetadata, error) {
	return r.worker.ListTools(ctx)
}
