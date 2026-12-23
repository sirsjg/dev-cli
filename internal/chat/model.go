package chat

import (
	"bufio"
	"context"
	"devpool/internal/api"
	"devpool/internal/artifact"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
)

type rosterMsg struct {
	rows []api.Status
	err  error
}
type refresh struct{}
type immediateRoster rosterMsg
type pulse struct{}
type line struct {
	label, text string
	rendered    renderedReply
}

type model struct {
	ctx                          context.Context
	client                       api.Client
	work                         workspace
	width, height                int
	page, mode, worker, provider string
	rows                         []api.Status
	offline                      bool
	index                        int
	filter                       string
	paths                        []string
	marked                       map[string]bool
	toggled                      bool
	choices                      []choice
	plan                         requestPlan
	input                        textinput.Model
	view                         viewport.Model
	transcript                   []line
	history                      []exchange
	timeout                      int
	confirm, question            string
	patch                        change
	applied                      bool
	events                       chan tea.Msg
	cancel                       context.CancelFunc
	draft                        string
	phase, job                   string
	start                        time.Time
	notice                       string
}

func Run(ctx context.Context, c api.Client, args []string) error {
	f := flag.NewFlagSet("code", flag.ContinueOnError)
	worker := f.String("worker", "", "preselect a sharing worker")
	provider := f.String("provider", "", "preselect a provider")
	mode := f.String("mode", "review", "review or patch")
	timeout := f.Duration("timeout", 5*time.Minute, "duration per turn")
	var scopes []string
	f.Func("path", "file or folder relative to this folder, or . for all (repeatable)", func(s string) error { scopes = append(scopes, s); return nil })
	if e := f.Parse(args); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return nil
		}
		return e
	}
	if f.NArg() > 1 || (*mode != "review" && *mode != "patch") || *timeout < time.Second || *timeout > 10*time.Minute || *timeout%time.Second != 0 || (*provider != "" && !api.Provider(*provider)) || (*worker != "" && !api.ValidOwner(*worker)) {
		return errors.New("invalid options. See dev agents code --help")
	}
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		return errors.New("agents code requires an interactive terminal")
	}
	w, e := openWorkspace(ctx, ".")
	if e != nil {
		return e
	}
	if _, e = artifact.CheckProject(ctx, c, w.project, w.head); e != nil {
		var failure *api.Error
		_, lockErr := os.Stat(filepath.Join(api.Dir(), "pool.lock"))
		if w.project != artifact.DefaultProject || !errors.As(e, &failure) || failure.Code != 409 || lockErr != nil {
			return fmt.Errorf("%s · %w", safe(w.root), e)
		}
		if err := artifact.CheckRevision(ctx, w.root, w.head); err != nil {
			return fmt.Errorf("local checkout must contain HEAD on main before approval: %w", err)
		}
		fmt.Printf("New local project · %q\nAllow the broker to read this checkout’s main history, including future commits, for %s? Selected text can go to a worker and provider when you submit a job.\nApprove [y/N] ", w.root, api.Owner())
		answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil || !strings.EqualFold(strings.TrimSpace(answer), "y") {
			return errors.New("project not approved")
		}
		w.project, e = artifact.ApproveProject(ctx, c, w.root, w.head)
		if e != nil {
			return e
		}
	}
	paths, e := w.resolve(scopes)
	if e != nil {
		return e
	}
	rows, e := roster(ctx, c)
	if e != nil {
		return e
	}
	m := newModel(ctx, c, w, rows)
	m.paths = paths
	m.mode = *mode
	m.timeout = int(*timeout / time.Second)
	m.input.SetValue(safe(f.Arg(0)))
	if *worker != "" || *provider != "" {
		for i, r := range m.rows {
			if (*worker == "" || r.Owner == *worker) && (*provider == "" || r.Provider == *provider) && r.State == "Sharing" {
				m.index = i
				m.pickWorker()
				break
			}
		}
		if m.worker == "" {
			m.notice = "No matching worker is sharing. Choose another worker or wait."
		}
	}
	_, e = tea.NewProgram(m, tea.WithContext(ctx)).Run()
	if m.cancel != nil {
		m.cancel()
	}
	return e
}

func newModel(ctx context.Context, c api.Client, w workspace, rows []api.Status) *model {
	input := textinput.New()
	input.SetVirtualCursor(true)
	input.Prompt = "› "
	input.Placeholder = "Ask about the selected files, or type /help"
	input.CharLimit = 16384
	styles := textinput.DefaultDarkStyles()
	styles.Focused.Prompt = accent
	styles.Focused.Placeholder = muted
	input.SetStyles(styles)
	v := viewport.New()
	v.FillHeight = true
	v.SoftWrap = true
	m := &model{ctx: ctx, client: c, work: w, rows: rows, page: "workers", mode: "review", timeout: 300, input: input, view: v}
	for i, r := range rows {
		if r.State == "Sharing" {
			m.index = i
			if r.Owner != api.Owner() {
				break
			}
		}
	}
	m.resize(80, 24)
	return m
}

