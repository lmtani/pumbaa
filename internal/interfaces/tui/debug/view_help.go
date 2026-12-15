package debug

import (
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/lmtani/pumbaa/internal/interfaces/tui/common"
)

const (
	helpMaxWidth = 60
	// helpModalChrome is every line of the help modal outside its content:
	// border and padding (4), the title and the blank line under it (2), the
	// blank line above the footer and the footer (2).
	helpModalChrome = 8
)

// openHelp opens the help overlay. Its text is longer than most terminals
// are tall, so it scrolls, as every other modal does.
func (m *Model) openHelp() {
	m.activeModal = ModalHelp
	m.helpViewport = viewport.New(0, 0)
	m.helpViewport.SetContent(helpContent())
	m.resizeHelpViewport()
}

// resizeHelpViewport fits the help to the terminal: as tall as its text, no
// taller than the screen allows.
func (m *Model) resizeHelpViewport() {
	m.helpViewport.Width = helpWidth(m.width) - 4 // horizontal padding
	m.helpViewport.Height = max(1, min(m.helpViewport.TotalLineCount(), m.height-helpModalChrome))
	m.helpViewport.SetYOffset(m.helpViewport.YOffset) // a taller screen may leave nothing to scroll
}

func helpWidth(termWidth int) int {
	return minInt(helpMaxWidth, termWidth-10)
}

// renderHelpOverlay renders a contextual help overlay.
func (m Model) renderHelpOverlay() string {
	hints := []string{"? or esc close"}
	if m.helpViewport.TotalLineCount() > m.helpViewport.Height {
		hints = append([]string{"↑↓ scroll"}, hints...)
	}
	content := renderModalViewportContent(m.helpViewport.View(), m.helpViewport.Width, false, "")
	return m.renderCenteredModal(helpWidth(m.width), 0, modalTitleStyle.Render("? Help"), content, mutedStyle.Render(strings.Join(hints, " • ")))
}

// handleHelpKeys closes the help on ? or esc and scrolls it otherwise.
func (m Model) handleHelpKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if key.Matches(msg, m.keys.Help) || key.Matches(msg, m.keys.Escape) {
		m.activeModal = ModalNone
		return m, nil
	}
	var cmd tea.Cmd
	m.helpViewport, cmd = m.helpViewport.Update(msg)
	return m, cmd
}

// helpContent is the help text, section by section.
func helpContent() string {
	var content strings.Builder

	// Navigation section
	content.WriteString(helpSectionTitle("Navigation") + "\n")
	content.WriteString(helpLine("↑↓ j/k", "Move up/down"))
	content.WriteString(helpLine("←→ h/l", "Collapse/Expand or pan"))
	content.WriteString(helpLine("Tab", "Switch panel focus"))
	content.WriteString(helpLine("Enter", "Toggle expand or open log"))
	content.WriteString(helpLine("g / G", "Go to first / last item"))
	content.WriteString(helpLine("PgUp/Dn", "Page up/down"))
	content.WriteString(helpLine("< / >", "Resize tree/details split"))
	content.WriteString("\n")

	// Global actions section
	content.WriteString(helpSectionTitle("Actions") + "\n")
	content.WriteString(helpLine("E / C", "Expand / Collapse all"))
	content.WriteString(helpLine("f", "Expand failures & preempted"))
	content.WriteString(helpLine("] / [", "Next / prev failure"))
	content.WriteString(helpLine("u", "Jump to what a task waited for"))
	content.WriteString(helpLine("F", "Failure summary (grouped)"))
	content.WriteString(helpLine("w", "Watch (auto-refresh)"))
	content.WriteString(helpLine("d", "Return to details view"))
	content.WriteString(helpLine("$", "Cost breakdown by task"))
	content.WriteString(helpLine("/", "Filter tree (name/status)"))
	content.WriteString(helpLine("Ctrl+X", "Clear search"))
	content.WriteString(helpLine("y", "Copy menu (ID, paths, cmd)"))
	content.WriteString(helpLine("Esc", "Close modal / back"))
	content.WriteString(helpLine("Ctrl+C", "Quit"))
	content.WriteString("\n")

	// Quick actions section header
	content.WriteString(helpSectionTitle("Quick Actions (1-6)") + "\n")
	content.WriteString(common.MutedStyle.Render("Actions depend on node type") + "\n\n")

	// Workflow actions
	wfStyle := lipgloss.NewStyle().Foreground(common.PrimaryColor)
	content.WriteString(wfStyle.Render(common.IconWorkflow+" Workflow / Subworkflow") + "\n")
	content.WriteString(helpLine("1", "Inputs"))
	content.WriteString(helpLine("2", "Outputs"))
	content.WriteString(helpLine("3", "Options"))
	content.WriteString(helpLine("4", "Timeline"))
	content.WriteString(helpLine("5", "Workflow log"))
	content.WriteString("\n")

	// Task actions
	taskStyle := lipgloss.NewStyle().Foreground(common.StatusSucceeded)
	content.WriteString(taskStyle.Render(common.IconTask+" Task / Shard") + "\n")
	content.WriteString(helpLine("1", "Inputs"))
	content.WriteString(helpLine("2", "Outputs"))
	content.WriteString(helpLine("3", "Command"))
	content.WriteString(helpLine("4", "Logs (inline)"))
	content.WriteString(helpLine("5", "Efficiency (inline)"))
	content.WriteString(helpLine("6", "Chat (AI)"))
	content.WriteString(helpLine("o", common.IconCached+" Open the run that produced a cache hit"))
	content.WriteString(helpLine("O", common.IconCached+" Cache lineage: every run in the chain"))
	content.WriteString("\n")

	// In Modals section
	content.WriteString(helpSectionTitle("In Modals") + "\n")
	content.WriteString(helpLine("↑↓", "Scroll content"))
	content.WriteString(helpLine("←→", "Pan horizontally"))
	content.WriteString(helpLine("y", "Copy content"))
	content.WriteString(helpLine("Esc", "Close modal"))

	return strings.TrimRight(content.String(), "\n")
}

// helpSectionTitle formats a section title for help.
func helpSectionTitle(title string) string {
	return common.TitleStyle.Render(title)
}

// helpLine formats a help line with key and description.
func helpLine(key, desc string) string {
	return "  " + common.KeyStyle.Width(12).Render(key) + " " + common.MutedStyle.Render(desc) + "\n"
}

// minInt returns the minimum of two integers.
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
