// Package container provides dependency injection container.
package container

import (
	"fmt"
	"os"

	"google.golang.org/adk/tool"

	"github.com/lmtani/pumbaa/internal/application/bundle"
	"github.com/lmtani/pumbaa/internal/application/ports"
	"github.com/lmtani/pumbaa/internal/application/workflow"
	"github.com/lmtani/pumbaa/internal/config"
	"github.com/lmtani/pumbaa/internal/infrastructure/agents/llm"
	"github.com/lmtani/pumbaa/internal/infrastructure/agents/tools"
	wdltools "github.com/lmtani/pumbaa/internal/infrastructure/agents/tools/wdl"
	"github.com/lmtani/pumbaa/internal/infrastructure/cloudlogging"
	"github.com/lmtani/pumbaa/internal/infrastructure/cromwell"
	"github.com/lmtani/pumbaa/internal/infrastructure/history"
	"github.com/lmtani/pumbaa/internal/infrastructure/metrics"
	"github.com/lmtani/pumbaa/internal/infrastructure/pricing"
	"github.com/lmtani/pumbaa/internal/infrastructure/recommendation"
	"github.com/lmtani/pumbaa/internal/infrastructure/session"
	"github.com/lmtani/pumbaa/internal/infrastructure/storage"
	"github.com/lmtani/pumbaa/internal/infrastructure/telemetry"
	"github.com/lmtani/pumbaa/internal/infrastructure/templates"
	"github.com/lmtani/pumbaa/internal/infrastructure/version"
	"github.com/lmtani/pumbaa/internal/infrastructure/wdlindexer"
	"github.com/lmtani/pumbaa/internal/interfaces/cli/handler"
	"github.com/lmtani/pumbaa/internal/interfaces/cli/presenter"
	"github.com/lmtani/pumbaa/internal/interfaces/tui"
)

// githubRepo is the GitHub repository used for release update checks.
const githubRepo = "lmtani/pumbaa"

// The config is what knows which server the CLI is talking to, so it is what
// the run history keys records by.
var _ ports.HostProvider = (*config.Config)(nil)

// Container holds all application dependencies.
type Container struct {
	Config    *config.Config
	Presenter *presenter.Presenter

	// Infrastructure
	CromwellClient   *cromwell.Client
	TelemetryService telemetry.Service
	CloudLoggingRepo *cloudlogging.CloudLoggingRepository
	// RunHistory is the local memory of submitted runs. It opens its database
	// lazily, so holding it costs nothing until something reads or writes.
	RunHistory ports.RunHistory
	// VMPricer prices VMs at the cloud's list prices, for what Cromwell's
	// rate leaves out. Like the history it opens its database, and looks for
	// credentials, only when something is actually priced.
	VMPricer ports.VMPricer

	// Use cases
	SubmitUseCase                *workflow.SubmitUseCase
	PreflightUseCase             *workflow.PreflightUseCase
	CacheForecastUseCase         *workflow.CacheForecastUseCase
	ScaffoldInputsUseCase        *workflow.ScaffoldInputsUseCase
	MetadataUseCase              *workflow.MetadataUseCase
	CompareUseCase               *workflow.CompareUseCase
	CacheLineageUseCase          *workflow.CacheLineageUseCase
	AbortUseCase                 *workflow.AbortUseCase
	QueryUseCase                 *workflow.QueryUseCase
	OutputsUseCase               *workflow.OutputsUseCase
	InputsUseCase                *workflow.InputsUseCase
	MonitoringUseCase            *workflow.MonitoringUseCase
	ResourceReportUseCase        *workflow.ResourceReportUseCase
	BatchLogsUseCase             *workflow.GetBatchLogsUseCase
	BundleUseCase                *bundle.BundleUseCase
	RunHistoryUseCase            *workflow.RunHistoryUseCase
	ExportRunUseCase             *workflow.ExportRunUseCase
	ResourceVisualizationUseCase *workflow.ResourceVisualizationUseCase

	// Handlers
	SubmitHandler         *handler.SubmitHandler
	PreflightHandler      *handler.PreflightHandler
	CacheForecastHandler  *handler.CacheForecastHandler
	ScaffoldHandler       *handler.ScaffoldHandler
	MetadataHandler       *handler.MetadataHandler
	DiffHandler           *handler.DiffHandler
	AbortHandler          *handler.AbortHandler
	QueryHandler          *handler.QueryHandler
	OutputsHandler        *handler.OutputsHandler
	InputsHandler         *handler.InputsHandler
	ResourceReportHandler *handler.ResourceReportHandler
	BundleHandler         *handler.BundleHandler
	DebugHandler          *handler.DebugHandler
	DashboardHandler      *handler.DashboardHandler
	ChatHandler           *handler.ChatHandler
	ConfigHandler         *handler.ConfigHandler
	HostHandler           *handler.HostHandler
	HistoryHandler        *handler.HistoryHandler
	AnalyzeHandler        *handler.AnalyzeHandler
}

