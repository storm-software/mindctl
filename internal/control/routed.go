package control

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/storm-software/mindctl/internal/inference"
)

// SourceRouter marks a thread that follows a conversation another program has
// through this router. That program owns it, so here it can only be read.
const SourceRouter = "router"

const (
	// routedQuiet is how long a conversation may be silent before it no longer
	// counts as working: a program that was closed does not say so.
	routedQuiet = 15 * time.Minute
	// routedAnswer is the same while the model is answering.
	routedAnswer = time.Hour
	// routedSettle is how long after its last message it is out of the way.
	routedSettle = 24 * time.Hour
	routedTidy   = time.Minute
)

var (
	errRouted   = fail("this conversation runs in another program; fork the thread to continue it here")
	errNoFolder = fail("the folder of this conversation is not on this machine")
)

// Observe adds a request to the thread of its conversation, in the background.
// Unless routed conversations are shown, that is only a thread of mindctl's own
// whose terminal is open.
// ponytail: drops exchanges when the queue is full. Every request repeats its
// conversation, so the next one brings what was missed.
func (m *Manager) Observe(exchange inference.Exchange) {
	if exchange.Request.Client.Side {
		return
	}
	if !m.showRouted {
		m.mu.Lock()
		own := m.inTTY(exchange.Request.Client.Session)
		m.mu.Unlock()
		if own == nil {
			return
		}
	}
	select {
	case m.exchanges <- exchange:
	default:
	}
}

func (m *Manager) followRouted() {
	for {
		select {
		case <-m.stop:
			return
		case exchange := <-m.exchanges:
			if err := m.trackExchange(exchange); err != nil {
				m.log.Debug("control.routed.failed", "error", err.Error())
			}
		}
	}
}

// owned refuses to act on a conversation that another program owns.
func (m *Manager) owned(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.threads[id]; t != nil && t.Source == SourceRouter {
		return errRouted
	}
	return nil
}

// entry is a visible part of a conversation. Its ID follows from what it says,
// so that the same part is recognized in the next request.
type entry struct {
	Item
	model  bool // the model said it in an earlier response
	output bool // the result of a tool, for the item with this ID
	alone  bool // its request does not repeat the conversation
}

// conversationOf returns what a user would see of a request and its result.
func conversationOf(exchange inference.Exchange) []entry {
	client, items := exchange.Request.Client, exchange.Request.Input
	answered := len(items)
	if exchange.Result != nil {
		items = append(slices.Clone(items), exchange.Result.Output...)
	}
	entries, seen, prefix := []entry{}, map[string]int{}, ""
	if exchange.Request.PreviousResponseID != "" {
		prefix = exchange.ResponseID // It repeats nothing, so all of it is new.
	}
	add := func(kind, text string, files []File, model bool) {
		sum := sha256.Sum256([]byte(kind + "\x00" + text))
		digest := hex.EncodeToString(sum[:8])
		if prefix == "" {
			// A conversation that starts differently was compacted or cleared.
			prefix = client.Agent + digest
		}
		seen[digest]++
		id := prefix + ":" + digest + ":" + strconv.Itoa(seen[digest])
		entries = append(entries, entry{Item: Item{ID: id, Kind: kind, Status: itemDone, Text: clip(text), Files: files}, model: model})
	}
	var images []File
	local, skill := false, false // Whether a command and the text of a skill come next.
	for index, item := range items {
		if len(item.ImageURL) > 0 && item.Role == "user" {
			images = append(images, File{Name: "image", Type: "image"}) // Its content is not kept.
		}
		model := index < answered
		switch {
		case item.Type == "agent_message":
			// Codex gives a subagent its task, which is encrypted, in a message.
			if client.Agent != "" {
				add("user", path.Base(item.Recipient), nil, false)
			}
		case strings.HasSuffix(item.Type, "_call_output"):
			entries = append(entries, entry{Item: Item{ID: "tool:" + item.CallID, Status: itemDone, Output: clip(outputText(item.Output))}, output: true})
		case strings.HasSuffix(item.Type, "_call") && item.CallID != "":
			entries = append(entries, entry{Item: toolItem(item), model: model})
		case item.Type == "reasoning":
			if text := summaryText(item); !model && text != "" {
				add("reasoning", text, nil, model)
			}
		case item.Role == "assistant":
			if text := strings.TrimSpace(messageText(item)); text != "" {
				add("assistant", text, nil, model)
			}
		case item.Role == "user", item.Role == "system" && typedMeanwhile.MatchString(messageText(item)):
			said := messageText(item)
			if slices.ContainsFunc(summaries, func(start string) bool { return strings.HasPrefix(said, start) }) {
				prefix, seen = "", map[string]int{} // What was said before may be said again.
				add("notice", said, nil, false)
				entries[len(entries)-1].Text = "The conversation was compacted."
				continue
			}
			text, command := typed(said), strings.Contains(said, "<command-name>")
			switch {
			case strings.Contains(said, "<local-command-caveat>"):
				local = !command
				text = ""
			case command && local: // One that the program ran itself, such as /compact.
				local, text = false, ""
			case command:
				skill = true
			case skill && text != "":
				skill, text = false, ""
			}
			// An image is an item of its own, beside the text it came with.
			if text != "" || len(images) > 0 && (index == len(items)-1 || items[index+1].Role != "user") {
				add("user", text, images, false)
				images = nil
			}
		}
	}
	for index := range entries {
		entries[index].alone = exchange.Request.PreviousResponseID != ""
	}
	return entries
}

