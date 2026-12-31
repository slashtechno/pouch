package vm

// Checking a backup before Incus sees it. A backup is a file somebody
// sends, and Incus unpacks it as root on this machine, outside any box.
// An archive made to do harm could use that to take over the machine, so
// only what a real backup needs is copied into a new archive, and Incus
// gets that one.

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
)

// What Incus needs to know about an image. No templates: with those, Incus
// would write files into the box from outside.
const imageMetadata = `architecture: %s
creation_date: 1
properties:
  description: backup restored as %s
templates: {}
`

var architectureLine = regexp.MustCompile(`(?m)^architecture: ([a-z0-9_]+)$`)

// checkBackup copies the backup at from into a new archive at to, for a box
// called name. It refuses one with more than maxBytes in it, or with
// anything a backup made by pouch would not hold.
func checkBackup(ctx context.Context, from, to, name string, maxBytes int64) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	unzipped, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	// A few megabytes can unzip to terabytes. copyDisk adds up the files it
	// keeps; this also ends an archive made huge in any other way.
	old := tar.NewReader(io.LimitReader(unzipped, 2*maxBytes))

	// The first file says what kind of processor the box is for, and
	// nothing else in it is used.
	first, err := old.Next()
	if err != nil {
		return err
	}
	metadata, err := io.ReadAll(io.LimitReader(old, 1<<20))
	if err != nil {
		return err
	}
	architecture := architectureLine.FindSubmatch(metadata)
	if first.Name != "metadata.yaml" || architecture == nil {
		return errors.New("it does not begin the way a backup does")
	}

	out, err := os.Create(to)
	if err != nil {
		return err
	}
	defer out.Close()
	zipped, err := gzip.NewWriterLevel(out, gzip.BestSpeed)
	if err != nil {
		return err
	}
	archive := tar.NewWriter(zipped)
	ours := fmt.Sprintf(imageMetadata, architecture[1], name)
	if err := archive.WriteHeader(&tar.Header{Name: "metadata.yaml", Mode: 0o644, Size: int64(len(ours))}); err != nil {
		return err
	}
	if _, err := io.WriteString(archive, ours); err != nil {
		return err
	}
	if err := copyDisk(ctx, archive, old, maxBytes); err != nil {
		return err
	}
	// Each of these writes the last of its data as it closes.
	if err := archive.Close(); err != nil {
		return err
	}
	if err := zipped.Close(); err != nil {
		return err
	}
	return out.Close()
}

// copyDisk copies the box's own files, which are all under rootfs, from one
// archive to another.
func copyDisk(ctx context.Context, to *tar.Writer, from *tar.Reader, maxBytes int64) error {
	// Symbolic links so far. Nothing may be unpacked through one, because
	// it could lead out of rootfs.
	links := map[string]bool{}
	linkBytes := 0
	throughLink := func(name string) bool {
		for ; name != "."; name = path.Dir(name) {
			if links[name] {
				return true
			}
		}
		return false
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		file, err := from.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		// A copy, because the reader's own string can be a small piece of a
		// large one, all of which would stay in memory with it.
		name := strings.Clone(path.Clean(file.Name))
		if name != "rootfs" && !strings.HasPrefix(name, "rootfs/") {
			continue // Incus's own files, which checkBackup has replaced
		}
		if len(name) > maxPath || len(file.Linkname) > maxPath {
			return errors.New("a file name in it is longer than Linux allows")
		}
		if throughLink(name) {
			return fmt.Errorf("%s in it is behind a link", name)
		}
		if name == "rootfs" && file.Typeflag != tar.TypeDir {
			return errors.New("the disk in it is not a folder")
		}

		// A new entry, with only what is known to be harmless. Whatever else
		// the old one says could mean something to Incus that it does not
		// mean here.
		entry := &tar.Header{
			Typeflag: file.Typeflag, Name: name,
			Mode: file.Mode, Uid: file.Uid, Gid: file.Gid, ModTime: file.ModTime,
			PAXRecords: map[string]string{}, Format: tar.FormatPAX,
		}
		for key, value := range file.PAXRecords {
			// Extended attributes, such as what lets ping work without sudo.
			if strings.HasPrefix(key, "SCHILY.xattr.") {
				entry.PAXRecords[key] = value
			}
		}
		switch file.Typeflag {
		case tar.TypeDir, tar.TypeFifo:
		case tar.TypeReg:
			entry.Size = file.Size
		case tar.TypeSymlink:
			entry.Linkname = file.Linkname
			links[name] = true
		case tar.TypeLink:
			entry.Linkname = path.Clean(file.Linkname)
			if !strings.HasPrefix(entry.Linkname, "rootfs/") || throughLink(path.Dir(entry.Linkname)) {
				return fmt.Errorf("%s in it links to a file outside the box", name)
			}
			if links[entry.Linkname] {
				links[name] = true // another name for a symbolic link is one too
			}
		case tar.TypeChar:
			// Docker marks a deleted file with device 0:0, which does not
			// exist. A real one would open this machine's hardware to the box.
			if file.Devmajor != 0 || file.Devminor != 0 {
				return fmt.Errorf("%s in it is a device", name)
			}
		default:
			return fmt.Errorf("%s in it is a device, or something else no backup has", name)
		}

		// links is kept in memory, so it cannot be let grow without end.
		if links[name] {
			linkBytes += len(name)
		}
		if linkBytes > 64<<20 {
			return errors.New("it holds more links than any box would")
		}
		// An empty file takes some space too. (Compared before it is
		// subtracted, because a made-up size can be too large to add to.)
		if entry.Size > maxBytes-512 {
			return errors.New("it holds more than fits on a box's disk here (POUCH_BOX_DISK_GB)")
		}
		maxBytes -= entry.Size + 512
		if err := to.WriteHeader(entry); err != nil {
			return err
		}
		if entry.Size > 0 {
			if _, err := io.Copy(to, from); err != nil {
				return err
			}
		}
	}
}

// maxPath is the longest path Linux opens.
const maxPath = 4096
