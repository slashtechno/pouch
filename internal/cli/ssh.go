package cli

// SSH into boxes: the ssh, forward and ssh-config commands.
//
// pouch keeps a small SSH config file of its own that sends every *.pouch
// host through "pouch tunnel", which carries the SSH connection over a
// WebSocket, and has ssh ask "pouch host-key" which key to expect from the
// box. "pouch ssh" points ssh at that file with -F, so the person's own
// ~/.ssh/config is never read or changed.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/crypto/ssh"

	"github.com/slashtechno/pouch/internal/client"
)

// hostSuffix is what turns a box name into an SSH host name.
const hostSuffix = ".pouch"

func sshCommands() []*cobra.Command {
	var forwardKeys bool
	sshCmd := &cobra.Command{
		Use:   "ssh [-A] <box> [command...]",
		Short: "Open a shell in a box, or run one command there",
		Long: "With -A, the box can use the SSH and GPG keys on this computer while you\n" +
			"are connected, without the keys leaving it. That is how to push to GitHub\n" +
			"and sign commits as yourself from inside a box. Anything running in the\n" +
			"box can use the keys for as long as you stay connected.",
		Example: "  pouch ssh shop\n  pouch ssh shop docker ps\n  pouch ssh -A shop",
		Args:    argCount(1, -1),
		GroupID: "boxes",
		PreRunE: findBox,
		RunE: func(cmd *cobra.Command, args []string) error {
			var options []string
			if forwardKeys {
				options = append([]string{"-A"}, forwardGPG()...)
			}
			if err := readyForSSH(cmd.Context(), args[0]); err != nil {
				return err
			}
			return runSSH(cmd.Context(), args[0], options, args[1:]...)
		},
	}

	sshCmd.Flags().BoolVarP(&forwardKeys, "forward-agent", "A", false, "let the box use the SSH and GPG keys on this computer while connected")
	// pouch's own flags end at the box name. Everything after it belongs
	// to the command that runs in the box, dashes and all.
	sshCmd.Flags().SetInterspersed(false)

	forward := &cobra.Command{
		Use:   "forward <box> <port> [local port]",
		Short: "Reach a port in a box at localhost on this computer",
		Long: "While this runs, http://localhost:<port> on this computer is that port\n" +
			"inside the box. Nobody else can reach it. Stop with Ctrl-C.\n\n" +
			"If the port is already in use on this computer, give another to use here.",
		Example: "  pouch forward shop 3000\n  pouch forward shop 3000 8080   # at localhost:8080 instead",
		Args:    argCount(2, 3),
		GroupID: "boxes",
		PreRunE: findBox,
		RunE: func(cmd *cobra.Command, args []string) error {
			port, err := portNumber(args[1])
			if err != nil {
				return err
			}
			localPort := port
			if len(args) == 3 {
				if localPort, err = portNumber(args[2]); err != nil {
					return err
				}
			}
			// Find out now, rather than from ssh a moment too late.
			listener, err := net.Listen("tcp", fmt.Sprintf("localhost:%d", localPort))
			if err != nil {
				return fmt.Errorf("port %d is already in use on this computer; choose another, for example: pouch forward %s %d %d",
					localPort, args[0], port, localPort+1)
			}
			listener.Close()
			if err := readyForSSH(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Printf("Forwarding http://localhost:%d to port %d in %s. Stop with Ctrl-C.\n", localPort, port, args[0])
			// -N: no shell, only the forwarding. -L: listen here, connect there.
			options := []string{"-N", "-L", fmt.Sprintf("%d:localhost:%d", localPort, port)}
			err = runSSH(cmd.Context(), args[0], options)
			if errors.Is(err, context.Canceled) {
				return nil // Ctrl-C is how forwarding ends
			}
			return err
		},
	}

	sshConfig := &cobra.Command{
		Use:   "ssh-config",
		Short: "Show how to let plain ssh, scp and editors reach boxes",
		Long: "pouch ssh needs no setup. For other programs that use SSH (scp, rsync,\n" +
			"git, and editors that open remote folders), this prints one line to add\n" +
			"to your own SSH config. After that a box is the SSH host <box>" + hostSuffix + ".\n\n" +
			"pouch does not add the line itself, because your SSH config is yours and\n" +
			"may be managed by other tools.",
		Args:    argCount(0, 0),
		GroupID: "boxes",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connect()
			if err != nil {
				return err
			}
			if err := setUpSSH(cmd.Context(), c); err != nil {
				return err
			}
			fmt.Println("Add this line at the top of ~/.ssh/config:")
			hint(fmt.Sprintf("Include %q", sshConfigPath()))
			fmt.Println("Then a box named shop is the SSH host shop" + hostSuffix + ", for example:")
			hint("ssh shop"+hostSuffix, "scp notes.txt shop"+hostSuffix+":")
			fmt.Println("That is the shop in the place pouch use last chose.")
			return nil
		},
	}

	tunnelCmd := &cobra.Command{
		Use:    "tunnel <box>" + hostSuffix,
		Short:  "Carry one SSH connection to a box (run by ssh itself)",
		Args:   argCount(1, 1),
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connect()
			if err != nil {
				return err
			}
			name := strings.TrimSuffix(args[0], hostSuffix)
			if err := checkName("box names", name); err != nil {
				return err
			}
			conn, err := c.Tunnel(cmd.Context(), name)
			if err != nil {
				return err
			}
			defer conn.Close()
			// Copy bytes both ways until either side hangs up.
			// Closing here matters when ssh is killed: a quiet box sends nothing,
			// so the copy below would otherwise wait for ever.
			go func() {
				io.Copy(conn, os.Stdin)
				conn.Close()
			}()
			io.Copy(os.Stdout, conn)
			return nil
		},
	}
	// ssh asks this which key to expect from a box, each time it connects
	// (KnownHostsCommand in sshSettings). The answer comes from the server
	// over the signed-in API, which is why SSH never has to ask "are you
	// sure you want to connect?". It also means the server is trusted to
	// say which machine is your box.
	//
	// Asking every time, rather than keeping a file of keys, is what lets
	// a box named shop on this computer and one named shop on a server
	// have different keys without getting in each other's way.
	hostKeyCmd := &cobra.Command{
		Use:    "host-key <box>" + hostSuffix,
		Short:  "Print the SSH host key to expect from a box (run by ssh itself)",
		Args:   argCount(1, 1),
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connect()
			if err != nil {
				return err
			}
			name := strings.TrimSuffix(args[0], hostSuffix)
			if err := checkName("box names", name); err != nil {
				return err
			}
			b, err := c.Box(cmd.Context(), name)
			if err != nil {
				return err
			}
			key := strings.Fields(b.SSHHostKey)
			if len(key) < 2 {
				return fmt.Errorf("the box %s was not finished; finish it with: pouch restart %s", b.Name, b.Name)
			}
			// One line in the format of a known_hosts file.
			fmt.Println(args[0], key[0], key[1])
			return nil
		},
	}
	return []*cobra.Command{sshCmd, forward, sshConfig, tunnelCmd, hostKeyCmd}
}

