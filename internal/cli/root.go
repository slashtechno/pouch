// Package cli is the pouch command. Every command is a thin client of the
// HTTP API (internal/client), whether that API is a real server's or, for
// boxes on this computer, the same code run inside the command (see
// place.go). The exception is "pouch server", which is the server.
package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"charm.land/fang/v2"
	"github.com/spf13/cobra"

	"github.com/slashtechno/pouch/internal/server"
)

// Execute runs the pouch command and returns its exit code.
func Execute() int {
	root := &cobra.Command{
		Use:   "pouch",
		Short: "Small Linux machines of your own",
		Long: "pouch gives you boxes: small Linux machines that keep their files, for\n" +
			"writing code and running coding agents somewhere safe to break.\n\n" +
			"Boxes run on this computer. After pouch login they run on a pouch\n" +
			"server instead, which can also give their apps web addresses. pouch use\n" +
			"switches between the two.",
		Example: "  pouch new shop\n  pouch ssh shop\n  pouch ls",
	}
	root.PersistentFlags().StringVar(&on, "on", "", "run this one command in another place: local, or a server's address")
	// List commands in the order they are added here, which is roughly the
	// order people need them, rather than alphabetically.
	cobra.EnableCommandSorting = false
	root.CompletionOptions.HiddenDefaultCmd = true
	root.AddGroup(
		&cobra.Group{ID: "boxes", Title: "Boxes"},
		&cobra.Group{ID: "server", Title: "With a pouch server"},
	)
	root.AddCommand(boxCommands()...)
	root.AddCommand(sshCommands()...)
	root.AddCommand(copySettingsCommand(), configCommand())
	root.AddCommand(accountCommands()...)
	root.AddCommand(appCommands()...)
	root.AddCommand(userCommand(), serverCommand())
	startHelpWithSummary(root)

	// Ctrl-C cancels whatever request is in flight, and stops the server
	// cleanly when running "pouch server run". So does closing the terminal
	// window (SIGHUP), unless nohup said to ignore that.
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}
	ctx, stop := signal.NotifyContext(context.Background(), signals...)
	defer stop()

	err := fang.Execute(ctx, root, fang.WithVersion(server.Version), fang.WithErrorHandler(printError))
	// Without a server, the command ran the server's code itself. Let it
	// finish tidying up, for example after Ctrl-C half-way through. From
	// here a second Ctrl-C quits at once, for when the tidying up is slow.
	// A closing terminal sends its signal twice, so that one is ignored now.
	signal.Ignore(syscall.SIGHUP)
	stop()
	stopLocal()
	if err != nil {
		return 1
	}
	return 0
}

// startHelpWithSummary makes every command's help open with its one-line
// summary. Help shows only the long text when there is one, and the long
// texts are written as what comes after the summary.
func startHelpWithSummary(cmd *cobra.Command) {
	if cmd.Long != "" && cmd.HasParent() {
		cmd.Long = cmd.Short + "\n\n" + cmd.Long
	}
	for _, child := range cmd.Commands() {
		startHelpWithSummary(child)
	}
}
