package cli

// Commands about where boxes live and who may use a server: login, use,
// logout, status and user.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/cli/browser"
	"github.com/spf13/cobra"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/client"
	"github.com/slashtechno/pouch/internal/server"
)

func accountCommands() []*cobra.Command {
	login := &cobra.Command{
		Use:   "login <server address>",
		Short: "Sign in to a pouch server and use the boxes on it",
		Long: "Shows a short code and opens the server's page in your browser, where\n" +
			"you sign in and approve the code. Nothing secret is typed into the terminal.",
		Example: "  pouch login pouch.example.dev",
		Args:    argCount(1, 1),
		GroupID: "server",
		RunE: func(cmd *cobra.Command, args []string) error {
			address, err := serverURL(args[0])
			if err != nil {
				return err
			}
			return login(cmd.Context(), address)
		},
	}

	use := &cobra.Command{
		Use:   "use [local | server address]",
		Short: "Switch between boxes on this computer and on a server",
		Long: "Commands work on one place at a time: this computer, or a server you\n" +
			"have signed in to with pouch login. Switching signs you out of nothing.\n" +
			"Without a name, it lets you pick one.\n\n" +
			"For a single command, add --on instead: pouch ls --on local",
		Example: "  pouch use\n  pouch use local\n  pouch use pouch.example.dev",
		Args:    argCount(0, 1),
		GroupID: "server",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := readConfig()
			if err != nil {
				return err
			}
			var name string
			if len(args) == 1 {
				name = args[0]
			} else if name, err = pickPlace(cfg); err != nil {
				return err
			}
			if strings.ToLower(name) == localPlace {
				cfg.Use = ""
				if err := saveConfig(cfg); err != nil {
					return err
				}
				done("Now using the boxes on this computer")
				warnAboutPOUCHON()
				return nil
			}
			s, err := cfg.signInFor(name)
			if err != nil {
				return err
			}
			cfg.Use = s.Server
			if err := saveConfig(cfg); err != nil {
				return err
			}
			done("Now using the boxes on %s, as %s", hostOf(s.Server), s.User)
			warnAboutPOUCHON()
			return nil
		},
	}

	logout := &cobra.Command{
		Use:     "logout [server address]",
		Short:   "Sign this computer out of a server",
		Long:    "Without an address, signs out of the server in use.",
		Args:    argCount(0, 1),
		GroupID: "server",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := readConfig()
			if err != nil {
				return err
			}
			var s signIn
			if len(args) == 1 {
				s, err = cfg.signInFor(args[0])
				if err != nil {
					return err
				}
			} else {
				var onServer bool
				s, onServer, err = place()
				if err != nil {
					return err
				}
				if !onServer && len(cfg.Servers) == 0 {
					fmt.Println("Not signed in to a server. pouch works on boxes on this computer.")
					return nil
				}
				if !onServer {
					return errors.New("no server is in use; say which one to sign out of with: pouch logout <address>")
				}
			}

			// Ask the server to forget this computer. If it cannot be asked,
			// forgetting the token here still signs this computer out.
			notTold := s.client().Logout(cmd.Context()) != nil

			wasInUse := cfg.Use == s.Server
			cfg.Servers = cfg.without(s.Server)
			if wasInUse {
				cfg.Use = ""
			}
			if err := saveConfig(cfg); err != nil {
				return err
			}
			done("Signed out of %s", hostOf(s.Server))
			if wasInUse {
				hint("pouch now works on the boxes on this computer.")
			}
			if notTold {
				hint("The server could not be told. To be sure, sign this",
					"computer out on the server's page: "+s.Server)
			}
			return nil
		},
	}

	status := &cobra.Command{
		Use:     "status",
		Short:   "Show where your boxes live and where pouch keeps its files",
		Args:    argCount(0, 0),
		GroupID: "boxes",
		RunE: func(cmd *cobra.Command, args []string) error {
			printStatus(cmd.Context())
			return nil
		},
	}

	return []*cobra.Command{status, login, use, logout}
}

