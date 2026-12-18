// Package spark ships the audited Studio worker sources, never user-supplied programs.
package spark

import "embed"

//go:embed src/main/scala/org/readyrec/batch/Studio*.scala src/main/scala/org/readyrec/batch/HiveFeature*.scala
var Graph embed.FS
