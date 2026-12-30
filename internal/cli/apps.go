package cli

// Commands about apps: expose, unexpose and apps.

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/slashtechno/pouch/internal/api"
)

func appCommands() []*cobra.Command {
	var public bool
	var as, domain string
	expose := &cobra.Command{
		Use:   "expose <box> <port>",
		Short: "Give a port in a box a web address",
		Long: "Serves whatever listens on the port at the box's own address under the\n" +
			"server's app domain.\n\n" +
			"An app is private unless you add --public: only you (and the server's\n" +
			"admins) can open it, signed in through the pouch server. Running expose\n" +
			"again replaces the app, so say --public again if it should stay public.",
		Example: "  pouch expose shop 3000             # private, at shop.<domain>\n" +
			"  pouch expose shop 3000 --public    # anyone can open it\n" +
			"  pouch expose shop 8080 --as api    # a second app, at shop-api.<domain>\n" +
			"  pouch expose blog 8000 --public --domain blog.example.com",
		Args:    argCount(2, 2),
		GroupID: "server",
		PreRunE: findBox,
		RunE: func(cmd *cobra.Command, args []string) error {
			box := args[0]
			port, err := portNumber(args[1])
			if err != nil {
				return err
			}
			if as != "" && domain != "" {
				return errors.New("choose one of --as and --domain")
			}
			s, onServer, err := place()
			if err != nil {
				return err
			}
			if !onServer {
				return fmt.Errorf("this needs a pouch server, and your boxes are on this computer. "+
					"Reach the port from this computer with: pouch forward %s %d", box, port)
			}
			c := s.client()
			visibility := api.Private
			if public {
				visibility = api.Public
			}

			me, err := c.Me(cmd.Context())
			if err != nil {
				return err
			}
			hostname := domain
			if hostname == "" {
				label := box
				if as != "" {
					label += "-" + as
				}
				hostname = label + "." + me.AppDomain
			}
			app, err := c.Expose(cmd.Context(), hostname, api.ExposeRequest{Box: box, Port: port, Visibility: visibility})
			if err != nil {
				return err
			}
			done("Exposed port %d of %s at %s (%s)", app.Port, box, app.URL, whoCanOpen(app.Visibility))
			if domain != "" {
				hint("Point "+domain+" at the pouch server in DNS, if it is not already.",
					"The server gets its certificate the first time someone visits.")
			}
			return nil
		},
	}
	expose.Flags().BoolVar(&public, "public", false, "anyone can open it")
	expose.Flags().StringVar(&as, "as", "", "name for a second app on the same box: <box>-<name>.<domain>")
	expose.Flags().StringVar(&domain, "domain", "", "serve at a domain of your own instead (admins)")

	unexpose := &cobra.Command{
		Use:     "unexpose <address>",
		Short:   "Take an app's web address away",
		Long:    "The address is the one pouch apps shows. For an app on the server's own\ndomain, the part before the first dot is enough.",
		Example: "  pouch unexpose shop\n  pouch unexpose shop-api\n  pouch unexpose blog.example.com",
		Args:    argCount(1, 1),
		GroupID: "server",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connectServer()
			if err != nil {
				return err
			}
			// The address may be pasted from pouch apps: https://, port and all.
			hostname, _, _ := strings.Cut(hostOf(args[0]), ":")
			// A bare box name means the address expose gave it by default.
			if !strings.Contains(hostname, ".") {
				me, err := c.Me(cmd.Context())
				if err != nil {
					return err
				}
				hostname += "." + me.AppDomain
			}
			if err := c.Unexpose(cmd.Context(), hostname); err != nil {
				return err
			}
			done("Unexposed %s", hostname)
			return nil
		},
	}

	apps := &cobra.Command{
		Use:     "apps",
		Short:   "List exposed apps",
		Args:    argCount(0, 0),
		GroupID: "server",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connectServer()
			if err != nil {
				return err
			}
			list, err := c.Apps(cmd.Context())
			if err != nil {
				return err
			}
			if len(list) == 0 {
				fmt.Println("No apps yet. Expose one with: pouch expose <box> <port>")
				return nil
			}
			var rows [][]string
			for _, a := range list {
				rows = append(rows, []string{a.URL, a.Box, strconv.Itoa(a.Port), whoCanOpen(a.Visibility)})
			}
			table([]string{"ADDRESS", "BOX", "PORT", "WHO CAN OPEN IT"}, rows)
			return nil
		},
	}
	return []*cobra.Command{expose, unexpose, apps}
}

// whoCanOpen puts an app's visibility in words.
func whoCanOpen(visibility string) string {
	if visibility == api.Public {
		return "public: anyone can open it"
	}
	return "private: its owner and admins"
}