// pickPlace asks which boxes "pouch use" should switch to.
func pickPlace(cfg config) (string, error) {
	if len(cfg.Servers) == 0 {
		return "", errors.New("boxes on this computer are the only ones so far; sign in to a server with: pouch login <address>")
	}
	if !interactive() {
		return "", errors.New("say which boxes to use: pouch use local, or pouch use <server address>")
	}
	options := []huh.Option[string]{huh.NewOption("This computer", localPlace)}
	for _, s := range cfg.Servers {
		options = append(options, huh.NewOption(hostOf(s.Server), s.Server))
	}
	name := cmp.Or(cfg.Use, localPlace) // starts on the one in use
	err := huh.NewSelect[string]().Title("Which boxes do you want to use?").
		Options(options...).Value(&name).Run()
	return name, err
}

// warnAboutPOUCHON is for "pouch use" in a shell where its choice will
// not take effect.
func warnAboutPOUCHON() {
	if value := os.Getenv("POUCH_ON"); value != "" {
		hint("This shell has POUCH_ON set to "+value+", which decides here instead.",
			"Other shells use what you just chose.")
	}
}

// serverURL turns what someone typed into the server's address. A bare
// name means https, except on this computer, where servers speak http.
func serverURL(typed string) (string, error) {
	address := strings.ToLower(typed)
	hasScheme := strings.Contains(address, "://")
	if !hasScheme {
		address = "https://" + address
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("that is not a server address: %q. It should look like pouch.example.dev", typed)
	}
	if !hasScheme && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1") {
		parsed.Scheme = "http"
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

// login signs this computer in by having the person approve a code in
// their browser.
func login(ctx context.Context, address string) error {
	c := &client.Client{Server: address}
	if _, err := c.Status(ctx); errors.Is(err, client.ErrUnreachable) {
		return fmt.Errorf("%w. Check the address and that you are online", err)
	} else if err != nil {
		return fmt.Errorf("there is no pouch server at %s. Check the address", address)
	}

	computer, _ := os.Hostname()
	start, err := c.LoginStart(ctx, computer)
	if err != nil {
		return err
	}
	fmt.Printf("\n  Your code is  %s\n\n", start.Code)
	if browser.OpenURL(start.URL) == nil {
		fmt.Println("  Your browser should now be showing it. Sign in there and approve the code.")
		fmt.Println("  If no page opened, go to:")
	} else {
		fmt.Println("  Open this page in a browser, sign in, and approve the code:")
	}
	fmt.Printf("\n    %s\n\n", start.URL)

	err = working(ctx, "Waiting for you to approve the code…", func(ctx context.Context) error {
		for time.Now().Before(start.Expires) {
			finish, err := c.LoginFinish(ctx, start.Secret)
			if err != nil {
				return err
			}
			if finish.Approved {
				c.Token = finish.Token
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
		return errors.New("the code ran out of time; start again with: pouch login <address>")
	})
	if err != nil {
		return err
	}

	me, err := c.Me(ctx)
	if err != nil {
		return err
	}
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	// Signing in again replaces the old sign-in, so have the server
	// forget that one. If it cannot be told, the server's page still can.
	if old, err := cfg.signInFor(c.Server); err == nil {
		old.client().Logout(ctx)
	}
	cfg.Servers = append(cfg.without(c.Server), signIn{Server: c.Server, User: me.User.Name, Token: c.Token})
	cfg.Use = c.Server
	if err := saveConfig(cfg); err != nil {
		return err
	}
	if err := setUpSSH(ctx, c); err != nil {
		return fmt.Errorf("signed in, but could not set up SSH: %w", err)
	}
	done("Signed in to %s as %s", hostOf(address), me.User.Name)
	hint("pouch commands now work on the boxes on that server.",
		"Boxes on this computer are untouched. To get back to them: pouch use local")
	return nil
}

// printStatus answers "what is pouch doing on this computer?": where
// boxes live, and every file pouch keeps.
func printStatus(ctx context.Context) {
	cfg, _ := readConfig() // place reads the same file, and says what is wrong
	s, onServer, placeErr := place()
	kind, _ := server.LocalVM(cmp.Or(os.Getenv("POUCH_VM"), cfg.BoxSettings["POUCH_VM"]))
	if placeErr != nil {
		// Still print the paths below: they say where the trouble is.
		fmt.Printf("Where boxes live could not be worked out:\n\n  %s\n", sentence(placeErr))
	} else if !onServer {
		fmt.Printf("Boxes live on this computer, as %s. No server is involved.\n", cmp.Or(kindNames[kind], kind))
		lipgloss.Println(faint.Render("To change what they are, or how big: pouch config"))
	} else {
		if me, err := s.client().Me(ctx); err != nil {
			fmt.Printf("Boxes should live on %s, but that is not working:\n\n  %s\n\n", hostOf(s.Server), sentence(err))
		} else {
			fmt.Printf("Boxes live on %s, where you are signed in as %s.\n", hostOf(s.Server), s.User)
			if me.VM != "" { // an older server does not say
				fmt.Printf("They are %s.\n", kindNames[me.VM])
			}
		}
	}
	// The other places, and how to get to them.
	if onServer {
		lipgloss.Println(faint.Render("For the boxes on this computer: pouch use local"))
	}
	for _, other := range cfg.Servers {
		if other.Server != s.Server {
			lipgloss.Println(faint.Render("For the boxes on " + hostOf(other.Server) + ": pouch use " + hostOf(other.Server)))
		}
	}
	if len(cfg.Servers) == 0 {
		lipgloss.Println(faint.Render("To use a pouch server instead: pouch login <address>"))
	}

	fmt.Println()
	table(nil, [][]string{
		{"Sign-ins and choices", configPath()},
		{"SSH settings for boxes", sshConfigPath()},
		{"SSH key for boxes", sshKeyPath()},
		{"List of boxes on this computer", server.LocalDataDir()},
		{"Disks of those boxes", "the Docker volume pouch-boxes, or that folder for virtual machines"},
		{"Log of work on those boxes", localLogPath()},
	})
}

func userCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "user",
		Short:   "Manage who can use the server (admins)",
		GroupID: "server",
		RunE:    subcommandsOnly,
	}

	var admin bool
	add := &cobra.Command{
		Use:   "add <username>",
		Short: "Add a user and print their invite link",
		Args:  argCount(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connectServer()
			if err != nil {
				return err
			}
			if err := checkName("usernames", args[0]); err != nil {
				return err
			}
			role := api.Member
			if admin {
				role = api.Admin
			}
			invite, err := c.NewUser(cmd.Context(), args[0], role)
			if err != nil {
				return err
			}
			if role == api.Admin {
				done("Added %s as an admin", args[0])
			} else {
				done("Added %s", args[0])
			}
			printInvite(invite)
			return nil
		},
	}
	add.Flags().BoolVar(&admin, "admin", false, "let them manage users and everyone's boxes")

	cmd.AddCommand(add, &cobra.Command{
		Use:   "reset <username>",
		Short: "Sign a user out everywhere and let them choose a new password",
		Long: "For a forgotten password, a lost laptop, or someone who should no longer\n" +
			"get in. Their browsers and computers are signed out at once, the\n" +
			"connections they have open into boxes are closed, and their password\n" +
			"stops working. Their boxes and apps are not touched.\n\n" +
			"You get a link to send them, where they choose a new password. To keep\n" +
			"them out, do not send it.",
		Args: argCount(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connectServer()
			if err != nil {
				return err
			}
			invite, err := c.ResetUser(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			done("Signed %s out everywhere", args[0])
			if invite.URL == "" {
				hint("They can sign in again through your identity provider. To keep them out,",
					"remove them there.")
				return nil
			}
			printInvite(invite)
			return nil
		},
	}, &cobra.Command{
		Use:   "ls",
		Short: "List users",
		Args:  argCount(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connectServer()
			if err != nil {
				return err
			}
			users, err := c.Users(cmd.Context())
			if err != nil {
				return err
			}
			var rows [][]string
			for _, u := range users {
				rows = append(rows, []string{u.Name, u.Role, u.Created.Local().Format(dateFormat)})
			}
			table([]string{"USER", "ROLE", "ADDED"}, rows)
			return nil
		},
	}, &cobra.Command{
		Use:   "rm <username>",
		Short: "Remove a user who has no boxes left",
		Args:  argCount(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connectServer()
			if err != nil {
				return err
			}
			if err := c.DeleteUser(cmd.Context(), args[0]); err != nil {
				return err
			}
			done("Removed %s", args[0])
			return nil
		},
	})
	return cmd
}

func printInvite(invite api.InviteLink) {
	if invite.URL == "" {
		// A server that signs people in through an identity provider.
		hint(invite.User + " can now sign in on the server's page.")
		return
	}
	hint("Send "+invite.User+" this link. They choose a password there. It works once,",
		"for 24 hours:",
		"",
		invite.URL)
}
