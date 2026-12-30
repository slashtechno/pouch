package cli

// How the CLI talks to the person at the terminal: result lines, a spinner
// for slow steps, tables and yes/no questions.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"charm.land/fang/v2"
	"charm.land/huh/v2"
	"charm.land/huh/v2/spinner"
	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/slashtechno/pouch/internal/api"
)

var (
	green = lipgloss.NewStyle().Foreground(lipgloss.Green)
	red   = lipgloss.NewStyle().Foreground(lipgloss.Red)
	faint = lipgloss.NewStyle().Faint(true)
)

// How dates are shown in the terminal.
const dateFormat = "2006-01-02"

// usageError says how a command is used.
func usageError(cmd *cobra.Command) error {
	usage := strings.TrimSuffix(cmd.UseLine(), " [flags]")
	return fmt.Errorf("usage: %s\n\nFor more: %s --help", usage, cmd.CommandPath())
}

// subcommandsOnly is the action of "pouch user" and "pouch server", which
// do nothing by themselves. Without it a mistyped subcommand would print
// the help and count as success.
func subcommandsOnly(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return cmd.Help()
	}
	return fmt.Errorf("there is no %s %s; see: %s --help", cmd.CommandPath(), args[0], cmd.CommandPath())
}

// argCount checks how many arguments a command was given. A wrong number
// is answered with how the command is used. A most of -1 means no limit.
func argCount(least, most int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) < least || (most != -1 && len(args) > most) {
			return usageError(cmd)
		}
		return nil
	}
}

// checkName refuses a bad box name or username before any work starts.
func checkName(kind, name string) error {
	if !api.ValidName(name) {
		return fmt.Errorf("%s are %s", kind, api.NameRule)
	}
	return nil
}

// sentence makes an error read as a sentence: a capital first letter.
// Errors are written without one so they can also sit inside a longer
// message.
func sentence(err error) string {
	message := err.Error()
	if message == "" {
		return "Something went wrong"
	}
	return strings.ToUpper(message[:1]) + message[1:]
}

// printError is how every failed command reports. It is given to fang, the
// library that runs the commands.
func printError(w io.Writer, styles fang.Styles, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, huh.ErrUserAborted) {
		lipgloss.Fprintln(w, "Stopped before it finished.")
		return
	}
	lipgloss.Fprintln(w, red.Render("Error:"), sentence(err))
}

// done prints the one line that says a command worked.
func done(format string, args ...any) {
	lipgloss.Println(green.Render("✓"), fmt.Sprintf(format, args...))
}

// hint prints follow-up lines, such as the command to run next.
func hint(lines ...string) {
	// lipgloss.Println drops colours when the output is not a terminal.
	lipgloss.Println()
	for _, line := range lines {
		lipgloss.Println("  " + line)
	}
	lipgloss.Println()
}

func interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}

// working shows a spinner while a slow step runs. In a script, or when a
// coding agent runs pouch, it prints the title once instead, so that a
// step taking minutes is not mistaken for a hang.
func working(ctx context.Context, title string, action func(context.Context) error) error {
	if !interactive() {
		fmt.Fprintln(os.Stderr, title)
		return action(ctx)
	}
	// The action's error is kept apart from the spinner's own (such as
	// being interrupted), so that it comes back exactly as it was.
	var actionErr error
	err := spinner.New().Title(title).Context(ctx).ActionWithErr(func(ctx context.Context) error {
		actionErr = action(ctx)
		return nil
	}).Run()
	if actionErr != nil {
		return actionErr
	}
	return err
}

// confirm asks a yes/no question. Without a terminal there is nobody to
// ask, so the caller's --yes flag is the only way through.
func confirm(question, detail string) (bool, error) {
	if !interactive() {
		return false, errors.New("this needs confirming; add --yes to go ahead without being asked")
	}
	var yes bool
	err := huh.NewConfirm().Title(question).Description(detail).Affirmative("Yes").Negative("No").Value(&yes).Run()
	return yes, err
}

// table prints rows in aligned columns, under a header if one is given.
func table(header []string, rows [][]string) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	if header != nil {
		fmt.Fprintln(w, strings.Join(header, "\t"))
	}
	for _, row := range rows {
		fmt.Fprintln(w, strings.Join(row, "\t"))
	}
	w.Flush()
}
