package core

import (
	"encoding/json/v2"
	"errors"
	"path"
	"strings"
)

// MaxStartOptionsBytes is the greatest stored record of a member's start
// options. A longer one is refused, never cut.
const MaxStartOptionsBytes = 16 * 1024

// ErrStartOptionsTooLong refuses a start whose options do not fit the record.
var ErrStartOptionsTooLong = errors.New("the options of this start are too long to keep")

// StartOptions are the options of a tool that a person gave when a member was
// started with it.
type StartOptions struct {
	Next TurnOptions `json:"next,omitzero"`
	// Kept are the words that every later start gives again, as they were typed:
	// the options that decide what the member may do, and the switches, which
	// have no value.
	Kept []string `json:"kept,omitempty"`
	// Names are the other options, in the order they first came. Their values
	// are never kept, because a value can hold a secret.
	Names []string `json:"names,omitempty"`
	// Unknown counts the words that look like an option and that TMT does not
	// know. Such a word can be a value, so it is not kept either.
	Unknown int `json:"unknown,omitempty"`
	// Folder is where the words were typed: a kept folder can be relative to it.
	Folder string `json:"folder,omitempty"`
}

// TurnOptions holds only overrides for one member and driver. Nil inherits.
type TurnOptions struct {
	Model  *string `json:"model,omitempty"`
	Effort *string `json:"effort,omitempty"`
	Fast   *bool   `json:"fast,omitempty"`
}

func ValidTurnSetting(value string) bool {
	return value != "" && len(value) <= 128 && value[0] != '-' &&
		!strings.ContainsFunc(value, func(c rune) bool {
			return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
				strings.ContainsRune("-._:/[]@", c))
		})
}

// Valid reports a record that TMT can have written.
func (o StartOptions) Valid() bool {
	if o.Next.Model != nil && !ValidTurnSetting(*o.Next.Model) || o.Next.Effort != nil && !ValidTurnSetting(*o.Next.Effort) {
		return false
	}
	if o.Unknown < 0 || o.Folder != "" && !path.IsAbs(o.Folder) || strings.ContainsRune(o.Folder, 0) {
		return false
	}
	for _, word := range o.Kept {
		if strings.ContainsRune(word, 0) {
			return false
		}
	}
	for _, name := range o.Names {
		if len(name) < 2 || name[0] != '-' || strings.ContainsAny(name, "= \x00") {
			return false
		}
	}
	return true
}

// Document is the stored text. It refuses options that do not fit.
func (o StartOptions) Document() (string, error) {
	if !o.Valid() {
		return "", errors.New("invalid start options")
	}
	document, err := json.Marshal(o, json.Deterministic(true))
	if err == nil && len(document) > MaxStartOptionsBytes {
		err = ErrStartOptionsTooLong
	}
	return string(document), err
}

// ReadStartOptions decodes a stored text, nil for one that TMT did not write.
func ReadStartOptions(document string) *StartOptions {
	var options StartOptions
	if !strings.HasPrefix(document, "{") || len(document) > MaxStartOptionsBytes ||
		json.Unmarshal([]byte(document), &options, json.RejectUnknownMembers(true)) != nil || !options.Valid() {
		return nil
	}
	return &options
}

// StartOptionsRecord is what TMT knows of the start options of one member with
// one tool.
type StartOptionsRecord struct {
	// Options is nil when they are not known: the member was started before TMT
	// kept them, or the record cannot be read. No options at all is a record.
	Options *StartOptions
	// Agreed names the missing options that a person agreed to start without.
	Agreed string
}
