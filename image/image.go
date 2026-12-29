// Package image carries the files that turn plain Debian into a pouch box:
// setup.sh, the script it runs as the dev user, and the files it installs.
// They live here, beside this file, so they stay easy to find and edit.
package image

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
)

//go:embed setup.sh dev-tools.sh files
var files embed.FS

// Archive packs this folder into a tar archive, which is how the server
// hands it to a fresh machine when it builds the box image.
func Archive() ([]byte, error) {
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	if err := writer.AddFS(files); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return archive.Bytes(), nil
}

// Tag is a short name for one exact version of the archive. It changes
// whenever any file in this folder does, and that change is what makes the
// server build a new image.
func Tag(archive []byte) string {
	sum := sha256.Sum256(archive)
	return hex.EncodeToString(sum[:6])
}
