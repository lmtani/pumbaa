package debug

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"

	"github.com/lmtani/pumbaa/internal/interfaces/tui/common"
)

// standardModalRoom is the width a standard modal leaves for text, inside its
// border and padding: the width of its viewport.
func (m Model) standardModalRoom() int {
	return m.width - 10
}

// standardModalTitle titles a standard modal. The viewport's height counts one
// line for the title: a name too long for the modal is cut, where wrapping it
// would push the modal's top border off the screen.
func (m Model) standardModalTitle(text string) string {
	return modalTitleStyle.Render(common.TruncateWidth(text, m.standardModalRoom()))
}

// modalFooter generates the footer for modals, including copy feedback if present.
func (m Model) modalFooter() string {
	return m.fitModalFooter(m.modalFooterWithHints("↑↓ scroll", "←→ pan", "y copy", "esc close"), m.standardModalRoom())
}

// fitModalFooter keeps a footer on the one line the viewport's height counts
// for it. With no room for the key hints and a status message, the message
// stays: it is the news, the keys are not.
func (m Model) fitModalFooter(footer string, width int) string {
	if m.statusMessage != "" && lipgloss.Width(footer) > width {
		footer = temporaryStatusStyle.Render(m.statusMessage)
	}
	return truncateLinesToWidth(footer, width)
}

func (m Model) modalFooterWithHints(hints ...string) string {
	baseFooter := strings.Join(hints, " • ")
	if m.statusMessage != "" {
		return mutedStyle.Render(baseFooter) + "  " + temporaryStatusStyle.Render(m.statusMessage)
	}
	return mutedStyle.Render(baseFooter)
}

func (m Model) renderCenteredModal(modalWidth, modalHeight int, title, content, footer string) string {
	modalContent := lipgloss.JoinVertical(
		lipgloss.Left,
		title,
		"",
		content,
		"",
		footer,
	)

	modal := modalStyle.
		Width(modalWidth).
		Height(modalHeight).
		Render(modalContent)

	return lipgloss.Place(
		m.width,
		m.height,
		lipgloss.Center,
		lipgloss.Center,
		modal,
	)
}

func (m Model) renderStandardModal(title, content, footer string) string {
	return m.renderCenteredModal(m.width-6, m.height-4, title, content, footer)
}

func renderModalViewportContent(viewportContent string, viewportWidth int, loading bool, errMsg string) string {
	if errMsg != "" {
		return errorStyle.Render("Error: " + errMsg)
	}
	if loading {
		return mutedStyle.Render("Loading...")
	}
	return truncateLinesToWidth(viewportContent, viewportWidth)
}

func (m *Model) resizeStandardModalViewport(vp *viewport.Model) {
	vp.Width = m.width - 10
	vp.Height = m.height - 8
}

func (m *Model) resizeLogModalViewport() {
	viewportWidth := m.width - 14
	m.logModalViewport.Width = viewportWidth
	m.logModalViewport.Height = m.height - 10
	scrolledContent := applyHorizontalScroll(m.logModalContent, m.logModalHScrollOffset, viewportWidth)
	truncatedContent := truncateLinesToWidth(scrolledContent, viewportWidth)
	m.logModalViewport.SetContent(truncatedContent)
}

func (m *Model) resizeBatchLogsModalViewport() {
	viewportWidth := m.width - 14
	m.batchLogsViewport.Width = viewportWidth
	m.batchLogsViewport.Height = m.height - 10
	scrolledContent := applyHorizontalScroll(m.batchLogsContent, m.batchLogsHScrollOffset, viewportWidth)
	truncatedContent := truncateLinesToWidth(scrolledContent, viewportWidth)
	m.batchLogsViewport.SetContent(truncatedContent)
}

// formatValueForModal formats a value for display in modals with appropriate colors.
func formatValueForModal(v any, maxWidth int) string {
	return formatValueWithStyles(v, maxWidth, modalValueStyle, modalPathStyle, mutedStyle)
}

// formatValueWithStyles formats a value using the provided styles.
func formatValueWithStyles(v any, maxWidth int, valStyle, pthStyle, mutStyle lipgloss.Style) string {
	if maxWidth < 20 {
		maxWidth = 80
	}

	switch val := v.(type) {
	case nil:
		return mutStyle.Render("  null")
	case bool:
		return valStyle.Render(fmt.Sprintf("  %v", val))
	case float64:
		// Check if it's an integer
		if val == float64(int64(val)) {
			return valStyle.Render(fmt.Sprintf("  %d", int64(val)))
		}
		return valStyle.Render(fmt.Sprintf("  %g", val))
	case string:
		wrappedVal := val
		if len(val) > maxWidth-4 {
			wrappedVal = wrapText(val, maxWidth-4)
		}
		// Handle GCS paths with special styling
		if strings.HasPrefix(val, "gs://") {
			return pthStyle.Render("  " + wrappedVal)
		}
		// Handle local paths
		if strings.HasPrefix(val, "/") {
			return pthStyle.Render("  " + wrappedVal)
		}
		return valStyle.Render("  " + wrappedVal)
	case []any:
		if len(val) == 0 {
			return mutStyle.Render("  []")
		}
		var sb strings.Builder
		for i, item := range val {
			prefix := "  - "
			itemStr := formatValueWithStyles(item, maxWidth-4, valStyle, pthStyle, mutStyle)
			// Remove leading spaces from nested formatValue
			itemStr = strings.TrimPrefix(itemStr, "  ")
			sb.WriteString(prefix + itemStr)
			if i < len(val)-1 {
				sb.WriteString("\n")
			}
		}
		return sb.String()
	case map[string]any:
		// Pretty print maps with indentation
		jsonBytes, err := json.MarshalIndent(val, "  ", "  ")
		if err != nil {
			return mutStyle.Render("  [complex object]")
		}
		highlighted := common.Highlight(string(jsonBytes), common.ProfileJSON, maxWidth-4)
		return strings.ReplaceAll(highlighted, "\n", "\n  ")
	default:
		// Fallback to JSON for unknown types
		jsonBytes, err := json.MarshalIndent(val, "  ", "  ")
		if err != nil {
			return valStyle.Render(fmt.Sprintf("  %v", val))
		}
		highlighted := common.Highlight(string(jsonBytes), common.ProfileJSON, maxWidth-4)
		return strings.ReplaceAll(highlighted, "\n", "\n  ")
	}
}
