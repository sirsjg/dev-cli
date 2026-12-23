package chat

import (
	"devpool/internal/api"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const helpText = `/workers   Pick a sharing worker or switch providers
/files     Select tracked files    /path FILE…    Set paths directly
/status    Show scope and remaining plan allowance
/review    Ask a question         /patch         Request an edit
/diff      Inspect latest change  /apply         Confirm a local edit
/undo      Reverse the last applied patch
/clear     Forget the conversation and pending patch
/exit      Leave this session

Tab changes mode. Esc cancels active work. PgUp and PgDn scroll.
Each turn is a separate job. Switching files or workers clears context.`

func color(hex string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(hex)) }

var (
	muted     = color("#8995AC")
	accent    = color("#68DCC8").Bold(true)
	violet    = color("#BAA4FF").Bold(true)
	warning   = color("#FBC079")
	danger    = color("#FC8C99")
	highlight = lipgloss.NewStyle().Background(lipgloss.Color("#203747")).Foreground(lipgloss.Color("#A6F9E5")).Bold(true)
	brand     = lipgloss.NewStyle().Background(lipgloss.Color("#75E5CE")).Foreground(lipgloss.Color("#102431")).Bold(true)
	bold      = lipgloss.NewStyle().Bold(true)
	rule      = color("#445267")
)

func (m *model) add(label, text string) {
	m.transcript = append(m.transcript, line{safe(label), safe(text)})
	if len(m.transcript) > 80 {
		m.transcript = m.transcript[len(m.transcript)-80:]
	}
	m.reflow()
}

func (m *model) openDiff() {
	m.page = "diff"
	m.reflow()
	m.view.GotoTop()
}

func (m *model) reflow() {
	var lines []string
	if m.confirm == "send" {
		lines = append(lines, bold.Render("Confirm request"), "")
		if m.provider != "fake" {
			lines = append(lines, warning.Render("The worker sends this prompt and selected files to "+m.provider+". Charges may apply."), "")
		}
		lines = append(lines, muted.Render("Files from "+m.work.head[:8]))
		for _, path := range m.paths {
			lines = append(lines, "  "+path)
		}
		lines = append(lines, "", muted.Render("Prompt"), safe(prompt(m.history, m.question)))
	} else if m.page == "diff" && m.patch != nil {
		lines = append(lines, bold.Render("Proposed change")+"  "+muted.Render(m.patch.path), "")
		for _, s := range strings.Split(safe(m.patch.diff), "\n") {
			switch {
			case strings.HasPrefix(s, "+"):
				s = accent.Render(s)
			case strings.HasPrefix(s, "-"):
				s = danger.Render(s)
			case strings.HasPrefix(s, "@@"):
				s = violet.Render(s)
			case strings.HasPrefix(s, "diff"):
				s = muted.Render(s)
			}
			lines = append(lines, s)
		}
	} else {
		if len(m.transcript) == 0 {
			lines = append(lines, bold.Render("What would you like to work on?"), "", muted.Render("Selected at "+m.work.head[:8]))
			for _, p := range m.paths {
				lines = append(lines, accent.Render("  › ")+p)
			}
			lines = append(lines, "", violet.Render("Review")+"   Ask a question or request findings.", accent.Render("Patch")+"    Propose a change, then inspect the diff.", "", muted.Render("Use Tab to change mode. Each message creates one job."))
			if m.provider == "fake" {
				lines = append(lines, warning.Render("Demo worker · review counts TODOs and patch replaces the first TODO."))
			}
		}
		for _, l := range m.transcript {
			if l.label == "Job" {
				lines = append(lines, muted.Render(l.text), "")
				continue
			}
			style := accent
			switch l.label {
			case "You":
				style = violet
			case "Error":
				style = danger
			case "Pool":
				style = muted
			case "Patch":
				style = warning
			}
			lines = append(lines, style.Render(l.label), l.text, "")
		}
	}
	m.view.SetContent(strings.Join(lines, "\n"))
	if m.confirm == "send" {
		m.view.GotoTop()
	} else {
		m.view.GotoBottom()
	}
}

func (m *model) state() string {
	if m.offline {
		return "Pool unreachable"
	}
	for _, r := range m.rows {
		if r.Owner == m.worker {
			if r.Provider != m.provider {
				return "Provider changed · /workers"
			}
			if r.State != "Sharing" {
				return r.Reason
			}
			info := "ready"
			if r.Jobs != nil {
				info += fmt.Sprintf("  ·  %d jobs left", *r.Jobs)
			}
			if r.Allowance != nil {
				info += "  ·  " + r.Allowance.String() + " left"
			}
			return info
		}
	}
	return "No session"
}

