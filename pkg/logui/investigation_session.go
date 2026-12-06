package logui

import (
	"context"
	"io"

	"github.com/fernandocpaz/tailg/internal/tui"
)

// RunInvestigation opens a pinned investigation independently of a log stream.
func RunInvestigation(ctx context.Context, config Config, request InvestigationRequest, output io.Writer) error {
	return tui.RunInvestigation(ctx, tui.Config{
		Investigate:            config.Investigate,
		InvestigateDeployments: config.InvestigateDeployments,
		SaveInvestigation:      config.SaveInvestigation,
		Spans:                  config.Spans,
	}, request, output)
}
