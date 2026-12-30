package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/control"
)

// routerControl calls the control API of the router that runs on this
// machine, as the configuration describes it.
func routerControl(ctx context.Context, command *cobra.Command, settings *viper.Viper, method, path string, body, result any) error {
	// Setting a server up takes as long as its download.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	response, err := routerRequest(ctx, command, settings, method, path, body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if result == nil || response.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(result)
}

// routerRequest returns the response to a request that the router accepted.
// The caller closes its body.
func routerRequest(ctx context.Context, command *cobra.Command, settings *viper.Viper, method, path string, body any) (*http.Response, error) {
	configPath, err := selectedConfigPath(command, settings)
	if err != nil {
		return nil, err
	}
	// Only the router needs the secrets that its config names, such as the
	// encryption key. This environment may lack them or have others.
	cfg, err := config.Read(configPath)
	if err != nil {
		return nil, err
	}
	token := os.Getenv(cfg.Management.TokenEnv)
	if cfg.Management.TokenEnv == "" || token == "" {
		return nil, errors.New("this command needs the router's management token in the environment; with single sign-on, use the dashboard")
	}
	host, port, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("read the router's listen address: %w", err)
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	var sent io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		sent = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://"+net.JoinHostPort(host, port)+"/v8/management/control/"+path, sent)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("reach the router; is `mindctl serve` running? %w", err)
	}
	if response.StatusCode >= 300 {
		defer response.Body.Close()
		var refusal struct{ Error struct{ Message string } }
		if json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&refusal) == nil && refusal.Error.Message != "" {
			return nil, errors.New(refusal.Error.Message)
		}
		return nil, fmt.Errorf("the router answered %s", response.Status)
	}
	return response, nil
}

func newRemoteCommand(ctx context.Context, settings *viper.Viper) *cobra.Command {
	remote := &cobra.Command{
		Use:   "remote",
		Short: "Set up servers over SSH and run agents on them from the dashboard",
	}
	devices := func(command *cobra.Command) ([]control.DeviceView, error) {
		var listed struct{ Devices []control.DeviceView }
		err := routerControl(ctx, command, settings, http.MethodGet, "devices", nil, &listed)
		return listed.Devices, err
	}

	var server control.NewServer
	add := &cobra.Command{
		Use:   "add <ssh-destination>",
		Short: "Install mindctl on a server and pair it with this router",
		Long: `Install mindctl on a server over SSH, pair it with the router on this machine,
and start it there as a service. The server's projects and agents then appear
in the dashboard, where threads can commit, push and open pull requests with
the server's own Git and GitHub logins.

The router runs your ssh, so the destination can be an alias of ~/.ssh/config.
It never asks for a password: use a key or an agent, and connect once by hand
to accept a new host key.

The server connects to --router if it can reach that URL. Otherwise this
router keeps an SSH tunnel to the server open, which needs no open port on
either side.

Everyone with management access to this router can then run commands on the
server, as the user that SSH signs in.`,
		Example: "  mindctl remote add build@10.0.0.7 --name build-box\n  mindctl remote add gpu --router https://router.example.com",
		Args:    cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			server.Target = arguments[0]
			var added control.DeviceView
			if err := routerControl(ctx, command, settings, http.MethodPost, "devices/ssh", server, &added); err != nil {
				return err
			}
			_, err := fmt.Fprintf(command.OutOrStdout(), "Added %s. It appears in the dashboard under Threads within a minute.\n", added.Name)
			return err
		},
	}
	add.Flags().StringVar(&server.Name, "name", "", "what the dashboard calls the server (default: its host)")
	add.Flags().StringVar(&server.Router, "router", "", "the URL at which the server can reach this router (default: an SSH tunnel)")
	add.Flags().BoolVar(&server.Tunnel, "tunnel", false, "use the SSH tunnel even if the server can reach --router")

	list := &cobra.Command{
		Use:   "list",
		Short: "List the machines of this router",
		Args:  noArgs("unexpected arguments for remote list"),
		RunE: func(command *cobra.Command, _ []string) error {
			listed, err := devices(command)
			if err != nil {
				return err
			}
			table := tabwriter.NewWriter(command.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(table, "NAME\tSTATUS\tSSH\tID")
			for _, device := range listed {
				fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", device.Name, device.Status, device.SSH, device.ID)
			}
			return table.Flush()
		},
	}

	remove := &cobra.Command{
		Use:   "remove <name-or-id>",
		Short: "Remove a machine, and stop the service on a server that was set up over SSH",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			listed, err := devices(command)
			if err != nil {
				return err
			}
			var found []control.DeviceView
			for _, device := range listed {
				if device.Relay && (device.ID == arguments[0] || strings.EqualFold(device.Name, arguments[0])) {
					found = append(found, device)
				}
			}
			switch len(found) {
			case 0:
				return fmt.Errorf("no machine is called %q; see `mindctl remote list`", arguments[0])
			case 1:
			default:
				return fmt.Errorf("%d machines are called %q; give the ID from `mindctl remote list`", len(found), arguments[0])
			}
			if err := routerControl(ctx, command, settings, http.MethodPost, "devices/"+url.PathEscape(found[0].ID)+"/delete", nil, nil); err != nil {
				return err
			}
			_, err = fmt.Fprintf(command.OutOrStdout(), "Removed %s. Its projects and threads stay on it.\n", found[0].Name)
			return err
		},
	}

	remote.AddCommand(add, list, remove)
	return remote
}
