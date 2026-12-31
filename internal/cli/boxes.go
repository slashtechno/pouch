package cli

// Commands about boxes: new, ls, start, stop, restart, cp, backup, restore
// and rm.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/sahilm/fuzzy"
	"github.com/spf13/cobra"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/client"
)

func boxCommands() []*cobra.Command {
	var noSettings bool
	newCmd := &cobra.Command{
		Use:   "new <name>",
		Short: "Create a box",
		Long: "The new box gets your git name and email, and your coding agents' settings\n" +
			"and skills: the same copy pouch copy-settings makes. pouch config chooses\n" +
			"what is copied, or turns this off. --no-settings turns it off for one box.",
		Example: "  pouch new shop",
		Args:    argCount(1, 1),
		GroupID: "boxes",
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := checkName("box names", name); err != nil {
				return err
			}
			c, err := connect()
			if err != nil {
				return err
			}
			if err := prepareImage(cmd.Context(), c); err != nil {
				return err
			}
			err = working(cmd.Context(), "Creating "+name+"…", func(ctx context.Context) error {
				return c.NewBox(ctx, name)
			})
			if err != nil {
				return err
			}
			done("Created %s", name)
			if noSettings {
				hint("pouch ssh " + name)
				return nil
			}
			// The box is made, which is what was asked for. If the copy
			// fails, say so without calling the command failed.
			if err := copySettingsIntoNew(cmd.Context(), name); err != nil {
				if cmd.Context().Err() != nil {
					return err // stopped with Ctrl-C
				}
				fmt.Fprintf(os.Stderr, "%s\nThe box is ready all the same. To try the copy again: pouch copy-settings %s\n", sentence(err), name)
			}
			hint("pouch ssh " + name)
			return nil
		},
	}

	newCmd.Flags().BoolVar(&noSettings, "no-settings", false, "do not copy your settings into this box")

	ls := &cobra.Command{
		Use:     "ls",
		Short:   "List your boxes",
		Args:    argCount(0, 0),
		GroupID: "boxes",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connect()
			if err != nil {
				return err
			}
			boxes, err := c.Boxes(cmd.Context())
			if err != nil {
				return err
			}
			if len(boxes) == 0 {
				fmt.Printf("No boxes %s yet. Create one with: pouch new <name>\n", whereBoxesAre())
				return nil
			}
			// With servers in the picture, say which place this list is of.
			if cfg, err := readConfig(); err == nil && len(cfg.Servers) > 0 {
				lipgloss.Println(faint.Render("Boxes " + whereBoxesAre()))
			}
			// Admins see everyone's boxes, so say whose each one is.
			me, err := c.Me(cmd.Context())
			if err != nil {
				return err
			}
			showOwner := false
			for _, b := range boxes {
				if b.Owner != me.User.Name {
					showOwner = true
				}
			}
			header := []string{"BOX", "STATUS", "APPS"}
			if showOwner {
				header = append(header, "OWNER")
			}
			var rows [][]string
			for _, b := range boxes {
				var apps []string
				for _, a := range b.Apps {
					apps = append(apps, a.Hostname)
				}
				row := []string{b.Name, b.Status, strings.Join(apps, ", ")}
				if showOwner {
					row = append(row, b.Owner)
				}
				rows = append(rows, row)
			}
			table(header, rows)
			return nil
		},
	}

	var yes bool
	rm := &cobra.Command{
		Use:     "rm <box>",
		Short:   "Delete a box and everything in it",
		Args:    argCount(1, 1),
		GroupID: "boxes",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connect()
			if err != nil {
				return err
			}
			// Ask about the box first, so a typo fails before the question.
			b, err := c.Box(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if !yes {
				question := "Delete " + b.Name + " " + whereBoxesAre() + "?"
				if me, err := c.Me(cmd.Context()); err == nil && me.User.Name != b.Owner {
					question = "Delete " + b.Name + " " + whereBoxesAre() + ", which belongs to " + b.Owner + "?"
				}
				ok, err := confirm(question, "Its files, containers and apps are gone for good. There is no undo.")
				if err != nil {
					return err
				}
				if !ok {
					fmt.Println("Nothing was deleted.")
					return nil
				}
			}
			if err := c.DeleteBox(cmd.Context(), b.Name); err != nil {
				return err
			}
			done("Deleted %s", b.Name)
			return nil
		},
	}
	rm.Flags().BoolVarP(&yes, "yes", "y", false, "delete without asking")

	cp := &cobra.Command{
		Use:     "cp <box> <new name>",
		Short:   "Copy a box, files and all, to a new box",
		Long:    "The original is stopped while the copy is made, and then started again.",
		Args:    argCount(2, 2),
		GroupID: "boxes",
		PreRunE: findBox,
		RunE: func(cmd *cobra.Command, args []string) error {
			source, name := args[0], args[1]
			if err := checkName("box names", name); err != nil {
				return err
			}
			c, err := connect()
			if err != nil {
				return err
			}
			err = working(cmd.Context(), "Copying "+source+" to "+name+"…", func(ctx context.Context) error {
				err := c.CopyBox(ctx, source, name)
				return err
			})
			if err != nil {
				return err
			}
			done("Copied %s to %s", source, name)
			hint("pouch ssh " + name)
			return nil
		},
	}

	var output string
	backup := &cobra.Command{
		Use:   "backup <box>",
		Short: "Save a box's whole disk as one file",
		Long: "The box is stopped while the backup is made, and then started again.\n\n" +
			"The file holds everything in the box, including any passwords, tokens and\nkeys saved there. Keep it as safe as you would keep those.",
		Args:    argCount(1, 1),
		GroupID: "boxes",
		PreRunE: findBox,
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			fileName := fmt.Sprintf("%s-%s.pouchbox", name, time.Now().Format(dateFormat))
			if output == "" {
				output = fileName
			} else if info, err := os.Stat(output); err == nil && info.IsDir() {
				// --output may name a folder to put the file in.
				output = filepath.Join(output, fileName)
			}
			if _, err := os.Stat(filepath.Dir(output)); err != nil {
				return fmt.Errorf("there is no folder %s to write the backup into", filepath.Dir(output))
			}
			if _, err := os.Stat(output); err == nil {
				return fmt.Errorf("there is already a file named %s; move it, or choose another name with --output", output)
			}
			c, err := connect()
			if err != nil {
				return err
			}
			var size int64
			err = working(cmd.Context(), "Backing up "+name+"…", func(ctx context.Context) error {
				var downloadErr error
				size, downloadErr = downloadBackup(ctx, c, name, output)
				return downloadErr
			})
			if err != nil {
				return err
			}
			done("Saved %s to %s (%s)", name, output, megabytes(size))
			return nil
		},
	}
	backup.Flags().StringVarP(&output, "output", "o", "", "file to write, or a folder to put it in (default <box>-<date>.pouchbox)")

	restore := &cobra.Command{
		Use:     "restore <file> <new name>",
		Short:   "Create a box from a backup file",
		Args:    argCount(2, 2),
		GroupID: "boxes",
		RunE: func(cmd *cobra.Command, args []string) error {
			path, name := args[0], args[1]
			if err := checkName("box names", name); err != nil {
				return err
			}
			file, err := os.Open(path)
			if err != nil {
				return fmt.Errorf("could not open the backup file: %w", err)
			}
			defer file.Close()
			c, err := connect()
			if err != nil {
				return err
			}
			err = working(cmd.Context(), "Restoring "+name+"…", func(ctx context.Context) error {
				return c.Restore(ctx, name, file)
			})
			if err != nil {
				return err
			}
			done("Restored %s from %s", name, path)
			hint("pouch ssh " + name)
			return nil
		},
	}

	return []*cobra.Command{
		newCmd, ls,
		runningCommand(api.Start, "Starting", "Started %s"),
		runningCommand(api.Stop, "Stopping", "Stopped %s. It starts again when you connect to it"),
		runningCommand(api.Restart, "Restarting", "Restarted %s"),
		cp, backup, restore, rm,
	}
}