// boxGPGSocket is where gpg in a box looks for its agent. The image keeps
// the folder in place (see "GPG" in image/setup.sh).
const boxGPGSocket = "/run/user/1000/gnupg/S.gpg-agent"

// forwardGPG returns the ssh options that let gpg in a box ask the GPG
// agent on this computer to sign, or nothing if this computer has no GPG.
// It is the GPG counterpart of ssh's own -A.
func forwardGPG() []string {
	// The "extra" socket is the one GnuPG provides for forwarding. Through
	// it the box can have things signed and decrypted, but cannot read the
	// private keys or change the keyring.
	out, err := exec.Command("gpgconf", "--list-dir", "agent-extra-socket").Output()
	if err != nil {
		return nil
	}
	socket := strings.TrimSpace(string(out))
	// gpg starts the agent itself when it needs it. ssh cannot.
	exec.Command("gpgconf", "--launch", "gpg-agent").Run()
	return []string{"-R", boxGPGSocket + ":" + socket}
}

func portNumber(typed string) (int, error) {
	port, err := strconv.Atoi(typed)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("a port is a number from 1 to 65535, not %q", typed)
	}
	return port, nil
}

// readyForSSH checks the box's name and puts this computer's SSH files
// in place.
func readyForSSH(ctx context.Context, box string) error {
	c, err := connect()
	if err != nil {
		return err
	}
	// Ask about the box first, so a wrong name gets pouch's own clear
	// error instead of one passed along by ssh.
	if _, err := c.Box(ctx, box); err != nil {
		return err
	}
	if err := setUpSSH(ctx, c); err != nil {
		return err
	}
	// ssh makes its own connection through "pouch tunnel", so this
	// command's own part is over.
	stopLocal()
	return nil
}

