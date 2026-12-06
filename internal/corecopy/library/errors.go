// Code copied from the core by tools/corecopy.sh. DO NOT EDIT.

package library

import "errors"

// ErrNotFound is returned when an item or file does not exist.
var ErrNotFound = errors.New("library: not found")

// ErrLocked is returned by SetMetadata for an item whose metadata is locked
// (Item.Locked).
var ErrLocked = errors.New("library: item metadata is locked")
