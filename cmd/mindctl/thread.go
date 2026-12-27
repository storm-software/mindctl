package main

import (
	"bytes"
	"context"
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

	"github.com/storm-software/mindctl/internal/control"
)

// workerPoll is how often `thread wait` asks.
var workerPoll = 2 * time.Second

// agentCall calls the router as the agent of the thread this runs in.
func agentCall(ctx context.Context, method, path string, body, result any) error {
	base, token := os.Getenv("MINDCTL_AGENT_URL"), os.Getenv("MINDCTL_AGENT_TOKEN")
	var sent io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		sent = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, base+"/v8/agent/"+path, sent)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := (&http.Client{Timeout: 5 * time.Minute}).Do(request)
	if err != nil {
		return fmt.Errorf("reach mindctl: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		var refusal struct{ Error struct{ Message string } }
		if json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&refusal) == nil && refusal.Error.Message != "" {
			return errors.New(refusal.Error.Message)
		}
		return fmt.Errorf("mindctl answered %s", response.Status)
	}
	if result == nil || response.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(result)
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
	// An agent that mindctl started speaks for its thread. Anyone else
	// speaks to the router on this machine with its management token, about
	// every thread on the router's machine or on the device they name.
	call := func(command *cobra.Command, method, path string, body, result any) error {
		if os.Getenv("MINDCTL_AGENT_TOKEN") != "" {
			return agentCall(ctx, method, path, body, result)
		}
		if !strings.HasSuffix(path, "/messages") {
			path = "workers" + strings.TrimPrefix(path, "threads")
		}
		if device != "" {
			var listed struct{ Devices []control.DeviceView }
			if err := routerControl(ctx, command, settings, http.MethodGet, "devices", nil, &listed); err != nil {
				return err
			}
			id := ""
			for _, known := range listed.Devices {
				if known.Relay && (known.ID == device || strings.EqualFold(known.Name, device)) {
					if id != "" {
						return fmt.Errorf("several machines are called %q; give the ID from `mindctl remote list`", device)
					}
					id = known.ID
				}
			}
			if id == "" {
				return fmt.Errorf("no machine is called %q; see `mindctl remote list`", device)
			}
			path = "on/" + url.PathEscape(id) + "/" + path
		}
		return routerControl(ctx, command, settings, method, path, body, result)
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
start workers.`,
	}

	var worker control.NewWorker
	create := &cobra.Command{
		Use:   "create <prompt>",
		Short: "Start a worker with a prompt that says all it needs to know",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			worker.Prompt = arguments[0]
			var started control.Worker
			if err := call(command, http.MethodPost, "threads", worker, &started); err != nil {
				return err
			}
			printWorker(command.OutOrStdout(), started, false)
			return nil
		},
	}
	create.Flags().StringVar(&worker.Agent, "agent", "", "claude, codex, cursor or opencode (default: this thread's agent)")
	create.Flags().StringVar(&worker.Model, "model", "", "the worker's model (default: the agent's own choice)")
	create.Flags().StringVar(&worker.Name, "name", "", "a short title for the worker")
	create.Flags().StringVar(&worker.Project, "project", "", "at a terminal: the project's name, path or ID")
	create.Flags().StringArrayVar(&worker.Members, "member", nil, "at a terminal: a repository of a project that has several (repeat; default: all)")

	workers := func(command *cobra.Command, ids []string) ([]control.Worker, error) {
		if len(ids) == 0 {
			var listed struct{ Threads []control.Worker }
			err := call(command, http.MethodGet, "threads", nil, &listed)
			return listed.Threads, err
		}
		found := make([]control.Worker, len(ids))
		for index, id := range ids {
			if err := call(command, http.MethodGet, "threads/"+url.PathEscape(id), nil, &found[index]); err != nil {
				return nil, err
			}
		}
		return found, nil
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List this thread's workers",
		Args:  noArgs("unexpected arguments for thread list"),
		RunE: func(command *cobra.Command, _ []string) error {
			listed, err := workers(command, nil)
			for _, worker := range listed {
				printWorker(command.OutOrStdout(), worker, false)
			}
			return err
		},
	}

	var timeout time.Duration
	wait := &cobra.Command{
		Use:   "wait [id...]",
		Short: "Wait until the workers stop working, and print what they said",
		RunE: func(command *cobra.Command, arguments []string) error {
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			for {
				listed, err := workers(command, arguments)
				if err != nil {
					return err
				}
				working := 0
				for _, worker := range listed {
					if worker.Status == control.StatusRunning {
						working++
					}
				}
				if working == 0 {
					for _, worker := range listed {
						printWorker(command.OutOrStdout(), worker, true)
					}
					return nil
				}
				select {
				case <-ctx.Done():
					return fmt.Errorf("%d workers are still working after %s; wait again", working, timeout)
				case <-time.After(workerPoll):
				}
			}
		},
	}
	wait.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "how long to wait")

	send := &cobra.Command{
		Use:   "send <id> <message>",
		Short: "Send a worker another message",
		Args:  cobra.ExactArgs(2),
		RunE: func(command *cobra.Command, arguments []string) error {
			return call(command, http.MethodPost, "threads/"+url.PathEscape(arguments[0])+"/messages", map[string]string{"text": arguments[1]}, nil)
		},
	}

	thread.PersistentFlags().StringVar(&device, "device", "", "at a terminal: the machine's name or ID, for threads on another machine")
	thread.AddCommand(create, list, wait, send)
	return thread
}
