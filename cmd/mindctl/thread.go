package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/storm-software/mindctl/internal/a2a"
	"github.com/storm-software/mindctl/internal/control"
)

// workerPoll is how often `thread wait` asks, at a terminal.
var workerPoll = 2 * time.Second

// threadClient is how the thread commands reach threads.
type threadClient interface {
	create(worker control.NewWorker) (control.Worker, error)
	// threads returns the ones named, with what they said last. Without any
	// it lists this thread's workers, or with all every thread.
	threads(ids []string, all bool) ([]control.Worker, error)
	send(id, text string) error
	// changed returns once a thread that worked may have stopped.
	changed(ctx context.Context, id string) error
}

// terminalThreads speaks to a router with its management token, about every
// thread on the router's machine or on the device it names.
type terminalThreads struct {
	call func(method, path string, body, result any) error
}

func (t terminalThreads) create(worker control.NewWorker) (started control.Worker, err error) {
	return started, t.call(http.MethodPost, "workers", worker, &started)
}

func (t terminalThreads) threads(ids []string, _ bool) ([]control.Worker, error) {
	if len(ids) == 0 {
		var listed struct{ Threads []control.Worker }
		err := t.call(http.MethodGet, "workers", nil, &listed)
		return listed.Threads, err
	}
	found := make([]control.Worker, len(ids))
	for index, id := range ids {
		if err := t.call(http.MethodGet, "workers/"+url.PathEscape(id), nil, &found[index]); err != nil {
			return nil, err
		}
	}
	return found, nil
}

func (t terminalThreads) send(id, text string) error {
	return t.call(http.MethodPost, "threads/"+url.PathEscape(id)+"/messages", map[string]string{"text": text}, nil)
}

func (terminalThreads) changed(ctx context.Context, _ string) error { return pause(ctx, workerPoll) }

