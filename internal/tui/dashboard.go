// Package tui provides the optional Obelix dashboard built with
// Bubble Tea. It is a read-only overview: every operation remains
// available from the CLI, and the TUI never launches anything on its own.
package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Info is the snapshot displayed by the dashboard.
type Info struct {
	Version         string
	Workspace       string
	WorkspaceExists bool
	ProjectName     string
	ProjectPath     string
	AgentStatus     string
	GstackStatus    string
	SkillsCount     int
	Departments     int
}

type model struct {
	info  Info
	width int
}

var (
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("205"))
	labelStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	valueStyle = lipgloss.NewStyle()
	sepStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
)

// New builds the dashboard model.
func New(info Info) model { return model{info: info} }

// Init implements tea.Model; the dashboard is passive.
func (m model) Init() tea.Cmd { return nil }

// Update handles window resizing and the quit keys only.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		return m, nil
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c", "esc":
			return m, tea.Quit
		}
	}
	return m, nil
}

// View renders the dashboard.
func (m model) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("OBELIX φbelix") + labelStyle.Render("  ·  dashboard") + "\n")
	b.WriteString(sepStyle.Render(strings.Repeat("─", max(20, m.width-1))) + "\n\n")

	project := m.info.ProjectName
	if project == "" {
		project = "none (run `obelix init` in a project directory)"
	} else {
		project = fmt.Sprintf("%s  (%s)", project, m.info.ProjectPath)
	}
	workspace := m.info.Workspace
	if !m.info.WorkspaceExists {
		workspace += "  (not initialized)"
	}

	b.WriteString(row("Version", m.info.Version))
	b.WriteString(row("Workspace", workspace))
	b.WriteString(row("Project", project))
	b.WriteString(row("Agent", m.info.AgentStatus))
	b.WriteString(row("gstack", m.info.GstackStatus))
	b.WriteString(row("Skills", fmt.Sprintf("%d discovered", m.info.SkillsCount)))
	b.WriteString(row("Departments", fmt.Sprintf("%d", m.info.Departments)))

	b.WriteString("\n")
	b.WriteString(labelStyle.Render("  [q] quit") + "\n")
	return b.String()
}

func row(label, value string) string {
	return fmt.Sprintf("  %s  %s\n", labelStyle.Render(pad(label, 12)), valueStyle.Render(value))
}

func pad(s string, n int) string {
	for len(s) < n {
		s += " "
	}
	return s
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// Run starts the interactive dashboard.
func Run(info Info) error {
	_, err := tea.NewProgram(New(info), tea.WithAltScreen()).Run()
	return err
}
