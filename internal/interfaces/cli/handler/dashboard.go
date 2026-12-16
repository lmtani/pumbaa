package handler

import (
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/urfave/cli/v2"

	"github.com/lmtani/pumbaa/internal/application/ports"
	workflowapp "github.com/lmtani/pumbaa/internal/application/workflow"
	"github.com/lmtani/pumbaa/internal/config"
	"github.com/lmtani/pumbaa/internal/interfaces/tui"
)

// DashboardHandler handles the dashboard TUI command.
type DashboardHandler struct {
	repository    ports.WorkflowRepository
	telemetry     ports.Telemetry
	monitoringUC  *workflowapp.MonitoringUseCase
	fileProvider  ports.FileProvider
	batchLogsUC   *workflowapp.GetBatchLogsUseCase
	compareUC     *workflowapp.CompareUseCase
	historyUC     *workflowapp.RunHistoryUseCase
	lineageUC     *workflowapp.CacheLineageUseCase
	pricer        ports.VMPricer
	updateChecker ports.UpdateChecker
	host          func() config.HostRef
	version       string
	chatDeps      ChatDepsProvider
}

// NewDashboardHandler creates a new dashboard handler.
func NewDashboardHandler(
	client ports.WorkflowRepository,
	ts ports.Telemetry,
	muc *workflowapp.MonitoringUseCase,
	fp ports.FileProvider,
	bluc *workflowapp.GetBatchLogsUseCase,
	cuc *workflowapp.CompareUseCase,
	huc *workflowapp.RunHistoryUseCase,
	luc *workflowapp.CacheLineageUseCase,
	pricer ports.VMPricer,
	updateChecker ports.UpdateChecker,
	host func() config.HostRef,
	version string,
	chatDeps ChatDepsProvider,
) *DashboardHandler {
	return &DashboardHandler{
		repository:    client,
		telemetry:     ts,
		monitoringUC:  muc,
		fileProvider:  fp,
		batchLogsUC:   bluc,
		compareUC:     cuc,
		historyUC:     huc,
		lineageUC:     luc,
		pricer:        pricer,
		updateChecker: updateChecker,
		host:          host,
		chatDeps:      chatDeps,
		version:       version,
	}
}

// Command returns the CLI command for dashboard.
func (h *DashboardHandler) Command() *cli.Command {
	return &cli.Command{
		Name:    "dashboard",
		Aliases: []string{"dash"},
		Usage:   "Interactive TUI dashboard for Cromwell workflows",
		Description: `Opens an interactive terminal UI to view and manage workflows.

Browse workflows, filter by status or name, and navigate to debug view.

KEY BINDINGS:
  ↑/↓           Navigate through workflows
  Enter         Open workflow in debug view
  a             Abort running workflow
  s             Cycle status filter (All/Running/Failed/Succeeded)
  /             Filter by workflow name
  Ctrl+X        Clear all filters
  n             Write a local note about the run
  r             Refresh workflow list
  q             Quit`,
		Flags: []cli.Flag{
			&cli.StringSliceFlag{
				Name:    "status",
				Aliases: []string{"s"},
				Usage:   "Filter by status (Running, Succeeded, Failed)",
			},
			&cli.StringFlag{
				Name:    "name",
				Aliases: []string{"n"},
				Usage:   "Filter by workflow name",
			},
		},
		Action: h.handle,
	}
}

func (h *DashboardHandler) handle(c *cli.Context) error {
	h.telemetry.AddBreadcrumb("navigation", "entering dashboard")

	// Create shared dependencies
	deps := h.createDependencies()

	// Create the unified app model starting at dashboard
	model := tui.NewAppModel(deps, tui.ScreenDashboard)

	// Create and run the program
	p := tea.NewProgram(model, tea.WithAltScreen())
	deps.Program = p // Lets screens push messages from goroutines (streaming)
	_, err := p.Run()
	if err != nil {
		h.telemetry.CaptureError("dashboard.tui", err)
		return fmt.Errorf("error running dashboard: %w", err)
	}

	h.telemetry.AddBreadcrumb("navigation", "exiting dashboard")
	return nil
}

// createDependencies creates the shared dependencies for the TUI.
func (h *DashboardHandler) createDependencies() *tui.Dependencies {
	deps := &tui.Dependencies{
		Repository:     h.repository,
		FileProvider:   h.fileProvider,
		MonitoringUC:   h.monitoringUC,
		BatchLogsUC:    h.batchLogsUC,
		CompareUC:      h.compareUC,
		HistoryUC:      h.historyUC,
		LineageUC:      h.lineageUC,
		Pricer:         h.pricer,
		UpdateChecker:  h.updateChecker,
		CurrentVersion: h.version,
		HostLabel:      h.host().Display(),
	}

	// Initialize chat dependencies if LLM is configured; failures only
	// disable chat, they never block the TUI.
	if h.chatDeps != nil {
		chatDeps, err := h.chatDeps(false)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: Chat disabled - %v\n", err)
		} else {
			deps.ChatDeps = chatDeps
		}
	}

	return deps
}