// runningCommand builds "pouch start", "pouch stop" or "pouch restart",
// which differ only in their words.
func runningCommand(action, doing, result string) *cobra.Command {
	return &cobra.Command{
		Use:     action + " <box>",
		Short:   strings.ToUpper(action[:1]) + action[1:] + " a box",
		Args:    argCount(1, 1),
		GroupID: "boxes",
		PreRunE: findBox,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connect()
			if err != nil {
				return err
			}
			name := args[0]
			err = working(cmd.Context(), doing+" "+name+"…", func(ctx context.Context) error {
				_, err := c.BoxAction(ctx, name, action)
				return err
			})
			if err != nil {
				return err
			}
			done(result, name)
			return nil
		},
	}
}

// findBox lets a few letters of a box's name stand for the whole name:
// "pouch ssh per" or "pouch ssh psnl" reaches personal. It runs before the
// command does and puts the whole name in place of what was typed, so the
// command itself never sees a short one. "pouch rm" does not use it:
// deleting cannot be undone.
func findBox(cmd *cobra.Command, args []string) error {
	// In a script nobody is there to notice a wrong guess.
	if !interactive() {
		return nil
	}
	c, err := connect()
	if err != nil {
		return nil // the command connects too, and says what is wrong
	}
	boxes, err := c.Boxes(cmd.Context())
	if err != nil {
		return err
	}
	me, err := c.Me(cmd.Context())
	if err != nil {
		return err
	}
	var names, startingSo []string
	for _, b := range boxes {
		if b.Name == args[0] {
			return nil
		}
		// Admins see everyone's boxes. Reaching into somebody else's takes
		// its whole name.
		if b.Owner != me.User.Name {
			continue
		}
		// The name goes on to ssh and into file names. A server up to no
		// good could send one that ssh takes for an option.
		if !api.ValidName(b.Name) {
			continue
		}
		names = append(names, b.Name)
		if strings.HasPrefix(b.Name, args[0]) {
			startingSo = append(startingSo, b.Name)
		}
	}
	// "web" means web-staging before it means my-web.
	if len(startingSo) > 0 {
		names = startingSo
	}
	// The best match comes first. With no match the name stays as typed,
	// and the command gets the server's own "you have no box named" for it.
	matches := fuzzy.Find(args[0], names)
	if len(matches) == 0 {
		return nil
	}
	if len(matches) > 1 && matches[0].Score == matches[1].Score {
		return fmt.Errorf("it is not clear which box %s means: %s or %s; type more of the name", args[0], matches[0].Str, matches[1].Str)
	}
	args[0] = matches[0].Str
	lipgloss.Fprintln(os.Stderr, faint.Render("Using "+args[0]))
	return nil
}

