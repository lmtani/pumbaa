package debug

import (
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

type modalDispatch struct {
	active func(Model) bool
	view   func(Model) string
	handle func(Model, tea.KeyMsg) (tea.Model, tea.Cmd)
	// resize lays the modal out for a new terminal size; the command is for
	// a modal that has to fetch something to draw itself again.
	resize func(*Model) tea.Cmd
}

func (m Model) modalDispatches() []modalDispatch {
	return []modalDispatch{
		{
			active: func(m Model) bool { return m.activeModal == ModalChatSelection },
			view:   Model.renderChatSelectionModal,
			handle: Model.handleChatSelectionModalKeys,
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalHelp },
			view:   Model.renderHelpOverlay,
			handle: Model.handleHelpKeys,
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalLog },
			view:   Model.renderLogModal,
			handle: Model.handleLogModalKeys,
			resize: func(m *Model) tea.Cmd { m.resizeLogModalViewport(); return nil },
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalInputs },
			view:   Model.renderInputsModal,
			handle: Model.handleInputsModalKeys,
			resize: func(m *Model) tea.Cmd { m.resizeStandardModalViewport(&m.inputsModalViewport); return nil },
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalOutputs },
			view:   Model.renderOutputsModal,
			handle: Model.handleOutputsModalKeys,
			resize: func(m *Model) tea.Cmd { m.resizeStandardModalViewport(&m.outputsModalViewport); return nil },
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalOptions },
			view:   Model.renderOptionsModal,
			handle: Model.handleOptionsModalKeys,
			resize: func(m *Model) tea.Cmd { m.resizeStandardModalViewport(&m.optionsModalViewport); return nil },
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalGlobalTimeline },
			view:   Model.renderGlobalTimelineModal,
			handle: Model.handleGlobalTimelineModalKeys,
			resize: (*Model).refreshTimeline,
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalCallInputs },
			view:   Model.renderCallInputsModal,
			handle: Model.handleCallInputsModalKeys,
			resize: func(m *Model) tea.Cmd { m.resizeStandardModalViewport(&m.callInputsViewport); return nil },
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalCallOutputs },
			view:   Model.renderCallOutputsModal,
			handle: Model.handleCallOutputsModalKeys,
			resize: func(m *Model) tea.Cmd { m.resizeStandardModalViewport(&m.callOutputsViewport); return nil },
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalCallCommand },
			view:   Model.renderCallCommandModal,
			handle: Model.handleCallCommandModalKeys,
			resize: func(m *Model) tea.Cmd { m.resizeStandardModalViewport(&m.callCommandViewport); return nil },
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalBatchLogs },
			view:   Model.renderBatchLogsModal,
			handle: Model.handleBatchLogsModalKeys,
			resize: func(m *Model) tea.Cmd { m.resizeBatchLogsModalViewport(); return nil },
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalCopyMenu },
			view:   Model.renderCopyMenuModal,
			handle: Model.handleCopyMenuModalKeys,
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalFailureSummary },
			view:   Model.renderFailureSummaryModal,
			handle: Model.handleFailureSummaryModalKeys,
			resize: func(m *Model) tea.Cmd { m.resizeStandardModalViewport(&m.failureSummaryViewport); return nil },
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalError },
			view:   Model.renderErrorModal,
			handle: Model.handleErrorModalKeys,
			resize: func(m *Model) tea.Cmd { m.resizeStandardModalViewport(&m.errorModalViewport); return nil },
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalCost },
			view:   Model.renderCostModal,
			handle: Model.handleCostModalKeys,
			resize: func(m *Model) tea.Cmd { m.resizeStandardModalViewport(&m.costViewport); return nil },
		},
		{
			active: func(m Model) bool { return m.activeModal == ModalCacheLineage },
			view:   Model.renderLineageModal,
			handle: Model.handleLineageModalKeys,
		},
	}
}

func (m Model) renderActiveModal() (string, bool) {
	for _, modal := range m.modalDispatches() {
		if modal.active(m) {
			return modal.view(m), true
		}
	}
	return "", false
}

func (m Model) handleActiveModalKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	for _, modal := range m.modalDispatches() {
		if modal.active(m) {
			model, cmd := modal.handle(m, msg)
			return model, cmd, true
		}
	}
	return m, nil, false
}

func (m *Model) resizeActiveModal() tea.Cmd {
	for _, modal := range m.modalDispatches() {
		if modal.active(*m) && modal.resize != nil {
			return modal.resize(m)
		}
	}
	return nil
}

func (m Model) handleHelpKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if key.Matches(msg, m.keys.Help) || key.Matches(msg, m.keys.Escape) {
		m.activeModal = ModalNone
	}
	return m, nil
}
