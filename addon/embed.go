// Package addon carries the in-game addon so the app can install it by itself.
package addon

import "embed"

// Files holds the SyncForever addon folder.
//
//go:embed SyncForever
var Files embed.FS
