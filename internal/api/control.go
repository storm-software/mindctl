package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/storm-software/mindctl/internal/a2a"
	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/control"
)

const (
	// maxControlBody admits the attachments of a message.
	maxControlBody = 32 << 20
	streamPing     = 20 * time.Second
	// maxStream ends event streams now and then, so that a client whose
	// access was revoked or has expired must authenticate again.
	maxStream = 15 * time.Minute
)

var errControlDisabled = &control.Error{NotFound: true, Message: "harness control is off; set management.control.enabled and restart"}

var errA2ADisabled = &control.Error{NotFound: true, Message: "A2A is off; set management.control.a2a.enabled and restart"}

// serveControl answers /v8/management/control/. Everything here can run
// commands on this machine, through an agent or directly.
func (m *Management) serveControl(w http.ResponseWriter, r *http.Request, parts []string) {
	if m.Control == nil {
		WriteError(w, errControlDisabled)
		return
	}
	if len(parts) > 2 && parts[0] == "on" {
		m.forward(w, r, parts[1], parts[2:])
		return
	}
	if len(parts) == 1 && parts[0] == "events" && r.Method == http.MethodGet {
		m.controlEvents(w, r)
		return
	}
	if len(parts) == 1 && parts[0] == "a2a" {
		if !m.Config.Management.Control.A2A.Enabled {
			WriteError(w, errA2ADisabled)
			return
		}
		a2a.Handler(m.Control.A2A("", a2aURL(r))).ServeHTTP(w, r)
		return
	}
	if len(parts) == 1 && parts[0] == agentRoute && relayed(r) {
		m.serveRemoteAgent(w, r)
		return
	}
	var result any
	var err error
	switch r.Method {
	case http.MethodGet:
		result, err = m.readControl(r, parts)
	case http.MethodPost:
		result, err = m.changeControl(w, r, parts)
	default:
		err = ErrMethodNotAllowed
	}
	switch {
	case err != nil:
		WriteError(w, err)
	case result == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}

var errNoRoute = &control.Error{NotFound: true, Message: "unknown control operation"}

func (m *Management) readControl(r *http.Request, parts []string) (any, error) {
	query := r.URL.Query()
	switch {
	case len(parts) == 1 && parts[0] == "devices":
		return map[string]any{"devices": m.Control.Devices()}, nil
	case len(parts) == 1 && parts[0] == "workers":
		threads, err := m.Control.Workers("")
		return map[string]any{"threads": threads}, err
	case len(parts) == 2 && parts[0] == "workers":
		return m.Control.Worker("", parts[1])
	case len(parts) == 1 && parts[0] == "tools":
		return map[string]any{"tools": m.Control.Tools()}, nil
	case len(parts) == 1 && parts[0] == "harnesses":
		return map[string]any{"harnesses": m.Control.Harnesses(query.Has("refresh"))}, nil
	case len(parts) == 1 && parts[0] == "accounts":
		accounts, err := m.Control.UsageAccounts(r.Context())
		return map[string]any{"accounts": accounts}, err
	case len(parts) == 1 && parts[0] == "folders":
		return m.Control.Folders(query.Get("path"))
	case len(parts) == 1 && parts[0] == "search":
		matches, err := m.Control.Search(r.Context(), query.Get("q"))
		return map[string]any{"matches": matches}, err
	case len(parts) == 3 && parts[0] == "projects" && parts[2] == "branches":
		branches, err := m.Control.Branches(parts[1], query.Get("repo"))
		return map[string]any{"branches": branches}, err
	case len(parts) == 3 && parts[0] == "projects" && parts[2] == "files":
		files, err := m.Control.ProjectFiles(parts[1], query.Get("q"))
		return map[string]any{"files": files}, err
	case len(parts) == 3 && parts[0] == "projects" && parts[2] == "commands":
		commands, err := m.Control.Commands(parts[1], query.Get("harness"))
		return map[string]any{"commands": commands}, err
	case len(parts) == 3 && parts[0] == "threads" && parts[2] == "files":
		files, err := m.Control.Files(parts[1], query.Get("q"))
		return map[string]any{"files": files}, err
	case len(parts) == 3 && parts[0] == "threads" && parts[2] == "git":
		return m.Control.Status(parts[1])
	case len(parts) == 3 && parts[0] == "threads" && parts[2] == "pull-request":
		return m.Control.PullRequest(parts[1])
	case len(parts) == 3 && parts[0] == "threads" && parts[2] == "diff":
		turn, err := strconv.Atoi(query.Get("turn"))
		if query.Get("turn") != "" && (err != nil || turn < 1) {
			return nil, &control.Error{Message: "turn must be a positive number"}
		}
		return m.Control.Changes(parts[1], turn, query.Has("branch"))
	}
	return nil, errNoRoute
}

func (m *Management) changeControl(w http.ResponseWriter, r *http.Request, parts []string) (any, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxControlBody))
	if err != nil {
		return nil, ErrBodyTooLarge
	}
	decode := func(value any) error {
		if json.Unmarshal(body, value) != nil {
			return &control.Error{Message: "the request body is not valid JSON"}
		}
		return nil
	}
	action := ""
	switch {
	case len(parts) == 1 && parts[0] == "projects":
		var request struct{ Path, Name string }
		if err := decode(&request); err != nil {
			return nil, err
		}
		return m.Control.AddProject(request.Path, request.Name)
	case len(parts) == 1 && parts[0] == "settings" && m.Sync != nil:
		status, err := m.Sync(bytes.NewReader(body))
		if err != nil {
			return nil, &control.Error{Message: err.Error()}
		}
		return status, nil
	case len(parts) == 1 && parts[0] == "threads":
		var request control.NewThread
		if err := decode(&request); err != nil {
			return nil, err
		}
		return m.Control.CreateThread(request)
	case parts[0] == "schedules" && (len(parts) == 1 || len(parts) == 2 && parts[1] == "preview"):
		var request control.Schedule
		if err := decode(&request); err != nil {
			return nil, err
		}
		if len(request.Automations) > 0 {
			// A condition this version does not know must not be dropped.
			strict := json.NewDecoder(bytes.NewReader(body))
			strict.DisallowUnknownFields()
			if err := strict.Decode(new(control.Schedule)); err != nil {
				return nil, &control.Error{Message: "the scheduled task has a field that this version of mindctl does not know"}
			}
		}
		if len(parts) == 2 {
			return m.Control.PreviewSchedule(r.Context(), request)
		}
		return m.Control.SaveSchedule(request)
	case len(parts) == 1 && parts[0] == "workers":
		var request control.NewWorker
		if err := decode(&request); err != nil {
			return nil, err
		}
		return m.Control.StartWorker("", request)
	case len(parts) == 2 && parts[0] == "devices" && parts[1] == "pair":
		return m.Control.StartPairing(), nil
	case len(parts) == 2 && parts[0] == "devices" && parts[1] == "ssh":
		var request control.NewServer
		if err := decode(&request); err != nil {
			return nil, err
		}
		if request.Router != "" {
			if request.Router, err = config.ParseRouter(request.Router); err != nil {
				return nil, &control.Error{Message: err.Error()}
			}
		}
		// Not the request's context: a closed browser tab must not leave a
		// server half set up.
		return m.Control.AddServer(context.WithoutCancel(r.Context()), request)
	case len(parts) == 2:
	case len(parts) == 3:
		action = parts[2]
	default:
		return nil, errNoRoute
	}
	id := parts[1]
	switch parts[0] + "/" + action {
	case "projects/":
		var request struct{ Name string }
		if err := decode(&request); err != nil {
			return nil, err
		}
		return nil, m.Control.RenameProject(id, request.Name)
	case "projects/delete", "threads/delete":
		var request struct{ Force bool }
		if err := decode(&request); err != nil {
			return nil, err
		}
		if parts[0] == "projects" {
			return nil, m.Control.DeleteProject(id, request.Force)
		}
		return nil, m.Control.DeleteThread(id, request.Force)
	case "threads/":
		var request control.Changes
		if err := decode(&request); err != nil {
			return nil, err
		}
		return nil, m.Control.UpdateThread(id, request)
	case "threads/messages":
		var request struct {
			control.Message
			Steer bool
		}
		if err := decode(&request); err != nil {
			return nil, err
		}
		_, err := m.Control.Send(id, request.Message, request.Steer)
		return nil, err
	case "threads/queue":
		var request struct{ Action, ID, Text string }
		if err := decode(&request); err != nil {
			return nil, err
		}
		return nil, m.Control.Queue(id, request.Action, request.ID, request.Text)
	case "threads/answer":
		var request control.Answer
		if err := decode(&request); err != nil {
			return nil, err
		}
		return nil, m.Control.Answer(id, request)
	case "threads/interrupt":
		return nil, m.Control.Interrupt(id)
	case "threads/stop":
		return nil, m.Control.Stop(id)
	case "threads/rewind":
		var request struct {
			ItemID string
			Files  bool
		}
		if err := decode(&request); err != nil {
			return nil, err
		}
		return m.Control.Rewind(id, request.ItemID, request.Files)
	case "threads/retry":
		var request struct {
			ItemID string
			Text   *string
		}
		if err := decode(&request); err != nil {
			return nil, err
		}
		return nil, m.Control.Retry(id, request.ItemID, request.Text)
	case "threads/fork":
		var request struct{ ItemID string }
		if err := decode(&request); err != nil {
			return nil, err
		}
		return m.Control.ForkThread(id, request.ItemID)
	case "threads/terminal":
		var request struct{ Input string }
		if err := decode(&request); err != nil {
			return nil, err
		}
		return nil, m.Control.Terminal(id, request.Input)
	case "threads/tty":
		var request struct {
			Action, Input, Viewer string
			Cols, Rows            int
		}
		if err := decode(&request); err != nil {
			return nil, err
		}
		switch {
		case request.Action == "open":
			return nil, m.Control.OpenTTY(id, "")
		case request.Action == "close":
			return nil, m.Control.CloseTTY(id)
		case request.Action != "":
			return nil, &control.Error{Message: "action must be open or close"}
		case request.Viewer != "":
			return nil, m.Control.ResizeTTY(id, request.Viewer, request.Cols, request.Rows)
		}
		return nil, m.Control.TypeTTY(id, request.Input)
	case "threads/race":
		var request struct{ Harness string }
		if err := decode(&request); err != nil {
			return nil, err
		}
		return m.Control.Race(id, request.Harness)
	case "threads/feedback":
		var request struct{ Kind string }
		if err := decode(&request); err != nil {
			return nil, err
		}
		return nil, m.Control.Feedback(id, request.Kind)
	case "schedules/run":
		var request struct {
			AutomationID string
			Account      *control.AccountRef
		}
		if len(body) > 0 {
			if err := decode(&request); err != nil {
				return nil, err
			}
		}
		if request.AutomationID != "" {
			return m.Control.RunAutomation(id, request.AutomationID, request.Account)
		}
		return m.Control.RunSchedule(id)
	case "schedules/delete":
		return nil, m.Control.DeleteSchedule(id)
	case "devices/":
		var request control.DeviceChanges
		if err := decode(&request); err != nil {
			return nil, err
		}
		return nil, m.Control.UpdateDevice(id, request)
	case "devices/delete":
		return nil, m.Control.DeleteDevice(id)
	case "threads/git":
		var request control.GitAction
		if err := decode(&request); err != nil {
			return nil, err
		}
		return m.Control.Git(id, request)
	}
	return nil, errNoRoute
}