// New creates a new dependency injection container.
func New(cfg *config.Config, appVersion string) *Container {
	c := &Container{
		Config: cfg,
	}

	// Initialize presenter
	c.Presenter = presenter.New(os.Stdout)

	// Initialize infrastructure
	c.CromwellClient = cromwell.NewClient(cromwell.Config{
		Host:    cfg.CromwellHost,
		Timeout: cfg.CromwellTimeout,
	})

	// Initialize FileProvider for file system access
	fileProvider := storage.NewFileProvider()
	metricsWriter := metrics.NewTSVWriter()
	fileSizeCache := storage.NewFileSizeCache()

	// Initialize Telemetry
	if cfg.TelemetryEnabled {
		ts := telemetry.NewCloudflareService(cfg.ClientID, appVersion)
		if ts == nil {
			// Fallback to NoOp if failed or endpoint not configured
			c.TelemetryService = telemetry.NewNoOpService()
		} else {
			c.TelemetryService = ts
		}
	} else {
		c.TelemetryService = telemetry.NewNoOpService()
	}

	// Initialize infrastructure adapters
	c.CloudLoggingRepo = cloudlogging.NewCloudLoggingRepository()
	c.RunHistory = history.New(cfg.HistoryDBPath)
	c.VMPricer = pricing.New("")

	// Initialize use cases
	c.PreflightUseCase = workflow.NewPreflightUseCase(fileProvider, c.CromwellClient)
	c.CacheForecastUseCase = workflow.NewCacheForecastUseCase(c.CromwellClient, c.CromwellClient, c.CromwellClient, fileProvider, presenter.NewProgress())
	c.ScaffoldInputsUseCase = workflow.NewScaffoldInputsUseCase(fileProvider)
	c.SubmitUseCase = workflow.NewSubmitUseCase(c.CromwellClient, fileProvider, c.PreflightUseCase,
		&workflow.SubmitHistory{Store: c.RunHistory, Host: c.Config, SkipFiles: !cfg.HistoryKeepFiles})
	c.MetadataUseCase = workflow.NewMetadataUseCase(c.CromwellClient)
	c.CompareUseCase = workflow.NewCompareUseCase(c.CromwellClient)
	c.CacheLineageUseCase = workflow.NewCacheLineageUseCase(c.CromwellClient)
	c.AbortUseCase = workflow.NewAbortUseCase(c.CromwellClient)
	c.QueryUseCase = workflow.NewQueryUseCase(c.CromwellClient)
	c.OutputsUseCase = workflow.NewOutputsUseCase(c.CromwellClient)
	c.InputsUseCase = workflow.NewInputsUseCase(c.CromwellClient)
	c.MonitoringUseCase = workflow.NewMonitoringUseCase(fileProvider)
	c.ResourceReportUseCase = workflow.NewResourceReportUseCase(c.CromwellClient, fileProvider, metricsWriter, fileSizeCache)
	c.BatchLogsUseCase = workflow.NewGetBatchLogsUseCase(c.CloudLoggingRepo)
	c.BundleUseCase = bundle.New()
	c.RunHistoryUseCase = workflow.NewRunHistoryUseCase(c.RunHistory, c.CromwellClient, c.Config)
	c.ExportRunUseCase = workflow.NewExportRunUseCase(c.RunHistory, c.CromwellClient, fileProvider, c.Config)

	// Initialize metrics reader for TSV files
	metricsReader := metrics.NewTSVReader()

	// Initialize LLM-based recommendation generator if LLM is configured
	// The container creates the tools and passes them to the generator
	var wdlTools = tools.GetWDLOnlyTools(nil)
	if cfg.WDLDirectory != "" {
		// Try to initialize WDL indexer for better recommendations
		indexer, err := wdlindexer.NewIndexer(cfg.WDLDirectory, cfg.WDLIndexPath, false)
		if err == nil {
			wdlTools = tools.GetWDLOnlyTools(indexer)
		}
	}
	recommendationGenerator := recommendation.NewLLMGenerator(cfg, wdlTools)
	llmDebugWriterFactory := func(path string) (ports.LLMDebugWriter, error) {
		return recommendation.NewFileDebugWriter(path)
	}
	c.ResourceVisualizationUseCase = workflow.NewResourceVisualizationUseCase(metricsReader, recommendationGenerator, templates.NewHTMLRenderer(), llmDebugWriterFactory)

	// Initialize handlers
	c.SubmitHandler = handler.NewSubmitHandler(c.SubmitUseCase, c.Presenter)
	c.PreflightHandler = handler.NewPreflightHandler(c.PreflightUseCase, c.Presenter)
	c.CacheForecastHandler = handler.NewCacheForecastHandler(c.CacheForecastUseCase, c.Presenter)
	c.ScaffoldHandler = handler.NewScaffoldHandler(c.ScaffoldInputsUseCase, c.Presenter)
	c.MetadataHandler = handler.NewMetadataHandler(c.MetadataUseCase, c.Presenter)
	c.DiffHandler = handler.NewDiffHandler(c.CompareUseCase, c.Presenter)
	c.AbortHandler = handler.NewAbortHandler(c.AbortUseCase, c.Presenter)
	c.QueryHandler = handler.NewQueryHandler(c.QueryUseCase, c.Presenter)
	c.OutputsHandler = handler.NewOutputsHandler(c.OutputsUseCase, c.Presenter)
	c.InputsHandler = handler.NewInputsHandler(c.InputsUseCase, c.Presenter)
	c.ResourceReportHandler = handler.NewResourceReportHandler(c.ResourceReportUseCase, c.Presenter)
	c.BundleHandler = handler.NewBundleHandler(c.BundleUseCase, c.Presenter)
	c.DebugHandler = handler.NewDebugHandler(c.CromwellClient, c.TelemetryService, c.MonitoringUseCase, fileProvider, c.BatchLogsUseCase, c.RunHistoryUseCase, c.CacheLineageUseCase, c.VMPricer, c.ChatDependencies)
	c.DashboardHandler = handler.NewDashboardHandler(c.CromwellClient, c.TelemetryService, c.MonitoringUseCase, fileProvider, c.BatchLogsUseCase, c.CompareUseCase, c.RunHistoryUseCase, c.CacheLineageUseCase, c.VMPricer, version.NewGitHubChecker(githubRepo), c.ActiveHost, appVersion, c.ChatDependencies)
	c.ChatHandler = handler.NewChatHandler(c.Config, c.TelemetryService, c.ChatDependencies, c.SessionStore)
	c.ConfigHandler = handler.NewConfigHandler()
	c.HistoryHandler = handler.NewHistoryHandler(c.RunHistoryUseCase, c.ExportRunUseCase, c.Presenter)
	c.HostHandler = handler.NewHostHandler(c.Presenter, c.ActiveHost, func(url string) ports.HealthChecker {
		return cromwell.NewClient(cromwell.Config{Host: url, Timeout: cfg.CromwellTimeout})
	})
	c.AnalyzeHandler = handler.NewAnalyzeHandler(c.ResourceVisualizationUseCase, c.Presenter)

	return c
}

