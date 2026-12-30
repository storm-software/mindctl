package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/control"
)

func relayPath() (string, error) {
	providers, err := config.ProvidersPath()
	if err != nil {
		return "", err
	}
	return control.RelayPath(filepath.Join(filepath.Dir(providers), "control")), nil
}

func newRelayCommand(ctx context.Context) *cobra.Command {
	relay := &cobra.Command{
		Use:   "relay",
		Short: "Control this machine's agent threads from another router's dashboard",
	}

	var name string
	join := &cobra.Command{
		Use:   "join <router-url> <code>",
		Short: "Join a router with a pairing code from its dashboard",
		Long: `Let the dashboard of another mindctl router control the agent threads of this
machine. This machine opens the connection, so it needs no open port.

Everyone with management access to that router can then run commands here, as
the user that runs mindctl. Get the code under Threads > Devices > Pair a
device. The connection is kept by ` + "`mindctl serve`" + `, which needs
management.control.enabled in this machine's configuration.

The URL must use https, unless it is a loopback address or the router's
Cloudflare Mesh IP, such as http://100.96.0.1:8080. A connection to a Mesh IP
is refused while this machine is not on Mesh itself.`,
		Example: "  mindctl relay join https://router.example.com ABCDE-FGHIJ",
		Args: func(_ *cobra.Command, arguments []string) error {
			if len(arguments) != 2 {
				return errors.New("relay join needs the router's URL and a pairing code")
			}
			return nil
		},
		RunE: func(command *cobra.Command, arguments []string) error {
			router, err := config.ParseRouter(arguments[0])
			if err != nil {
				return err
			}
			path, err := relayPath()
			if err != nil {
				return err
			}
			if name == "" {
				if name, err = os.Hostname(); err != nil {
					return errors.New("this machine has no host name; pass --name")
				}
			}
			if err := control.JoinRelay(ctx, path, router, arguments[1], name); err != nil {
				return err
			}
			_, err = fmt.Fprintf(command.OutOrStdout(), "Joined %s as %q. People with management access there can now run commands here.\n"+
				"The connection is kept by `mindctl serve`, with management.control.enabled set to true.\n"+
				"Run `mindctl relay leave` to end it.\n", router, name)
			return err
		},
	}
	join.Flags().StringVar(&name, "name", "", "what the dashboard calls this machine (default: its host name)")

	leave := &cobra.Command{
		Use:   "leave",
		Short: "Leave the router this machine joined",
		Args:  noArgs("unexpected arguments for relay leave"),
		RunE: func(command *cobra.Command, _ []string) error {
			path, err := relayPath()
			if err != nil {
				return err
			}
			if err := os.Remove(path); errors.Is(err, os.ErrNotExist) {
				_, err = fmt.Fprintln(command.OutOrStdout(), "This machine has not joined a router.")
				return err
			} else if err != nil {
				return err
			}
			_, err = fmt.Fprintln(command.OutOrStdout(), "Left the router. A running mindctl disconnects within a few seconds.")
			return err
		},
	}

	relay.AddCommand(join, leave)
	return relay
}
