// Package colabschema admits Colab projections: the closed JSON grammar of a
// page's content roots and of its discussion records, as the native decoder
// child checks them after it materializes a Yjs document. It reads values only
// and performs no I/O, so the decoder child and the page fold share it.
package colabschema

import "errors"

// ErrInvalid is a projection outside the Colab schema.
var ErrInvalid = errors.New("Colab projection is outside its schema")
