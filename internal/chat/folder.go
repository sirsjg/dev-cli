package chat

import (
	"bufio"
	"bytes"
	"context"
	"devpool/internal/api"
	"devpool/internal/artifact"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

type blob struct {
	oid  string
	size int
}
type choice struct {
	label  string
	paths  []string
	folder bool
	size   int
}

// Build directory rows from the tracked paths only. A directory represents
// all its descendants even when the search box hides some of those files.
func (w workspace) choices() []choice {
	folders := map[string]*choice{}
	var files []choice
	for _, path := range w.files {
		rel := strings.TrimPrefix(path, w.prefix)
		size := w.blobs[path].size
		files = append(files, choice{label: rel, paths: []string{path}, size: size})
		for dir := ""; ; {
			if folders[dir] == nil {
				folders[dir] = &choice{label: dir, folder: true}
			}
			f := folders[dir]
			f.paths = append(f.paths, path)
			f.size += size
			i := strings.IndexByte(rel[len(dir):], '/')
			if i < 0 {
				break
			}
			dir = rel[:len(dir)+i+1]
		}
	}
	if len(files) == 0 {
		return nil
	}
	keys := make([]string, 0, len(folders))
	for dir := range folders {
		keys = append(keys, dir)
	}
	slices.Sort(keys)
	folders[""].label = "./  Current folder"
	rows := make([]choice, 0, len(keys)+len(files))
	for _, dir := range keys {
		rows = append(rows, *folders[dir])
	}
	return append(rows, files...)
}

func (m *model) filtered() []choice {
	if m.page != "files" {
		return nil
	}
	if m.filter == "" {
		return m.choices
	}
	var matches []choice
	needle := strings.ToLower(m.filter)
	for _, row := range m.choices {
		if strings.Contains(strings.ToLower(row.label), needle) {
			matches = append(matches, row)
		}
	}
	return matches
}

func (m *model) markedCount(row choice) int {
	n := 0
	for _, p := range row.paths {
		if m.marked[p] {
			n++
		}
	}
	return n
}

func (m *model) toggle(row choice) {
	remove := m.markedCount(row) == len(row.paths)
	for _, p := range row.paths {
		if remove {
			delete(m.marked, p)
		} else {
			m.marked[p] = true
		}
	}
}

func sizeLabel(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f KiB", float64(n)/1024)
}

type requestPlan struct {
	batches     [][]string
	excluded    []string
	count, size int
	err         error
}

// Inspect only the selected committed blobs in one Git process. Never put
// excluded content in the prompt or ask the broker to send it to a worker.
func (w workspace) prepare(ctx context.Context, paths []string, provider, mode string) (plan requestPlan) {
	if len(paths) > 2000 {
		plan.err = errors.New("Select a smaller folder (maximum 2,000 files).")
		return
	}
	limit := 64 << 10
	if provider == "fake" {
		limit = 20 << 20
	}
	var input strings.Builder
	var candidates []string
	total := 0
	for _, p := range paths {
		b, ok := w.blobs[p]
		if !ok {
			plan.err = errors.New("Reopen the workspace to refresh tracked files.")
			return
		}
		if b.size > limit {
			plan.excluded = append(plan.excluded, p+" · over "+sizeLabel(limit))
			continue
		}
		total += b.size
		if total > 20<<20 {
			plan.err = errors.New("Select a smaller folder (maximum 20 MiB).")
			return
		}
		candidates = append(candidates, p)
		fmt.Fprintln(&input, b.oid)
	}
	cmd := exec.CommandContext(ctx, "git", "--no-replace-objects", "cat-file", "--batch")
	cmd.Dir = w.root
	cmd.Stdin = strings.NewReader(input.String())
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_LAZY_FETCH=1"}
	pipe, e := cmd.StdoutPipe()
	if e != nil {
		plan.err = e
		return
	}
	if e = cmd.Start(); e != nil {
		plan.err = e
		return
	}
	defer func() {
		pipe.Close()
		if err := cmd.Wait(); err != nil && plan.err == nil {
			plan.err = err
		}
	}()
	reader := bufio.NewReader(pipe)
	var batch []string
	bytesInBatch, pathBytes := 0, 0
	for _, p := range candidates {
		b := w.blobs[p]
		header, e := reader.ReadString('\n')
		if e != nil || header != fmt.Sprintf("%s blob %d\n", b.oid, b.size) {
			plan.err = errors.New("Could not verify Git blob metadata.")
			return
		}
		data := make([]byte, b.size+1)
		if _, e = io.ReadFull(reader, data); e != nil || data[b.size] != '\n' {
			plan.err = errors.New("Could not read tracked file.")
			return
		}
		data = data[:b.size]
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			plan.excluded = append(plan.excluded, p+" · binary")
			continue
		}
		if artifact.Sensitive(string(data)) {
			plan.excluded = append(plan.excluded, p+" · possible secret or email")
			continue
		}
		// Leave room for the 16 KiB prompt in the 64 KiB HTTP control body.
		if len(batch) > 0 && (bytesInBatch+b.size > limit || pathBytes+len(p)+3 > 44<<10) {
			plan.batches = append(plan.batches, batch)
			batch = nil
			bytesInBatch = 0
			pathBytes = 0
		}
		batch = append(batch, p)
		pathBytes += len(p) + 3
		bytesInBatch += b.size
		plan.count++
		plan.size += b.size
	}
	if len(batch) > 0 {
		plan.batches = append(plan.batches, batch)
	}
	if len(plan.batches) == 0 {
		plan.err = errors.New("No eligible files. Check the exclusions or change /files.")
	}
	if mode == "patch" && len(plan.batches) > 1 {
		plan.err = fmt.Errorf("Patch context must fit one job (%s). Use /review for the full folder or narrow /files.", sizeLabel(limit))
	}
	return
}

type partial struct {
	index, total int
	out          outcome
}

// Each part is an independent, verified job. Never retry a submitted part
// or silently send previous partial results along with the next request.
func runPlan(ctx context.Context, c api.Client, w workspace, t api.Task, batches [][]string, emit func(tea.Msg)) outcome {
	var previous strings.Builder
	for i, paths := range batches {
		if ctx.Err() != nil {
			return outcome{err: ctx.Err()}
		}
		t.Paths = paths
		label := ""
		if len(batches) > 1 {
			label = fmt.Sprintf("Part %d/%d · ", i+1, len(batches))
		}
		out := runTurn(ctx, c, w, t, func(p progress) {
			p.State = label + p.State
			emit(p)
		})
		if out.err != nil {
			if i > 0 {
				out.err = fmt.Errorf("Completed %d of %d jobs. %w", i, len(batches), out.err)
			}
			return out
		}
		if i+1 == len(batches) {
			out.previous = previous.String()
			return out
		}
		emit(partial{i + 1, len(batches), out})
		if previous.Len() < 16384 {
			previous.WriteString(out.result.Summary + "\n")
		}
	}
	return outcome{err: errors.New("No files selected.")}
}
