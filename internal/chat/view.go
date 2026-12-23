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
/files     Select folders or files    /folder .    Current folder
/path      Set one or more paths relative to this folder
/status    Show scope and remaining plan allowance
/review    Ask a question         /patch         Request an edit
/diff      Inspect latest change  /apply         Confirm a local edit
/undo      Reverse applied edits       /discard    Drop pending edits
/clear     Forget the conversation and pending patch
/exit      Leave this session

Tab changes mode. Esc cancels active work.
Scroll with ↑ ↓, PgUp / PgDn or the trackpad.
Empty prompt · Home / End jump to top / bottom (Fn+← / Fn+→ on Mac).
A large review may use several jobs. Switching files or workers clears context.`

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

func fileCount(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

func (m *model) add(label, text string) {
	m.transcript = append(m.transcript, line{label: safe(label), text: safe(text)})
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
		if len(m.plan.batches) > 1 {
			lines = append(lines, warning.Render(fmt.Sprintf("%d separate jobs · each sees only its own files.", len(m.plan.batches))), "")
		}
		if len(m.plan.excluded) > 0 {
			lines = append(lines, warning.Render("Excluded from this request"))
			for _, item := range m.plan.excluded {
				lines = append(lines, "  "+item)
			}
			lines = append(lines, "")
		}
		for i, batch := range m.plan.batches {
			lines = append(lines, muted.Render(fmt.Sprintf("Job %d · %s from %s", i+1, fileCount(len(batch)), m.work.head[:8])))
			for _, path := range batch {
				lines = append(lines, "  "+path)
			}
		}
		lines = append(lines, "", muted.Render("Prompt"), safe(prompt(m.history, m.question)))
	} else if m.page == "diff" && m.patch != nil {
		lines = append(lines, bold.Render("Proposed change")+"  "+muted.Render(m.patch.label()), "")
		if len(m.patch) > 1 {
			for _, file := range m.patch {
				lines = append(lines, "  "+file.path)
			}
			lines = append(lines, "")
		}
		for _, s := range strings.Split(safe(m.patch.diff()), "\n") {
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
			for _, p := range m.paths[:min(4, len(m.paths))] {
				lines = append(lines, accent.Render("  › ")+p)
			}
			if len(m.paths) > 4 {
				lines = append(lines, muted.Render(fmt.Sprintf("    + %d more · /status to see all", len(m.paths)-4)))
			}
			lines = append(lines, "", violet.Render("Review")+"   Ask a question or request findings.", accent.Render("Patch")+"    Propose a change, then inspect the diff.", "", muted.Render("Tab changes mode. Preview files and job count before sending."))
			if m.provider == "fake" {
				lines = append(lines, warning.Render("Demo worker · review counts TODOs and patch replaces the first TODO."))
			}
		}
		for i := range m.transcript {
			l := &m.transcript[i]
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
			lines = append(lines, style.Render(l.label), l.body(m.view.Width()), "")
		}
		if m.draft != "" {
			lines = append(lines, accent.Render(m.provider)+muted.Render("  ·  live draft"), markdown(m.draft, m.view.Width())+accent.Render("▏"), "")
		}
	}
	// Keep the reader's position across drafts, batch boundaries and final output.
	hold := m.page == "chat" && m.cancel != nil && !m.view.AtBottom()
	offset := m.view.YOffset()
	m.view.SetContent(strings.Join(lines, "\n"))
	if m.confirm == "send" {
		m.view.GotoTop()
	} else if hold {
		m.view.SetYOffset(offset)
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
				options = append(options, fmt.Sprintf("%s · %s · %s", r.Owner, r.ProviderLabel(), detail))
			} else {
				options = append(options, fmt.Sprintf("%-19s %-11s %-18s %s", r.Owner, r.ProviderLabel(), detail, limits))
			}
		}
	} else {
		title = "Choose folders and files"
		legend = fmt.Sprintf("%d marked · folders include all descendants", len(m.marked))
		if m.work.excluded > 0 {
			legend += fmt.Sprintf(" · %d unsupported paths hidden", m.work.excluded)
		}
		for _, row := range m.filtered() {
			box := "[ ]  "
			n := m.markedCount(row)
			if n == len(row.paths) {
				box = "[✓]  "
			} else if n > 0 {
				box = "[-]  "
			}
			label := row.label
			if row.folder {
				suffix := fmt.Sprintf("  %s · %s", fileCount(len(row.paths)), sizeLabel(row.size))
				label = ansi.Truncate(label, max(10, width-len(suffix)-9), "…") + suffix
			}
			options = append(options, box+label)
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
		allOffline := true
		for _, row := range m.rows {
			if row.State != "Offline" {
				allOffline = false
				break
			}
		}
		if allOffline {
			info = "All workers offline. Start sharing on a worker machine."
		}
		entry = accent.Render("↑ ↓") + "  Move    " + accent.Render("Enter") + "  Choose"
		hint = "Live roster · refreshes every 5s     Esc  Back     Ctrl+C  Exit"
	case "files":
		info = "Enter selects a folder or file. Space marks several. Type to filter."
		entry = accent.Render("Filter  › ") + m.filter + "▏"
		hint = "↑ ↓  Move    Space  Mark    Enter  Choose    Ctrl+U  Reset    Esc  Back"
	default:
		info = fmt.Sprintf("%d files  ·  %s  ·  %s", len(m.paths), strings.ToUpper(m.mode), m.state())
		if len(m.paths) == 1 {
			info = strings.ToUpper(m.mode) + "  ·  " + m.paths[0] + "  ·  " + m.state()
		}
		if len(m.patch) > 0 && !m.applied {
			info = m.patch.label() + " pending  ·  " + info
		}
		entry = m.input.View()
		hint = "↑ ↓ Scroll   Enter Preview   Tab Mode   /files   /workers   /help   /exit"
		if m.page == "diff" {
			entry = accent.Render("a  Apply patch") + "    " + muted.Render("Esc  Keep pending and return to chat")
			if m.applied {
				entry = warning.Render("u  Undo patch")
			}
			hint = "↑ ↓  Scroll    PgUp / PgDn  Page    Esc  Back"
		}
		if m.cancel != nil {
			entry = accent.Render("Working") + "    " + m.job
			info = fmt.Sprintf("%s  ·  %s", m.phase, time.Since(m.start).Round(time.Second))
			hint = "↑ ↓  Scroll    PgUp / PgDn  Page    Esc or Ctrl+C  Cancel job"
		}
		if m.confirm != "" {
			hint = "Y  Confirm    N or Esc  Go back"
			switch m.confirm {
			case "send":
				info = fmt.Sprintf("%s · %s · %s · %d excluded", strings.ToUpper(m.mode), fileCount(m.plan.count), sizeLabel(m.plan.size), len(m.plan.excluded))
				entry = warning.Render("Send this request?")
				if n := len(m.plan.batches); n > 1 {
					entry = warning.Render(fmt.Sprintf("Send %d separate review jobs?", n))
				}
				hint += "    PgUp / PgDn  Scroll"
			case "apply":
				entry = warning.Render("Apply edits to " + m.patch.label() + "?")
			case "undo":
				entry = warning.Render("Reverse edits to " + m.patch.label() + "?")
			}
		}
	}
	if m.page == "chat" && m.confirm == "" && !m.view.AtBottom() {
		jump := "End / Fn+→  Latest"
		if m.input.Value() != "" && m.cancel == nil {
			jump = "PgDn  Down"
		}
		hint = fmt.Sprintf("%.0f%%   %s    ↑ ↓  Scroll", 100*m.view.ScrollPercent(), jump)
		if m.cancel != nil {
			hint += "    Esc  Cancel job"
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
	if m.page == "chat" || m.page == "diff" {
		v.MouseMode = tea.MouseModeCellMotion
	}
	return v
}