func pause(ctx context.Context, wait time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

// agentThreads speaks A2A to the router as the agent of the thread that this
// runs in. A thread is a context there, and its last task says how it is.
type agentThreads struct {
	ctx    context.Context
	client *a2a.Client
	parent string
	tasks  map[string]string // the last task seen of each thread
}

// newAgentThreads reaches the threads of the router's machine, or of the
// machine that device names.
func newAgentThreads(ctx context.Context, device string) *agentThreads {
	path := "/v8/agent/a2a"
	if device != "" {
		path = "/v8/agent/on/" + url.PathEscape(device) + "/a2a"
	}
	client := a2a.NewClient(os.Getenv("MINDCTL_AGENT_URL")+path, os.Getenv("MINDCTL_AGENT_TOKEN"))
	return &agentThreads{ctx, client, os.Getenv("MINDCTL_THREAD"), map[string]string{}}
}

func workerOf(metadata a2a.Metadata) (worker control.Worker, err error) {
	if err := json.Unmarshal(metadata["mindctl"], &worker); err != nil {
		return worker, errors.New("the router's answer does not describe a thread; update mindctl")
	}
	return worker, nil
}

func (a *agentThreads) tell(request a2a.SendMessageRequest, text string) (a2a.Task, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	defer cancel()
	request.Message.MessageID, request.Message.Role, request.Message.Parts = rand.Text(), a2a.RoleUser, []a2a.Part{a2a.TextPart(text)}
	request.Configuration.ReturnImmediately = true
	sent, err := a.client.SendMessage(ctx, request)
	switch {
	case err != nil:
		return a2a.Task{}, err
	case sent.Task == nil:
		return a2a.Task{}, errors.New("the router answered without a task")
	case sent.Task.Status.State == a2a.StateRejected:
		reason := "the router refused this"
		if message := sent.Task.Status.Message; message != nil && len(message.Parts) > 0 && message.Parts[0].Text != nil {
			reason = *message.Parts[0].Text
		}
		return a2a.Task{}, errors.New(reason)
	}
	return *sent.Task, nil
}

func (a *agentThreads) create(worker control.NewWorker) (control.Worker, error) {
	prompt := worker.Prompt
	worker.Prompt = ""
	options, err := json.Marshal(worker)
	if err != nil {
		return control.Worker{}, err
	}
	task, err := a.tell(a2a.SendMessageRequest{Metadata: a2a.Metadata{"mindctl": options}}, prompt)
	if err != nil {
		return control.Worker{}, err
	}
	return workerOf(task.Metadata)
}

func (a *agentThreads) send(id, text string) error {
	_, err := a.tell(a2a.SendMessageRequest{Message: a2a.Message{ContextID: id}}, text)
	return err
}

func (a *agentThreads) threads(ids []string, all bool) ([]control.Worker, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	defer cancel()
	found := []control.Worker{}
	one, page := 1, 100
	for _, id := range ids {
		listed, err := a.client.ListTasks(ctx, a2a.ListTasksRequest{ContextID: id, PageSize: &one, IncludeArtifacts: true})
		if err != nil {
			return nil, err
		}
		if len(listed.Tasks) == 0 {
			return nil, fmt.Errorf("there is no thread %s that you can see, or nobody wrote to it yet", id)
		}
		task := listed.Tasks[0]
		worker, err := workerOf(task.Metadata)
		if err != nil {
			return nil, err
		}
		for _, made := range task.Artifacts {
			if made.ArtifactID == "reply" && len(made.Parts) > 0 && made.Parts[0].Text != nil {
				worker.Reply = *made.Parts[0].Text
			}
		}
		a.tasks[id] = task.ID
		found = append(found, worker)
	}
	if len(ids) > 0 {
		return found, nil
	}
	seen := map[string]bool{}
	for token := ""; ; {
		listed, err := a.client.ListTasks(ctx, a2a.ListTasksRequest{PageSize: &page, PageToken: token})
		if err != nil {
			return nil, err
		}
		for _, task := range listed.Tasks {
			if seen[task.ContextID] {
				continue // The last one of a thread comes first.
			}
			seen[task.ContextID] = true
			worker, err := workerOf(task.Metadata)
			if err != nil {
				return nil, err
			}
			if all || worker.Parent == a.parent {
				a.tasks[worker.ID] = task.ID
				found = append(found, worker)
			}
		}
		if token = listed.NextPageToken; token == "" {
			return found, nil
		}
	}
}

var errChanged = errors.New("the thread changed")

func (a *agentThreads) changed(ctx context.Context, id string) error {
	err := a.client.SubscribeToTask(ctx, a.tasks[id], func(update a2a.StreamResponse) error {
		var metadata a2a.Metadata
		switch {
		case update.Task != nil:
			metadata = update.Task.Metadata
		case update.StatusUpdate != nil:
			metadata = update.StatusUpdate.Metadata
		default:
			return nil
		}
		if worker, err := workerOf(metadata); err != nil || worker.Status != control.StatusRunning {
			return errChanged
		}
		return nil
	})
	// A task that has ended cannot be followed, and the next one may be about
	// to start.
	if err == nil || errors.Is(err, errChanged) || errors.Is(err, a2a.ErrUnsupportedOperation) || errors.Is(err, a2a.ErrTaskNotFound) {
		return pause(ctx, 200*time.Millisecond)
	}
	return err
}

func printWorker(out io.Writer, worker control.Worker, reply bool) {
	fmt.Fprintf(out, "%s  %s  %s", worker.ID, worker.Status, worker.Agent)
	if worker.Branch != "" {
		fmt.Fprintf(out, "  branch %s", worker.Branch)
	}
	fmt.Fprintf(out, "  %s\n", worker.Title)
	if !reply {
		return
	}
	fmt.Fprintf(out, "  folder: %s\n", worker.Cwd)
	if worker.Error != "" {
		fmt.Fprintf(out, "  error: %s\n", worker.Error)
	}
	if worker.Reply != "" {
		fmt.Fprintf(out, "  reply:\n    %s\n", strings.ReplaceAll(strings.TrimSpace(worker.Reply), "\n", "\n    "))
	}
}

func newThreadCommand(ctx context.Context, settings *viper.Viper) *cobra.Command {
	var device string
	// deviceID finds the machine of --device, or nothing for the router's own.
	deviceID := func(command *cobra.Command) (string, error) {
		id := ""
		if device != "" {
			var listed struct{ Devices []control.DeviceView }
			if err := routerControl(ctx, command, settings, http.MethodGet, "devices", nil, &listed); err != nil {
				return "", err
			}
			for _, known := range listed.Devices {
				if known.Relay && (known.ID == device || strings.EqualFold(known.Name, device)) {
					if id != "" {
						return "", fmt.Errorf("several machines are called %q; give the ID from `mindctl remote list`", device)
					}
					id = known.ID
				}
			}
			if id == "" {
				return "", fmt.Errorf("no machine is called %q; see `mindctl remote list`", device)
			}
		}
		return id, nil
	}
	terminal := func(command *cobra.Command, method, path string, body, result any) error {
		id, err := deviceID(command)
		if err != nil {
			return err
		}
		if id != "" {
			path = "on/" + url.PathEscape(id) + "/" + path
		}
		return routerControl(ctx, command, settings, method, path, body, result)
	}
	// An agent that mindctl started speaks for its thread. Anyone else is at
	// a terminal.
	reach := func(command *cobra.Command) threadClient {
		if os.Getenv("MINDCTL_AGENT_TOKEN") != "" {
			return newAgentThreads(ctx, device)
		}
		return terminalThreads{func(method, path string, body, result any) error {
			return terminal(command, method, path, body, result)
		}}
	}

	thread := &cobra.Command{
		Use:   "thread",
		Short: "Start and follow threads from a terminal, or workers from an agent",
		Long: `At a terminal, with the router's management token: start an agent on a
project of this router or of one of its machines, and follow it.

  mindctl thread create --project app "Fix the failing login test"
  mindctl thread create --device build-server --project app --agent codex "..."
  mindctl thread list --device build-server
  mindctl thread wait <id>
  mindctl thread send <id> "Also open a pull request"
  mindctl thread attach <id>   # the agent's own interface, here and in the dashboard
  mindctl thread create --project app --attach

For an agent that mindctl started: hand parts of the task to workers.

A worker is a thread of its own with its own agent. It works in the same
project with the same permissions, in its own Git worktree on a new branch
that starts from this thread's branch, so workers do not disturb each other
or you. Commit what a worker needs before you start it: it does not see
uncommitted changes.

  mindctl thread create "Add tests for the parser in src/parse"
  mindctl thread create --agent codex --name api "Implement the API in ..."
  mindctl thread wait        # until no worker is working; prints their replies
  mindctl thread send <id> "Also cover empty input"
  mindctl thread list

A worker that is "waiting" needs an approval or an answer from the user in
the dashboard. When workers are done, review their branches and merge them
into yours with git. Up to 8 workers work at a time, and a worker cannot
start workers.

If the router has management.control.a2a enabled, you also reach the other
threads on this machine, which the user or another agent started:

  mindctl thread list --all
  mindctl thread wait <id>
  mindctl thread send <id> "The API you wait for is on branch ..."

Your message is a new turn there, and its transcript names your thread. A
thread takes up to 30 messages from agents in an hour. Conversations that
other programs have through the router can only be read.

With management.control.a2a.devices, all of this also works on the machines
that are paired with the router. A worker there is in a project of that
machine, and does not see your branch:

  mindctl thread create --device build-server --project app "Run the tests on ..."
  mindctl thread wait --device build-server
  mindctl thread list --device build-server --all`,
	}

	var worker control.NewWorker
	attach := func(command *cobra.Command, id string, interrupt bool) error {
		if os.Getenv("MINDCTL_AGENT_TOKEN") != "" {
			return errors.New("an agent cannot attach to a thread; use `mindctl thread send`")
		}
		machine, err := deviceID(command)
		if err != nil {
			return err
		}
		base := ""
		if machine != "" {
			base = "on/" + url.PathEscape(machine) + "/"
		}
		viewer := &ttyViewer{thread: id, device: machine, out: command.OutOrStdout(), notes: command.ErrOrStderr(),
			call: func(ctx context.Context, method, path string, body, result any) error {
				return routerControl(ctx, command, settings, method, base+path, body, result)
			},
			stream: func(ctx context.Context, path string) (io.ReadCloser, error) {
				response, err := routerRequest(ctx, command, settings, http.MethodGet, path, nil)
				if err != nil {
					return nil, err
				}
				return response.Body, nil
			}}
		return viewer.run(ctx, interrupt)
	}
	create := &cobra.Command{
		Use:   "create <prompt>",
		Short: "Start a worker with a prompt that says all it needs to know",
		Args: func(command *cobra.Command, arguments []string) error {
			if worker.Attach {
				return cobra.MaximumNArgs(1)(command, arguments)
			}
			return cobra.ExactArgs(1)(command, arguments)
		},
		RunE: func(command *cobra.Command, arguments []string) error {
			if worker.Attach {
				if err := needTerminal(); err != nil {
					return err // Before there is a thread to show.
				}
			}
			if len(arguments) > 0 {
				worker.Prompt = arguments[0]
			}
			started, err := reach(command).create(worker)
			if err != nil {
				return err
			}
			printWorker(command.OutOrStdout(), started, false)
			if worker.Attach {
				return attach(command, started.ID, false)
			}
			return nil
		},
	}
	create.Flags().BoolVar(&worker.Attach, "attach", false, "at a terminal: open it in the agent's own interface; the prompt is optional")
	create.Flags().StringVar(&worker.Agent, "agent", "", "claude, codex, cursor or opencode (default: this thread's agent)")
	create.Flags().StringVar(&worker.Model, "model", "", "the worker's model (default: the agent's own choice)")
	create.Flags().StringVar(&worker.Name, "name", "", "a short title for the worker")
	create.Flags().StringVar(&worker.Project, "project", "", "at a terminal or with --device: the project's name, path or ID")
	create.Flags().StringArrayVar(&worker.Members, "member", nil, "at a terminal or with --device: a repository of a project that has several (repeat; default: all)")

	var all bool
	list := &cobra.Command{
		Use:   "list",
		Short: "List this thread's workers",
		Args:  noArgs("unexpected arguments for thread list"),
		RunE: func(command *cobra.Command, _ []string) error {
			listed, err := reach(command).threads(nil, all)
			for _, worker := range listed {
				printWorker(command.OutOrStdout(), worker, false)
			}
			return err
		},
	}
	list.Flags().BoolVar(&all, "all", false, "for an agent: every thread it can reach, and not only its workers")

	var timeout time.Duration
	wait := &cobra.Command{
		Use:   "wait [id...]",
		Short: "Wait until the workers stop working, and print what they said",
		RunE: func(command *cobra.Command, arguments []string) error {
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			client := reach(command)
			for {
				listed, err := client.threads(arguments, false)
				if err != nil {
					return err
				}
				working, ids := []string{}, []string{}
				for _, worker := range listed {
					ids = append(ids, worker.ID)
					if worker.Status == control.StatusRunning {
						working = append(working, worker.ID)
					}
				}
				if len(working) > 0 {
					err := client.changed(ctx, working[0])
					if ctx.Err() != nil {
						return fmt.Errorf("%d workers are still working after %s; wait again", len(working), timeout)
					}
					if err != nil {
						return err
					}
					continue
				}
				if len(arguments) == 0 && len(ids) > 0 { // A list has no replies.
					if listed, err = client.threads(ids, false); err != nil {
						return err
					}
				}
				for _, worker := range listed {
					printWorker(command.OutOrStdout(), worker, true)
				}
				return nil
			}
		},
	}
	wait.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "how long to wait")

	send := &cobra.Command{
		Use:   "send <id> <message>",
		Short: "Send a worker, or another thread, a message",
		Args:  cobra.ExactArgs(2),
		RunE: func(command *cobra.Command, arguments []string) error {
			return reach(command).send(arguments[0], arguments[1])
		},
	}

	var interrupt bool
	attachment := &cobra.Command{
		Use:   "attach <id>",
		Short: "Open a thread in the agent's own interface",
		Long: `Open a thread in the agent's own interface, in this terminal. The dashboard
shows the same screen, and both can type.

Ctrl+] leaves it open and returns to your shell. Quitting the agent closes it,
and the thread goes on in the dashboard as before. While it is open, the
smallest window that shows it sets its size.

If the agent is working, this waits for it. Claude Code and Codex can do this.`,
		Args: cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			return attach(command, arguments[0], interrupt)
		},
	}
	attachment.Flags().BoolVar(&interrupt, "interrupt", false, "stop what the agent is doing instead of waiting for it")

	thread.PersistentFlags().StringVar(&device, "device", "", "the machine's name or ID, for threads on a paired machine")
	thread.AddCommand(create, list, wait, send, attachment)
	return thread
}