// runSSH runs the ssh program against a box and exits with its result.
// options are ssh's own flags; command is what to run in the box, or
// nothing for a shell.
func runSSH(ctx context.Context, box string, options []string, command ...string) error {
	program := sshProgram(ctx, box, options, command...)
	program.Stdin, program.Stdout, program.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := program.Run()
	if ctx.Err() != nil {
		return ctx.Err() // stopped with Ctrl-C
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.ExitCode()) // pass the remote command's result on
	}
	return err
}

// sshProgram prepares the ssh program for a box without starting it, so
// the caller decides what it reads and where its output goes. Call
// readyForSSH first.
func sshProgram(ctx context.Context, box string, options []string, command ...string) *exec.Cmd {
	// -F makes ssh read pouch's config file instead of the person's own.
	args := []string{"-F", sshConfigPath()}
	args = append(args, options...)
	// ssh goes on reading options after the host name. "--" tells it that
	// what follows is the command for the box, even if it starts with a
	// dash.
	args = append(args, box+hostSuffix, "--")
	args = append(args, command...)
	// Made with the command's context, so ssh stops when pouch is told to.
	program := exec.CommandContext(ctx, "ssh", args...)
	// ssh starts "pouch tunnel" itself. This tells that second pouch which
	// place the box is in, even if "pouch use" changes in the meantime.
	where := localPlace
	if inUse.Server != "" {
		where = inUse.Server
	}
	program.Env = append(os.Environ(), "POUCH_ON="+where)
	return program
}

// setUpSSH makes sure this computer has a key, that the server lets the
// key into your boxes, and that pouch's SSH config file is current.
func setUpSSH(ctx context.Context, c *client.Client) error {
	publicKey, err := ensureSSHKey()
	if err != nil {
		return err
	}
	if err := c.AddSSHKey(ctx, publicKey); err != nil {
		return err
	}
	settings, err := sshSettings()
	if err != nil {
		return err
	}
	return writeFile(sshConfigPath(), []byte(settings))
}

// ensureSSHKey returns the public half of this computer's pouch key,
// making the key on first use. It is separate from the user's own SSH
// keys so pouch never has to read or change those.
//
// The key type is Ed25519 because that is what OpenSSH accepts today. To
// move to a post-quantum type later, change the generation below and
// delete the old key file; the next pouch ssh registers the new one.
func ensureSSHKey() (publicKey string, err error) {
	path := sshKeyPath()
	existing, publicErr := os.ReadFile(path + ".pub")
	_, privateErr := os.Stat(path)
	if publicErr == nil && privateErr == nil {
		return strings.TrimSpace(string(existing)), nil
	}

	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	block, err := ssh.MarshalPrivateKey(private, "pouch")
	if err != nil {
		return "", err
	}
	sshPublic, err := ssh.NewPublicKey(public)
	if err != nil {
		return "", err
	}
	host, _ := os.Hostname()
	publicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPublic))) + " pouch@" + host

	if err := writeFile(path, pem.EncodeToMemory(block)); err != nil {
		return "", err
	}
	return publicKey, writeFile(path+".pub", []byte(publicKey+"\n"))
}

// sshSettings is the content of pouch's own SSH config file.
func sshSettings() (string, error) {
	program, err := os.Executable()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`# Written by pouch. Changes here are overwritten.
Host *%s
  User dev
  ProxyCommand "%s" tunnel '%%h'
  # These two keep settings from your own SSH config from getting in the
  # way: another port would change the name ssh asks the key for, and a
  # shared connection could outlive a change of place.
  Port 22
  ControlPath none
  IdentityFile "%s"
  IdentitiesOnly yes
  # The key to expect from a box comes from pouch, never from a file.
  KnownHostsCommand "%s" host-key '%%H'
  UserKnownHostsFile /dev/null
  GlobalKnownHostsFile /dev/null
  StrictHostKeyChecking yes
  # Keeps idle sessions alive through proxies that drop quiet connections.
  ServerAliveInterval 30
`, hostSuffix, program, sshKeyPath(), program), nil
}