func messageText(item inference.Item) string {
	if item.Text != "" {
		return item.Text
	}
	texts := []string{}
	for _, part := range item.Content {
		if part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func summaryText(item inference.Item) string {
	var parts []struct{ Text string }
	_ = json.Unmarshal(item.Summary, &parts)
	texts := []string{}
	for _, part := range parts {
		texts = append(texts, part.Text)
	}
	return strings.TrimSpace(firstNonEmpty(strings.Join(texts, "\n\n"), item.Text))
}

func outputText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct{ Type, Text string }
	if json.Unmarshal(raw, &parts) != nil {
		return compactJSON(raw)
	}
	texts := []string{}
	for _, part := range parts {
		texts = append(texts, firstNonEmpty(part.Text, "["+part.Type+"]"))
	}
	return strings.Join(texts, "\n")
}

func toolItem(call inference.Item) Item {
	item := Item{ID: "tool:" + call.CallID, Kind: "tool", Status: itemRunning, Tool: firstNonEmpty(call.Name, call.Type)}
	var shell struct{ Cmd string }
	raw := call.Arguments
	var encoded string
	if json.Unmarshal(raw, &encoded) == nil { // The Responses API sends arguments as a string.
		raw = json.RawMessage(encoded)
	}
	switch {
	case call.Input != "":
		item.Title, item.Input = firstLine(call.Input), call.Input
	case json.Unmarshal(raw, &shell) == nil && shell.Cmd != "":
		item.Tool, item.Title, item.Input = "Shell", firstLine(shell.Cmd), shell.Cmd
	default:
		item.Title, item.Input = claudeTitle(item.Tool, raw), claudeInput(item.Tool, raw)
	}
	item.Title, item.Input = clip(item.Title), clip(item.Input)
	return item
}

var (
	// How the summary that replaces a compacted conversation starts, in Claude
	// Code and in Codex.
	summaries = []string{
		"This session is being continued from a previous conversation",
		"Another language model started to solve this problem and produced a summary",
	}
	// What programs add to a user's message for the model.
	addedText = regexp.MustCompile(`(?s)# AGENTS\.md instructions.*?</INSTRUCTIONS>|\[Request interrupted by user[^\]]*\]|` +
		`^\s*(?:Base directory for this skill|Stop hook feedback):.*|` + tagged(
		"system-reminder", "local-command-caveat", "local-command-stdout", "local-command-stderr", "command-message", "bash-stdout", "bash-stderr",
		"task-notification", "user-prompt-submit-hook", "ide_opened_file", "ide_selection",
		"environment_context", "user_instructions", "turn_aborted", "skill", "subagent_notification", "user_action",
		"user_info", "rules", "open_and_recently_viewed_files", "attached_files", "additional_data"))
	// Claude Code delivers what the user types while it works in a reminder.
	typedMeanwhile = regexp.MustCompile(`(?s)(?:<system-reminder>\s*)?The user sent a new message while you were working:\n(.*?)(?:\n\nIMPORTANT:.*?)?(?:</system-reminder>|$)`)
	slashCommand   = regexp.MustCompile(`(?s)<command-name>(.*?)</command-name>\s*(?:<command-args>(.*?)</command-args>)?`)
	// The words themselves, in a tag of their own.
	wordsTag = regexp.MustCompile(`</?(?:user_query|bash-input)>`)
)

func tagged(names ...string) string {
	patterns := make([]string, len(names))
	for index, name := range names {
		patterns[index] = "<" + name + `(?:\s[^>]*)?>.*?</` + name + ">"
	}
	return strings.Join(patterns, "|")
}

// typed returns what the user wrote of a message.
func typed(text string) string {
	text = typedMeanwhile.ReplaceAllString(text, "$1")
	text = addedText.ReplaceAllString(text, "")
	text = wordsTag.ReplaceAllString(text, "")
	text = slashCommand.ReplaceAllString(text, "$1 $2")
	return strings.TrimSpace(text)
}

// routedKey names the conversation of a request. A program that does not say
// which one it is about is recognized by how its conversation starts.
func routedKey(exchange inference.Exchange, entries []entry) string {
	if session := exchange.Request.Client.Session; session != "" {
		return session
	}
	if len(entries) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(exchange.ClientID + "\x00" + entries[0].Text))
	return "start:" + hex.EncodeToString(sum[:16])
}

