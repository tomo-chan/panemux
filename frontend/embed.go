// Package frontend embeds the built browser assets for the panemux command.
package frontend

import "embed"

//go:embed dist
var Assets embed.FS
