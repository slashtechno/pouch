package cli

// Commands about boxes: new, ls, start, stop, restart, cp, backup, restore
// and rm.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/client"
)

func boxCommands() []*cobra.Command {
	newCmd := &cobra.Command{
		Use:   "new <name>",
		Short: "Create a box",
		Long: "The new box gets the settings and skills your coding agents keep on this\n" +
			"computer, the same copy pouch copy-settings makes. pouch config chooses\n" +
			"what is copied, or turns this off.",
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
				_, err := c.NewBox(ctx, name)
				return err
			})
			if err != nil {
				return err
			}
			done("Created %s", name)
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
		Long:    "The original stops for a moment while the copy is taken.",
		Args:    argCount(2, 2),
		GroupID: "boxes",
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
		Long: "The box stops for a moment while the backup is taken.\n\n" +
			"The file holds everything in the box, including any passwords, tokens and\nkeys saved there. Keep it as safe as you would keep those.",
		Args:    argCount(1, 1),
		GroupID: "boxes",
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

// prepareImage waits until the image that new boxes start from is there.
// It is built for the first box, and again for the first box after an
// upgrade changed what goes into one. A server carries on building without
// this command, so running "pouch new" again picks up where the wait left
// off.
func prepareImage(ctx context.Context, c *client.Client) error {
	image, err := c.PrepareImage(ctx)
	if err != nil {
		return err
	}
	if image.State == api.ImageBuilding {
		title := "Downloading and installing what goes into a box. This happens once and takes a few minutes…"
		err = working(ctx, title, func(ctx context.Context) error {
			for image.State == api.ImageBuilding {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(3 * time.Second):
				}
				var err error
				if image, err = c.Image(ctx); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if image.State == api.ImageReady {
		return nil
	}
	reason := image.Error
	if reason == "" {
		reason = "the build was stopped before it finished"
	}
	output := "the server's log"
	if localClient != nil {
		output = localLogPath()
	}
	return fmt.Errorf("the box image could not be built: %s\n\nThe build's output is in %s. Running this command again tries again.", reason, output)
}

func megabytes(bytes int64) string {
	return fmt.Sprintf("%.0f MB", float64(bytes)/(1<<20))
}
