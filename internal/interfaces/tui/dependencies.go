// Package tui provides the terminal user interface for the application.
package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	adkmodel "google.golang.org/adk/model"
	adksession "google.golang.org/adk/session"
	"google.golang.org/adk/tool"

	"github.com/lmtani/pumbaa/internal/application/ports"
	workflowapp "github.com/lmtani/pumbaa/internal/application/workflow"
)

// Dependencies holds all shared dependencies for TUI screens.
// This centralizes dependency injection and eliminates duplication across handlers.
type Dependencies struct {
	// Core infrastructure
	Repository   ports.WorkflowRepository
	FileProvider ports.FileProvider

	// App info
	CurrentVersion string
	// HostLabel names the Cromwell server in use — its alias when it has one.
	HostLabel string

	// Use cases
	MonitoringUC *workflowapp.MonitoringUseCase
	BatchLogsUC  *workflowapp.GetBatchLogsUseCase
	CompareUC    *workflowapp.CompareUseCase
	// HistoryUC serves the local run history (optional - nil disables the
	// markers and the note editor).
	HistoryUC *workflowapp.RunHistoryUseCase
	// LineageUC follows cache hits to the run that produced them (optional -
	// nil limits the debug screen to the immediate cache source).
	LineageUC *workflowapp.CacheLineageUseCase
	// Pricer prices VMs at the cloud's list prices (optional - nil leaves
	// the cost breakdown with Cromwell's figures alone).
	Pricer ports.VMPricer

	// UpdateChecker checks for newer releases (optional - nil disables it)
	UpdateChecker ports.UpdateChecker

	// Chat dependencies (optional - nil if LLM not configured)
	ChatDeps *ChatDependencies

	// Program is the running Bubble Tea program. Handlers set it right after
	// tea.NewProgram (Dependencies is shared by pointer), so screens created
	// later can push messages from goroutines (streaming, tool records).
	Program *tea.Program
}

// ChatDependencies holds optional dependencies for chat functionality.
type ChatDependencies struct {
	LLM        adkmodel.LLM
	Tools      []tool.Tool
	SessionSvc adksession.Service
}

// HasChat returns true if chat dependencies are configured.
func (d *Dependencies) HasChat() bool {
	return d.ChatDeps != nil && d.ChatDeps.LLM != nil
}