// trackExchange brings the thread of a conversation up to date with an exchange.
func (m *Manager) trackExchange(exchange inference.Exchange) error {
	client, entries := exchange.Request.Client, conversationOf(exchange)
	key := routedKey(exchange, entries)
	m.mu.Lock()
	if client.Session == "" && exchange.Request.PreviousResponseID != "" {
		key = firstNonEmpty(m.continued[exchange.ConversationID], "conversation:"+exchange.ConversationID)
	}
	t := m.routed[key]
	own := m.inTTY(client.Session)
	if own != nil {
		t = own
	}
	if key == "" || m.closed || own == nil && m.harnessOwns(client.Session) {
		m.mu.Unlock()
		return nil
	}
	again := t != nil && client.Session == "" && exchange.Request.PreviousResponseID == "" && !exchange.Done &&
		t.Status == StatusIdle && t.Turn > 0 && t.Error == "" && !slices.ContainsFunc(entries, func(e entry) bool { return e.model })
	if again {
		t = nil // The same first words start another conversation.
	}
	unplaced := t == nil || t.Cwd == ""
	m.mu.Unlock()

	folder, project := "", Project{}
	if unplaced {
		if folder = sessionFolder(client.App, client.Session); folder != "" {
			var err error
			if project, err = m.projectOf(folder); err != nil {
				m.log.Debug("control.routed.no_project", "error", err.Error())
				folder = ""
			}
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	if own != nil && own.tty == nil {
		return nil // Closed meanwhile.
	}
	if t != nil && m.threads[t.ID] != t {
		t = nil // Deleted meanwhile.
	}
	if t == nil {
		if len(entries) == 0 {
			return nil
		}
		now := time.Now().UTC()
		t = &thread{loaded: true, byID: map[string]*Item{}, Thread: Thread{
			ID: rand.Text(), Source: SourceRouter, Session: key, Status: StatusIdle, Queue: []Message{}, Requests: []Request{}, Todos: []Todo{},
			Settings: Settings{Harness: firstNonEmpty(client.App, "api"), Permission: Supervised}, CreatedAt: now, UpdatedAt: now,
		}}
		m.threads[t.ID], m.routed[key] = t, t
	}
	if err := m.loadItems(t); err != nil {
		return err
	}
	if folder != "" {
		// The program's own record of the session is here, so its harness can
		// continue a copy of it.
		t.ProjectID, t.Cwd, t.Native = project.ID, folder, client.Session
	}
	if client.Session == "" {
		if len(m.continued) > 10_000 { // Only programs that continue a response need it.
			clear(m.continued)
		}
		m.continued[exchange.ConversationID] = key
	}
	if t.flights == nil {
		t.flights = map[string]bool{}
	}
	t.lastUsed = time.Now()
	if exchange.Done {
		delete(t.flights, exchange.ResponseID)
	} else {
		t.flights[exchange.ResponseID] = true
	}
	if client.Agent != "" {
		entries = t.subagentEntries(entries)
		m.extend(t, entries, m.subagent(t, client.Agent, entries))
		m.touch(t)
		return nil
	}
	if !exchange.Done {
		t.Status, t.Error = StatusRunning, ""
	}
	if own == nil {
		t.Model = exchange.Request.Model
	}
	m.extend(t, entries, "")
	switch {
	case !exchange.Done:
	case exchange.Result == nil:
		m.rest(t)
		if exchange.Err != nil && !errors.Is(exchange.Err, context.Canceled) {
			t.Error = clip(exchange.Err.Error())
		}
	case !slices.ContainsFunc(exchange.Result.Output, func(item inference.Item) bool { return strings.HasSuffix(item.Type, "_call") }):
		m.rest(t)
	}
	m.touch(t)
	if own != nil && t.Status == StatusIdle {
		m.advanceSoon(t)
	}
	return nil
}

// inTTY returns the thread whose harness has a session in its own interface.
// Nothing but its requests says what happens there. The caller holds mu.
func (m *Manager) inTTY(session string) *thread {
	for _, t := range m.threads {
		if session != "" && t.tty != nil && t.Native == session {
			return t
		}
	}
	return nil
}

// harnessOwns reports whether a session belongs to a thread whose agent
// mindctl runs, which already shows it. The caller holds mu.
func (m *Manager) harnessOwns(session string) bool {
	if session == "" {
		return false
	}
	for _, t := range m.threads {
		if t.Source == "" && t.Native == session && !t.Fork {
			return true
		}
	}
	return false
}

// extend adds the entries that a thread does not have: those after the last
// one it does. The caller holds mu.
func (m *Manager) extend(t *thread, entries []entry, parent string) {
	finish := func(e entry) {
		// A copy of the conversation given to a subagent has other results.
		if item := t.byID[e.ID]; item != nil && item.Status == itemRunning && item.Parent == parent {
			item.Status, item.Output = itemDone, e.Output
			m.touchItem(t, item)
		}
	}
	known, answered, compacted := -1, -1, -1
	for index, e := range entries {
		if e.output {
			finish(e)
		}
		if t.byID[e.ID] != nil {
			known = index
		} else if e.Kind == "notice" {
			compacted = index
		}
		if e.model {
			answered = index
		}
	}
	// A terminal that just opened repeats what the headless session said, whose
	// items have other IDs.
	reopened := parent == "" && t.tty != nil && t.tty.fresh
	if reopened {
		t.tty.fresh = false
	}
	started := slices.ContainsFunc(t.items, func(item *Item) bool { return item.Parent == parent })
	if started && (compacted >= 0 || reopened || known < 0 && len(entries) > 0 && !entries[0].alone) {
		// What is left of a replaced history was in the thread before.
		known = max(known, answered, compacted-1)
		if compacted >= 0 && compacted <= known {
			m.addItem(t, entries[compacted].Item)
		}
	}
	for _, e := range entries[known+1:] {
		switch {
		case e.output:
			finish(e)
			continue
		case e.Kind == "user" && parent != "": // A subagent's prompt is the input of its tool.
			continue
		case e.Kind == "user" && t.wasTyped(e):
			continue
		case e.Kind == "user":
			t.Turn++
			t.Settled = false
			if t.Title == "" {
				t.Title = title(Message{Text: e.Text, Files: e.Files})
			}
		}
		item := e.Item
		item.Parent = parent
		m.addItem(t, item)
	}
}

// subagentEntries leaves out the copy of its parent's conversation that a
// subagent may start with. The caller holds mu.
func (t *thread) subagentEntries(entries []entry) []entry {
	for index := len(entries) - 1; index >= 0; index-- {
		if item := t.byID[entries[index].ID]; item != nil && item.Kind == "tool" && item.Parent == "" {
			return entries[index+1:]
		}
	}
	return entries
}

// subagent returns the item of the tool call that started a subagent, which
// is the one with its prompt or name. The caller holds mu.
func (m *Manager) subagent(t *thread, agent string, entries []entry) string {
	if parent := t.agents[agent]; parent != "" {
		return parent
	}
	if t.agents == nil {
		t.agents = map[string]string{}
	}
	id, prompt := "agent:"+agent, ""
	if len(entries) > 0 && entries[0].Kind == "user" {
		prompt = entries[0].Text
	}
	if t.byID[id] == nil {
		for index := len(t.items) - 1; index >= 0; index-- {
			item := t.items[index]
			var input struct {
				Prompt string
				Name   string `json:"task_name"`
			}
			if item.Kind != "tool" || item.Parent != "" || json.Unmarshal([]byte(item.Input), &input) != nil {
				continue
			}
			if started := strings.TrimSpace(firstNonEmpty(input.Prompt, input.Name)); started != "" && strings.Contains(prompt, started) {
				t.agents[agent] = item.ID
				return item.ID
			}
		}
		m.addItem(t, Item{ID: id, Kind: "tool", Status: itemDone, Tool: "Agent", Title: firstNonEmpty(firstLine(prompt), "Subagent"), Input: prompt})
	}
	t.agents[agent] = id
	return id
}

// rest ends the turn of a routed thread. The caller holds mu.
func (m *Manager) rest(t *thread) {
	t.Status = StatusIdle
	for index := len(t.items) - 1; index >= 0 && t.items[index].Turn == t.Turn; index-- {
		if item := t.items[index]; item.Status == itemRunning {
			item.Status = itemDone
			m.touchItem(t, item)
		}
	}
}

// dropRouted removes the routed thread of a session that turns out to be that
// of an agent mindctl runs. The caller holds mu.
func (m *Manager) dropRouted(session string) {
	if t := m.routed[session]; t != nil {
		m.forgetThread(t)
	}
}

// forgetThread removes a thread and its transcript. The caller holds mu.
func (m *Manager) forgetThread(t *thread) {
	delete(m.threads, t.ID)
	if m.routed[t.Session] == t {
		delete(m.routed, t.Session)
	}
	m.dirty[document{"thread", "", t.ID}] = true
	for key := range m.dirty {
		if key.parent == t.ID {
			delete(m.dirty, key) // Deleted with the thread.
		}
	}
	m.publish("", map[string]any{"type": "threadDeleted", "id": t.ID})
}

// tidyRouted ends turns that went silent, settles and expires old threads, and
// lets go of transcripts nobody reads.
func (m *Manager) tidyRouted(now time.Time) {
	// Held so that no transcript is on its way to the store.
	m.writing.Lock()
	defer m.writing.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	unsaved, followed := map[string]bool{}, map[string]bool{}
	for key := range m.dirty {
		unsaved[key.parent] = true
	}
	for subscription := range m.subscribers {
		followed[subscription.thread] = true
	}
	for _, t := range m.threads {
		if t.Source != SourceRouter {
			continue
		}
		silent, limit := now.Sub(t.lastUsed), routedQuiet
		if len(t.flights) > 0 {
			limit = routedAnswer
		}
		switch age := now.Sub(t.UpdatedAt); {
		case t.Status != StatusIdle && silent > limit:
			t.flights = nil
			m.rest(t)
			m.touch(t)
			continue // What this changed is not saved yet.
		case t.Status != StatusIdle || t.Pinned:
		case m.retention > 0 && age > m.retention:
			m.forgetThread(t)
			continue
		case !t.Settled && age > routedSettle:
			t.Settled = true // Not touched: it stays as old as its last message.
			m.dirty[document{"thread", "", t.ID}] = true
			m.publish("", map[string]any{"type": "thread", "thread": t.view()})
		}
		if t.loaded && t.Status == StatusIdle && silent > routedQuiet && !unsaved[t.ID] && !followed[t.ID] {
			t.items, t.byID, t.loaded = nil, map[string]*Item{}, false
		}
	}
}

var sessionID = regexp.MustCompile(`^[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// sessionFolder returns the folder a session started in, from the record that
// its program keeps on this machine, or nothing for one from elsewhere.
func sessionFolder(app, session string) string {
	if !sessionID.MatchString(session) { // It becomes part of a file pattern.
		return ""
	}
	home, _ := os.UserHomeDir()
	pattern := ""
	switch app {
	case "claude":
		pattern = filepath.Join(firstNonEmpty(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude")), "projects", "*", session+".jsonl")
	case "codex":
		pattern = filepath.Join(firstNonEmpty(os.Getenv("CODEX_HOME"), filepath.Join(home, ".codex")), "sessions", "*", "*", "*", "rollout-*-"+session+".jsonl")
	}
	files, _ := filepath.Glob(pattern)
	if len(files) == 0 {
		return ""
	}
	file, err := os.Open(files[0])
	if err != nil {
		return ""
	}
	defer file.Close()
	lines := bufio.NewReader(io.LimitReader(file, 8<<20))
	for {
		line, err := lines.ReadBytes('\n')
		var record struct {
			Cwd     string
			Payload struct{ Cwd string }
		}
		if json.Unmarshal(line, &record) == nil {
			if cwd := firstNonEmpty(record.Cwd, record.Payload.Cwd); filepath.IsAbs(cwd) {
				if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
					return ""
				}
				return filepath.Clean(cwd)
			}
		}
		if err != nil {
			return ""
		}
	}
}

// projectOf returns the project a folder is in, and adds one if there is none:
// the main checkout for a folder in a Git worktree.
func (m *Manager) projectOf(folder string) (Project, error) {
	root := folder
	source := repo{folder, m.env}
	if common := source.line("rev-parse", "--path-format=absolute", "--git-common-dir"); filepath.Base(common) == ".git" {
		root = filepath.Dir(common)
	} else if top, ok := source.top(); ok {
		root = top.dir
	}
	within := func(path, parent string) bool {
		relative, err := filepath.Rel(parent, path)
		return err == nil && filepath.IsLocal(relative)
	}
	m.mu.Lock()
	var nearest *Project
	for _, project := range m.projects {
		// A project around the repository does not count: a home folder would
		// take every one.
		if (within(folder, project.Path) && within(project.Path, root) || project.Path == root) && (nearest == nil || len(project.Path) > len(nearest.Path)) {
			nearest = project
		}
	}
	m.mu.Unlock()
	if nearest != nil {
		return *nearest, nil
	}
	return m.AddProject(root, "")
}