// controlEvents streams a snapshot and then every change as server-sent
// events. Clients read it with fetch, because an EventSource cannot send the
// Authorization header. The changes of paired machines arrive in the same
// stream, each wrapped with its machine's ID, because browsers allow only a
// few connections to a server that speaks HTTP/1.1.
func (m *Management) controlEvents(w http.ResponseWriter, r *http.Request) {
	thread, device := r.URL.Query().Get("thread"), r.URL.Query().Get("device")
	local := thread
	if device != "" && device != control.LocalDevice {
		local = ""
	}
	subscription, err := m.Control.Subscribe(local)
	if err != nil {
		WriteError(w, err)
		return
	}
	defer m.Control.Unsubscribe(subscription)
	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	remote := make(chan []byte)
	if !relayed(r) {
		go m.followDevices(ctx, device, thread, remote)
	}
	ping, end := time.NewTicker(streamPing), time.NewTimer(maxStream)
	defer ping.Stop()
	defer end.Stop()
	for {
		select {
		case message, ok := <-subscription.C:
			if !ok {
				return
			}
			_, err = fmt.Fprintf(w, "data: %s\n\n", message)
		case message := <-remote:
			_, err = fmt.Fprintf(w, "data: %s\n\n", message)
		case <-ping.C:
			_, err = io.WriteString(w, ": ping\n\n")
		case <-end.C:
			return
		case <-ctx.Done():
			return
		}
		if err != nil || controller.Flush() != nil {
			return
		}
	}
}