// downloadBackup saves a box's backup to a file and returns its size.
func downloadBackup(ctx context.Context, c *client.Client, box, path string) (size int64, err error) {
	// Write beside the target and rename at the end, so a failed download
	// never leaves a file that looks like a backup.
	partial := path + ".part"
	file, err := os.OpenFile(partial, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	err = c.Backup(ctx, box, file)
	if info, statErr := file.Stat(); statErr == nil {
		size = info.Size()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(partial)
		return 0, err
	}
	return size, os.Rename(partial, path)
}

// prepareImage makes sure the image that new boxes start from is there.
// It is built for the first box, and again for the first box after an
// upgrade changed what goes into one.
func prepareImage(ctx context.Context, c *client.Client) error {
	image, err := c.Image(ctx)
	if err != nil || image.Ready {
		return err
	}
	title := "Downloading and installing what goes into a box. This happens once and takes a few minutes…"
	err = working(ctx, title, func(ctx context.Context) error {
		return c.BuildImage(ctx)
	})
	if err == nil || ctx.Err() != nil {
		return err
	}
	if errors.Is(err, client.ErrLost) {
		return fmt.Errorf("%w\n\nThe server may still be building the box image. Running this command again waits for it.", err)
	}
	output := "the server's log"
	if localClient != nil {
		output = localLogPath()
	}
	return fmt.Errorf("the box image could not be built: %w\n\nThe build's output is in %s. Running this command again tries again.", err, output)
}

func megabytes(bytes int64) string {
	return fmt.Sprintf("%.0f MB", float64(bytes)/(1<<20))
}
