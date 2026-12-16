package debug

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/lmtani/pumbaa/internal/interfaces/tui/common"
)

// Colors - aliases of the shared palette (single source of truth in common/colors.go)
var (
	primaryColor = common.PrimaryColor
	borderColor  = common.BorderColor
	textColor    = common.TextColor
	mutedColor   = common.MutedColor
)

// Styles shared with common - aliased so call sites in this package stay short.
var (
	treePanelStyle           = common.PanelStyle
	detailsPanelStyle        = common.PanelStyle
	headerTitleStyle         = common.HeaderTitleStyle
	durationBadgeStyle       = common.DurationBadgeStyle
	costBadgeStyle           = common.CostBadgeStyle
	titleStyle               = common.TitleStyle
	labelStyle               = common.LabelStyle
	valueStyle               = common.ValueStyle
	mutedStyle               = common.MutedStyle
	errorStyle               = common.ErrorStyle
	modalStyle               = common.ModalStyle
	breadcrumbStyle          = common.BreadcrumbInactiveStyle
	breadcrumbSeparatorStyle = common.BreadcrumbSeparatorStyle
	breadcrumbActiveStyle    = common.BreadcrumbActiveStyle
)

// Debug-specific styles
var (
	// Panel title style - like titleStyle but without the bottom margin, so
	// the details panel stays within its height budget (the margin would push
	// the whole screen one line past the terminal height).
	panelTitleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(common.PrimaryColor)

	// modalTitleStyle titles the standard modals. renderCenteredModal puts a
	// blank line under the title itself; titleStyle's bottom margin would
	// add a second one that the viewports' height budget does not count,
	// pushing the modal's top border off the screen.
	modalTitleStyle = titleStyle.UnsetMarginBottom()

	searchBadgeStyle = lipgloss.NewStyle().
				Foreground(common.BadgeFg).
				Background(common.BadgeSearchBg).
				Padding(0, 1).
				MarginLeft(1)

	// Path style (for GCS/file paths)
	pathStyle = lipgloss.NewStyle().
			Foreground(common.InfoColor).
			Italic(true)

	// Local run note: prose, so it wraps to the panel rather than being cut.
	runNoteStyle = lipgloss.NewStyle().
			Foreground(common.TextColor)

	// Informational note style (subworkflow hints, etc.)
	infoNoteStyle = lipgloss.NewStyle().
			Foreground(common.InfoColor).
			Italic(true)

	// Modal label style (brighter for dark background)
	modalLabelStyle = lipgloss.NewStyle().
			Foreground(mutedColor).
			Bold(true)

	// Modal value style (bright for dark background)
	modalValueStyle = lipgloss.NewStyle().
			Foreground(textColor)

	// Modal path style (for GCS/file paths in modals)
	modalPathStyle = lipgloss.NewStyle().
			Foreground(common.InfoColor)

	// Temporary status message style
	temporaryStatusStyle = lipgloss.NewStyle().
				Foreground(common.StatusRunning).
				Bold(true)

	// Docker tag style (highlighted for visibility)
	tagStyle = lipgloss.NewStyle().
			Foreground(common.StatusSucceeded).
			Bold(true)

	// Section separator style
	sectionSeparatorStyle = lipgloss.NewStyle().
				Foreground(borderColor)

	// Selected tree node style
	selectedStyle = lipgloss.NewStyle().
			Background(common.HighlightColor).
			Foreground(textColor).
			Bold(true)

	// Failed-descendant badge on collapsed tree nodes
	failedBadgeStyle = lipgloss.NewStyle().
				Foreground(common.StatusFailed).
				Bold(true)

	// Watch mode badge in the header bar
	watchBadgeStyle = lipgloss.NewStyle().
			Foreground(common.BadgeFg).
			Background(common.BadgeWarnBg).
			Padding(0, 1).
			MarginLeft(1)
)
