package cli

// The "pouch server" commands, for whoever runs a server for others. They
// are the one part of the CLI that is not a client of the API.

import (
	"github.com/spf13/cobra"

	"github.com/slashtechno/pouch/internal/server"
)

func serverCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "server",
		Short:   "Run a pouch server that other computers sign in to",
		Long:    "A server keeps boxes running, gives their apps web addresses and lets\nseveral people share one machine. Boxes on this computer need none of this.",
		GroupID: "server",
		RunE:    subcommandsOnly,
	}

	run := &cobra.Command{
		Use:   "run",
		Short: "Run the server until stopped",
		Long:  server.SettingsHelp,
		Args:  argCount(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := server.ConfigFromEnv()
			if err != nil {
				return err
			}
			srv, err := server.New(cfg)
			if err != nil {
				return err
			}
			return srv.Run(cmd.Context())
		},
	}

	invite := &cobra.Command{
		Use:   "invite [username]",
		Short: "Print a link for choosing a password: the first one, or a lost one",
		Long: "Run this on the machine the server runs on, with the same settings\n" +
			"(docs/running-a-server.md has the command, under \"Other people\").\n" +
			"Without a username it is for the admin. It works whether or not the server\n" +
			"is running.",
		Args: argCount(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := server.ConfigFromEnv()
			if err != nil {
				return err
			}
			user := ""
			if len(args) == 1 {
				user = args[0]
			}
			link, err := server.RecoveryInvite(cfg, user)
			if err != nil {
				return err
			}
			printInvite(link)
			return nil
		},
	}

	cmd.AddCommand(run, invite)
	return cmd
}