// ActiveHost reports the Cromwell server this invocation is talking to.
func (c *Container) ActiveHost() config.HostRef {
	return config.HostRef{Alias: c.Config.CromwellHostAlias, URL: c.Config.CromwellHost}
}

// UseHost repoints the CLI at another Cromwell server. It runs after the
// container is built, when the global --host flag is parsed, so everything
// that reads the host at call time follows along.
func (c *Container) UseHost(ref config.HostRef) {
	c.Config.CromwellHost = ref.URL
	c.Config.CromwellHostAlias = ref.Alias
	c.CromwellClient.BaseURL = ref.URL
}

// SessionStore opens the SQLite chat session store. It does not require an
// LLM, so session listing works even when chat is not configured. Callers
// own Close.
func (c *Container) SessionStore() (ports.ChatSessionStore, error) {
	svc, err := session.NewSQLiteService(c.Config.SessionDBPath)
	if err != nil {
		return nil, err
	}
	return svc, nil
}

// initWDLRepository builds the WDL index repository from config. Returns nil
// (WDL actions disabled) when no directory is configured or indexing fails.
// The index is cached at cfg.WDLIndexPath, so subsequent startups are instant.
func (c *Container) initWDLRepository(forceRebuild bool) wdltools.Repository {
	if c.Config.WDLDirectory == "" {
		return nil
	}
	indexer, err := wdlindexer.NewIndexer(c.Config.WDLDirectory, c.Config.WDLIndexPath, forceRebuild)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: WDL tools disabled - indexing failed: %v\n", err)
		return nil
	}
	if idx, err := indexer.List(); err == nil {
		fmt.Printf("WDL index: %d tasks, %d workflows\n", len(idx.Tasks), len(idx.Workflows))
	}
	return indexer
}

// ChatDependencies builds the chat dependency bundle (LLM, agent tools,
// session service) shared by the standalone chat command and the TUI screens.
// It returns (nil, nil) when no LLM provider is configured — chat features
// are simply disabled.
//
// extraTools is the extension point for adding standalone ADK tools to the
// chat agent beyond the built-in pumbaa tool; see the tools package docs.
func (c *Container) ChatDependencies(rebuildWDLIndex bool, extraTools ...tool.Tool) (*tui.ChatDependencies, error) {
	if c.Config.LLMProvider == "" {
		return nil, nil
	}
	llmModel, err := llm.NewLLM(c.Config)
	if err != nil {
		return nil, fmt.Errorf("LLM initialization failed: %w", err)
	}
	svc, err := session.NewSQLiteService(c.Config.SessionDBPath)
	if err != nil {
		return nil, fmt.Errorf("session service initialization failed: %w", err)
	}
	agentTools := tools.GetAllTools(tools.Deps{
		Repo:         c.CromwellClient,
		Fetcher:      c.CromwellClient,
		WDLRepo:      c.initWDLRepository(rebuildWDLIndex),
		FileProvider: storage.NewFileProvider(),
		History:      c.RunHistory,
		Host:         c.Config,
		Exporter:     c.ExportRunUseCase,
		Pricer:       c.VMPricer,
	}, extraTools...)
	return &tui.ChatDependencies{LLM: llmModel, Tools: agentTools, SessionSvc: svc}, nil
}
