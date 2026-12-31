// Package pouch holds the Dockerfile, for internal/vm/docker.go.
package pouch

import _ "embed"

//go:embed Dockerfile
var Dockerfile []byte