func (m *model) picker(width, height int) string {
	var options []string
	var title, legend string
	if m.page == "workers" {
		title = "Choose a worker"
		legend = "Machine             Provider    Availability       Plan remaining"
		if width < 62 {
			legend = "Machine  ·  Provider  ·  State"
		}
		for _, r := range m.rows {
			detail := r.Reason
			if r.State == "Sharing" {
				detail = "● Sharing"
			}
			limits := "—"
			if r.Provider != "fake" && r.State != "Offline" {
				limits = r.Allowance.String()
			}
			if width < 62 {
				options = append(options, fmt.Sprintf("%s · %s · %s", r.Owner, r.Provider, detail))
			} else {
				options = append(options, fmt.Sprintf("%-19s %-11s %-18s %s", r.Owner, r.Provider, detail, limits))
			}
		}
	} else {
		title = "Choose files"
		legend = fmt.Sprintf("Tracked files in this folder   ·   %d selected", len(m.marked))
		for _, f := range m.filtered() {
			box := "[ ]  "
			if m.marked[f] {
				box = "[✓]  "
			}
			options = append(options, box+strings.TrimPrefix(f, m.work.prefix))
		}
	}
	label := fmt.Sprintf("  %d / %d", min(len(options), m.index+1), len(options))
	lines := []string{bold.Render(title) + muted.Render(label), "", muted.Render("   " + legend)}
	size := max(1, height-len(lines))
	start := min(max(m.index-size/2, 0), max(len(options)-size, 0))
	for i := start; i < min(len(options), start+size); i++ {
		row := "   " + options[i]
		if i == m.index {
			row = highlight.Width(width).Render(ansi.Truncate(" › "+options[i], width, "…"))
		} else if m.page == "workers" && m.rows[i].State != "Sharing" {
			row = muted.Render(row)
		}
		lines = append(lines, ansi.Truncate(row, width, "…"))
	}
	if len(options) == 0 {
		lines = append(lines, "   No matches")
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join(lines[:height], "\n")
}

func (m *model) footer() (info, entry, hint string) {
	switch m.page {
	case "workers":
		info = "Only sharing workers can take a job."
		entry = accent.Render("↑ ↓") + "  Move    " + accent.Render("Enter") + "  Choose"
		hint = "Live roster · refreshes every 5s     Esc  Back     Ctrl+C  Exit"
	case "files":
		info = "Only selected files from the broker’s copy of HEAD go to the worker."
		entry = accent.Render("Filter  › ") + m.filter + "▏"
		hint = "↑ ↓  Move    Space  Mark    Enter  Use selection    Ctrl+U  Reset    Esc  Back"
	default:
		info = fmt.Sprintf("%d files  ·  %s  ·  %s", len(m.paths), strings.ToUpper(m.mode), m.state())
		if len(m.paths) == 1 {
			info = strings.ToUpper(m.mode) + "  ·  " + m.paths[0] + "  ·  " + m.state()
		}
		entry = m.input.View()
		hint = "Enter  Preview    Tab  Mode    /files    /workers    /help    /exit"
		if m.page == "diff" {
			entry = accent.Render("a  Apply patch")
			if m.applied {
				entry = warning.Render("u  Undo patch")
			}
			hint = "↑ ↓  Scroll    PgUp / PgDn  Page    Esc  Back"
		}
		if m.cancel != nil {
			entry = accent.Render("Working") + "    " + m.job
			info = fmt.Sprintf("%s  ·  %s", m.phase, time.Since(m.start).Round(time.Second))
			hint = "Esc or Ctrl+C  Cancel job    PgUp / PgDn  Scroll"
		}
		if m.confirm != "" {
			hint = "Y  Confirm    N or Esc  Go back"
			switch m.confirm {
			case "send":
				info = fmt.Sprintf("%s  ·  %s  ·  %s  ·  %d selected", strings.ToUpper(m.mode), m.worker, m.provider, len(m.paths))
				entry = warning.Render("Send this request?")
				hint += "    PgUp / PgDn  Scroll"
			case "apply":
				entry = warning.Render("Apply this patch to the local working tree?")
			case "undo":
				entry = warning.Render("Reverse this patch in the local working tree?")
			}
		}
	}
	if m.notice != "" {
		info = m.notice
	}
	if m.offline && m.confirm == "" {
		info = "Pool unreachable · retrying"
	}
	return
}

func (m *model) View() tea.View {
	if m.width < 42 || m.height < 16 {
		v := tea.NewView("Enlarge terminal to at least 42 × 16.\nCtrl+C to exit")
		v.AltScreen = true
		return v
	}
	width := m.width - 4
	name := safe(filepath.Base(m.work.root))
	if m.work.prefix != "" {
		name += "/" + strings.TrimSuffix(safe(m.work.prefix), "/")
	}
	top := brand.Render(" DEV AGENTS ") + "   " + bold.Render(name) + muted.Render("  /  "+safe(m.work.branch)+"  ·  "+m.work.head[:8])
	sub := accent.Render("●") + "  " + safe(api.Owner()) + muted.Render("   →   ")
	if m.worker != "" {
		sub += bold.Render(m.worker) + "  " + violet.Render(m.provider)
	} else {
		sub += muted.Render("Select a worker")
	}
	if m.offline {
		sub = danger.Render("●  Disconnected")
	}

	body := m.view.View()
	if m.page == "workers" || m.page == "files" {
		body = m.picker(width, m.view.Height())
	}
	info, entry, hint := m.footer()
	infoStyle := muted
	if m.confirm != "" || m.notice != "" || m.offline {
		infoStyle = warning
	}
	sep := rule.Render(strings.Repeat("─", width))
	lines := []string{top, sub, sep, ""}
	lines = append(lines, strings.Split(body, "\n")...)
	lines = append(lines, infoStyle.Render(safe(info)), sep, entry, sep, muted.Render(hint), "")
	for i, s := range lines {
		lines[i] = "  " + ansi.Truncate(s, width, "…")
	}
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	return v
}
