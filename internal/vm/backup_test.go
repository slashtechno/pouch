package vm

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tryBackup writes an archive with these files after the usual start of a
// backup, has it checked, and returns the files in the result.
func tryBackup(t *testing.T, files ...tar.Header) (map[string]*tar.Header, error) {
	t.Helper()
	from := filepath.Join(t.TempDir(), "box.pouchbox")
	out, err := os.Create(from)
	if err != nil {
		t.Fatal(err)
	}
	zipped := gzip.NewWriter(out)
	archive := tar.NewWriter(zipped)
	metadata := "architecture: aarch64\nproperties:\n  security.privileged: \"true\"\n"
	archive.WriteHeader(&tar.Header{Name: "metadata.yaml", Size: int64(len(metadata))})
	io.WriteString(archive, metadata)
	for _, file := range files {
		if err := archive.WriteHeader(&file); err != nil {
			t.Fatal(err)
		}
		io.WriteString(archive, strings.Repeat("x", int(file.Size)))
	}
	archive.Close()
	zipped.Close()
	out.Close()

	to := from + ".checked"
	if err := checkBackup(context.Background(), from, to, "shop", 10_000); err != nil {
		return nil, err
	}
	in, err := os.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	unzipped, err := gzip.NewReader(in)
	if err != nil {
		t.Fatal(err)
	}
	result := map[string]*tar.Header{}
	for reader := tar.NewReader(unzipped); ; {
		file, err := reader.Next()
		if err == io.EOF {
			return result, nil
		}
		if err != nil {
			t.Fatal(err)
		}
		result[file.Name] = file
	}
}

// Incus unpacks a backup as root on the server, so what gets past this
// check is a matter of who controls the server.
func TestCheckBackup(t *testing.T) {
	root := tar.Header{Name: "rootfs", Typeflag: tar.TypeDir}
	capability := map[string]string{"SCHILY.xattr.security.capability": "cap"}

	got, err := tryBackup(t, root,
		tar.Header{Name: "rootfs/bin", Typeflag: tar.TypeSymlink, Linkname: "usr/bin"},
		tar.Header{Name: "rootfs/ping", Typeflag: tar.TypeReg, Size: 5, Uid: 1000, Mode: 0o4755, PAXRecords: capability},
		// tar would take what follows the ".." to be beside rootfs, where
		// Incus keeps the container's settings.
		tar.Header{Name: "rootfs/ping2", Typeflag: tar.TypeLink, Linkname: "rootfs/a/../ping"},
		tar.Header{Name: "rootfs/deleted-by-docker", Typeflag: tar.TypeChar},
		// Incus would take this for the container's settings.
		tar.Header{Name: "config", Typeflag: tar.TypeReg, Size: 5},
	)
	if err != nil {
		t.Fatalf("an ordinary backup was refused: %v", err)
	}
	if got["config"] != nil {
		t.Error("a file outside the box's disk was kept")
	}
	for _, name := range []string{"rootfs/bin", "rootfs/ping2", "rootfs/deleted-by-docker"} {
		if got[name] == nil {
			t.Errorf("%s was lost", name)
		}
	}
	if target := got["rootfs/ping2"].Linkname; target != "rootfs/ping" {
		t.Errorf("a hard link's target was passed on as %q", target)
	}
	ping := got["rootfs/ping"]
	if ping == nil || ping.Uid != 1000 || ping.Mode != 0o4755 || ping.PAXRecords["SCHILY.xattr.security.capability"] != "cap" {
		t.Errorf("a file's owner, permissions or capabilities were lost: %+v", ping)
	}

	link := tar.Header{Name: "rootfs/out", Typeflag: tar.TypeSymlink, Linkname: "/etc"}
	for what, files := range map[string][]tar.Header{
		"a disk that is a link":       {{Name: "rootfs", Typeflag: tar.TypeSymlink, Linkname: "/"}},
		"a file behind a link":        {root, link, {Name: "rootfs/out/passwd", Typeflag: tar.TypeReg}},
		"a file in place of a link":   {root, link, {Name: "rootfs/out", Typeflag: tar.TypeReg}},
		"a hard link out of the box":  {root, {Name: "rootfs/h", Typeflag: tar.TypeLink, Linkname: "rootfs/../../etc/shadow"}},
		"a hard link through a link":  {root, link, {Name: "rootfs/h", Typeflag: tar.TypeLink, Linkname: "rootfs/out/shadow"}},
		"a disk device":               {root, {Name: "rootfs/sda", Typeflag: tar.TypeBlock, Devmajor: 8}},
		"a huge file beside the disk": {{Name: "junk", Typeflag: tar.TypeReg, Size: 50_000}, root},
		"a memory device":             {root, {Name: "rootfs/mem", Typeflag: tar.TypeChar, Devmajor: 1, Devminor: 1}},
		"more than fits on the disk":  {root, {Name: "rootfs/a", Typeflag: tar.TypeReg, Size: 6000}, {Name: "rootfs/b", Typeflag: tar.TypeReg, Size: 6000}},
	} {
		if _, err := tryBackup(t, files...); err == nil {
			t.Errorf("a backup with %s was accepted", what)
		}
	}
}
