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
		Long: "Settings are environment variables. An empty one counts as not set.\n\n" +
			"  POUCH_URL                 address people use to reach the server\n" +
			"                            (default http://localhost:7680)\n" +
			"  POUCH_ADDR                address to listen on (default 127.0.0.1:7680);\n" +
			"                            needs POUCH_URL set as well\n" +
			"  POUCH_DATA                folder for the database and box disks\n" +
			"                            (default ~/.local/share/pouch/server)\n" +
			"  POUCH_APP_DOMAIN          apps are served at <box>.<this>\n" +
			"                            (default the host in POUCH_URL)\n" +
			"  POUCH_ADMIN               username of the admin (default admin)\n" +
			"  POUCH_MAX_BOXES           boxes per member (default 5)\n" +
			"  POUCH_BOX_CPUS            CPUs per box (default 2)\n" +
			"  POUCH_BOX_MEMORY_GB       most memory a box may use (default 2)\n" +
			"  POUCH_BOX_DISK_GB         most disk a box may use (default 20)\n" +
			"  POUCH_OIDC_ISSUER         with POUCH_OIDC_CLIENT_ID and POUCH_OIDC_CLIENT_SECRET:\n" +
			"                            sign people in through an OpenID Connect provider\n" +
			"                            instead of passwords. POUCH_ADMIN is then your\n" +
			"                            username there\n" +
			"  POUCH_VM                  msb, or fake to try the server without virtual\n" +
			"                            machines (default msb)",
		Args: argCount(0, 0),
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
			"(in a container: docker compose exec pouch pouch server invite).\n" +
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