func (m *model) resize(w, h int) {
	follow, offset := m.view.AtBottom(), m.view.YOffset()
	m.width = w
	m.height = h
	m.input.SetWidth(max(8, w-9))
	m.view.SetWidth(max(8, w-4))
	m.view.SetHeight(max(2, h-10))
	m.reflow()
	if !follow {
		m.view.SetYOffset(offset)
	} else if m.page == "chat" && m.confirm == "" {
		m.view.GotoBottom()
	}
}

func (m *model) Init() tea.Cmd { return tea.Batch(m.input.Focus(), refreshLater()) }
func refreshLater() tea.Cmd {
	return tea.Tick(5*time.Second, func(time.Time) tea.Msg { return refresh{} })
}
func animate() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return pulse{} })
}
func (m *model) load() tea.Msg { rows, e := roster(m.ctx, m.client); return rosterMsg{rows, e} }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch x := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(x.Width, x.Height)
	case refresh:
		return m, m.load
	case immediateRoster:
		if x.err == nil {
			m.rows = x.rows
		}
	case rosterMsg:
		m.offline = x.err != nil
		if !m.offline {
			m.rows = x.rows
			if m.page == "workers" {
				m.index = min(m.index, max(0, len(m.rows)-1))
			}
		}
		return m, refreshLater()
	case pulse:
		if m.cancel != nil {
			return m, animate()
		}
	case requestPlan:
		stopped := m.phase == "cancelling"
		m.cancel()
		m.cancel = nil
		m.phase = ""
		if stopped {
			return m, nil
		}
		if x.err != nil {
			if len(x.excluded) > 0 {
				m.add("Excluded", strings.Join(x.excluded, "\n"))
			}
			m.add("Error", x.err.Error())
			return m, nil
		}
		for _, r := range m.rows {
			if r.Owner == m.worker && r.Jobs != nil && *r.Jobs < len(x.batches) {
				m.add("Error", fmt.Sprintf("Review needs %d jobs. %s has %d left. Narrow /files or switch workers.", len(x.batches), m.worker, *r.Jobs))
				return m, nil
			}
		}
		m.plan = x
		m.confirm = "send"
		m.reflow()
	case partial:
		m.draft = ""
		m.add(m.provider, fmt.Sprintf("Part %d of %d\n%s", x.index, x.total, strings.TrimSpace(x.out.result.Summary)))
		m.add("Job", x.out.job.ID)
		return m, receive(m.events)
	case progress:
		if m.phase != "cancelling" {
			m.phase = safe(x.State)
			if x.Draft != "" {
				m.draft = safe(x.Draft)
				m.reflow()
			}
		}
		m.job = x.ID
		return m, receive(m.events)
	case outcome:
		m.draft = ""
		m.cancel()
		m.events = nil
		if x.err != nil {
			if x.job.ID != "" {
				m.add("Job", x.job.ID)
			}
			m.add("Error", x.err.Error())
			m.input.SetValue(m.question)
		} else {
			r := x.result
			m.history = append(m.history, exchange{m.question, strings.TrimSpace(x.previous + r.Summary)})
			if len(m.history) > 6 {
				m.history = m.history[1:]
			}
			summary := strings.TrimSpace(r.Summary)
			if n := len(m.plan.batches); n > 1 {
				summary = fmt.Sprintf("Part %d of %d\n%s", n, n, summary)
			}
			m.add(m.provider, summary)
			info := x.job.ID + "  ·  " + r.Tool
			if r.Usage != nil {
				info += fmt.Sprintf("  ·  %d in / %d out", r.Usage.Input, r.Usage.Output)
			}
			m.add("Job", info)
			if r.Diff != "" {
				patch, err := proposed(r)
				if err == nil && !m.applied {
					patch, err = m.patch.merge(patch)
				}
				if err != nil {
					m.add("Error", err.Error())
				} else {
					m.patch = patch
					m.applied = false
					m.add("Patch", patch.label()+"  ·  Tests not run. /diff to inspect, /apply to review and apply.")
					if m.view.AtBottom() {
						m.openDiff()
					}
				}
			}
		}
		m.cancel = nil
		m.phase = ""
		m.job = ""
		return m, func() tea.Msg { rows, e := roster(m.ctx, m.client); return immediateRoster{rows, e} }
	case tea.MouseWheelMsg:
		if m.page == "chat" || m.page == "diff" {
			m.view, _ = m.view.Update(x)
		}
	case tea.KeyPressMsg:
		return m, m.key(x)
	default:
		if m.page == "chat" && m.confirm == "" && m.cancel == nil {
			if p, ok := msg.(tea.PasteMsg); ok {
				msg = tea.PasteMsg{Content: safe(p.Content)}
			}
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

func (m *model) key(k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	if key == "ctrl+c" {
		if m.cancel != nil {
			m.stop()
			return nil
		}
		return tea.Quit
	}
	if m.width < 42 || m.height < 16 {
		return nil
	}
	if m.page == "workers" || m.page == "files" {
		return m.choose(k)
	}
	switch key {
	case "up":
		m.view.ScrollUp(1)
		return nil
	case "down":
		m.view.ScrollDown(1)
		return nil
	case "home", "end":
		// Keep line editing shortcuts while the user is typing.
		if m.page != "chat" || m.confirm != "" || m.cancel != nil || m.input.Value() == "" {
			if key == "home" {
				m.view.GotoTop()
			} else {
				m.view.GotoBottom()
			}
			return nil
		}
	case "pgup":
		m.view.HalfPageUp()
		return nil
	case "pgdown":
		m.view.HalfPageDown()
		return nil
	}
	if m.cancel != nil {
		if key == "esc" {
			m.stop()
		}
		return nil
	}
	if m.confirm != "" {
		action := m.confirm
		switch key {
		case "esc", "n", "N":
			m.confirm = ""
			if action == "send" {
				m.reflow()
			}
			return nil
		case "y", "Y":
			m.confirm = ""
			if action == "send" {
				return m.send()
			}
			m.edit(action == "undo")
		}
		return nil
	}
	if m.page == "diff" {
		switch key {
		case "esc", "enter", "q":
			m.chat()
		case "/":
			m.chat()
			m.input.SetValue("/")
		case "a", "A":
			if !m.applied {
				m.confirm = "apply"
			}
		case "u", "U":
			if m.applied {
				m.confirm = "undo"
			}
		}
		return nil
	}
	switch key {
	case "esc":
		m.input.Reset()
	case "ctrl+d":
		if m.input.Value() == "" {
			return tea.Quit
		}
	case "tab":
		if m.mode == "review" {
			m.mode = "patch"
		} else {
			m.mode = "review"
		}
	case "enter":
		return m.command(strings.TrimSpace(m.input.Value()))
	default:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(k)
		return cmd
	}
	return nil
}

func (m *model) stop() { m.cancel(); m.phase = "cancelling" }

func (m *model) choose(k tea.KeyPressMsg) tea.Cmd {
	files := m.filtered()
	count := len(files)
	if m.page == "workers" {
		count = len(m.rows)
	}
	m.notice = ""
	switch k.String() {
	case "esc":
		if m.filter != "" {
			m.filter = ""
			m.index = 0
		} else if m.worker != "" && len(m.paths) > 0 {
			m.chat()
		} else if m.page == "files" {
			m.page = "workers"
			m.index = 0
		} else {
			return tea.Quit
		}
	case "up":
		m.index = max(0, m.index-1)
	case "down":
		m.index = min(max(0, count-1), m.index+1)
	case "pgup":
		m.index = max(0, m.index-max(1, m.height-12))
	case "pgdown":
		m.index = min(max(0, count-1), m.index+max(1, m.height-12))
	case "enter":
		if m.page == "workers" {
			m.pickWorker()
			return nil
		}
		if !m.toggled && len(files) == 0 {
			m.notice = "No matching files."
			return nil
		}
		if !m.toggled && len(files) > 0 {
			m.marked = map[string]bool{}
			m.toggle(files[m.index])
		}
		if len(m.marked) == 0 {
			m.notice = "Choose a folder or file first."
			return nil
		}
		var paths []string
		for _, file := range m.work.files {
			if m.marked[file] {
				paths = append(paths, file)
			}
		}
		if !slices.Equal(m.paths, paths) {
			m.clearContext()
		}
		m.paths = paths
		m.chat()
	case "space", " ":
		if m.page == "files" && len(files) > 0 {
			m.toggle(files[m.index])
			m.toggled = true
		}
	case "backspace":
		if m.filter != "" {
			r := []rune(m.filter)
			m.filter = string(r[:len(r)-1])
			m.index = 0
		}
	case "ctrl+u":
		m.toggled = false
		m.index = 0
		m.filter = ""
		m.marked = map[string]bool{}
	default:
		if m.page == "files" && len(m.filter) < 128 && k.Text != "" {
			m.filter += safe(k.Text)
			m.index = 0
		}
	}
	return nil
}

func (m *model) clearContext() {
	m.history = nil
	m.transcript = nil
	if !m.applied {
		m.patch = nil
	}
}

func (m *model) pickWorker() {
	if m.index >= len(m.rows) || m.offline {
		return
	}
	row := m.rows[m.index]
	if row.State != "Sharing" {
		m.notice = row.Owner + " is unavailable · " + row.Reason
		return
	}
	if row.Owner != m.worker || row.Provider != m.provider {
		m.clearContext()
	}
	m.worker = row.Owner
	m.provider = row.Provider
	if len(m.paths) == 0 {
		m.files()
	} else {
		m.chat()
	}
}

func (m *model) files() {
	m.page = "files"
	m.choices = m.work.choices()
	m.toggled = false
	m.index = 0
	m.filter = ""
	m.notice = ""
	m.marked = map[string]bool{}
	for _, p := range m.paths {
		m.marked[p] = true
	}
}

func (m *model) chat() {
	m.page = "chat"
	m.notice = ""
	m.filter = ""
	m.reflow()
}

func (m *model) command(text string) tea.Cmd {
	if text == "" {
		return nil
	}
	if strings.HasPrefix(text, "/") {
		name, arg, _ := strings.Cut(text, " ")
		arg = strings.TrimSpace(arg)
		m.input.Reset()
		switch name {
		case "/exit", "/quit":
			return tea.Quit
		case "/clear":
			m.clearContext()
			m.reflow()
		case "/workers", "/switch":
			m.page = "workers"
			m.index = 0
			for i, r := range m.rows {
				if r.Owner == m.worker {
					m.index = i
				}
			}
		case "/files", "/path", "/folder":
			if name == "/folder" && arg == "" {
				arg = "."
			}
			if arg == "" {
				m.files()
				break
			}
			paths, e := m.work.resolve(strings.Fields(arg))
			if e != nil {
				m.add("Error", e.Error())
				break
			}
			if !slices.Equal(m.paths, paths) {
				m.clearContext()
			}
			m.paths = paths
			m.chat()
		case "/status":
			m.add("Pool", m.worker+" · "+m.provider+" · "+m.state()+"\n"+strings.Join(m.paths, "\n"))
		case "/discard":
			if m.applied {
				m.add("Pool", "Use /undo to reverse applied edits.")
			} else {
				m.patch = nil
				m.add("Pool", "Pending proposals discarded.")
			}
		case "/diff", "/apply", "/undo":
			if m.patch == nil {
				m.add("Pool", "No patch in this session.")
				break
			}
			if name == "/apply" && m.applied || name == "/undo" && !m.applied {
				m.add("Pool", "That action is unavailable for this patch.")
				break
			}
			m.openDiff()
			if name != "/diff" {
				m.confirm = name[1:]
			}
		case "/review", "/patch":
			m.mode = name[1:]
			if arg != "" {
				m.input.SetValue(arg)
				return m.ask(arg)
			}
		case "/help":
			m.add("Commands", helpText)
		default:
			m.add("Error", "Unknown command. Type /help for shortcuts.")
		}
		return nil
	}
	return m.ask(text)
}

func (m *model) ask(question string) tea.Cmd {
	if m.offline {
		m.add("Error", "Pool unreachable. Waiting for a new roster.")
		return nil
	}
	if e := available(m.rows, m.worker, m.provider); e != nil {
		m.add("Error", e.Error())
		return nil
	}
	m.question = question
	m.phase = "checking files"
	m.start = time.Now()
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel = cancel
	w, paths, provider, mode := m.work, m.paths, m.provider, m.mode
	return func() tea.Msg { return w.prepare(ctx, paths, provider, mode) }
}

func receive(events <-chan tea.Msg) tea.Cmd { return func() tea.Msg { return <-events } }

func (m *model) send() tea.Cmd {
	m.input.Reset()
	m.add("You", m.question)
	m.phase = "validating"
	m.start = time.Now()
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel = cancel
	events := make(chan tea.Msg, 8)
	m.events = events
	t := api.Task{Repo: m.work.project, Commit: m.work.head, Paths: m.paths, Worker: m.worker, Mode: m.mode, Provider: m.provider, Prompt: prompt(m.history, m.question), Timeout: m.timeout}
	c, w, batches := m.client, m.work, m.plan.batches
	return tea.Batch(animate(), func() tea.Msg {
		go func() {
			events <- runPlan(ctx, c, w, t, batches, func(msg tea.Msg) {
				select {
				case events <- msg:
				case <-ctx.Done():
				}
			})
		}()
		return <-events
	})
}

func (m *model) edit(undo bool) {
	result, e := m.work.edit(m.ctx, m.patch, undo)
	m.chat()
	if e != nil {
		m.add("Error", e.Error())
		return
	}
	m.patch = result
	m.applied = !undo
	if undo {
		m.add("Patch", "Restored "+result.label())
	} else {
		m.add("Patch", "Applied to "+result.label()+" · unstaged. /undo to restore it.")
	}
}

func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		if r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return -1
		}
		return r
	}, s)
}
