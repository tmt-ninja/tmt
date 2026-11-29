package core

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// HasKeepPromptPrefix matches the native terminal-question marker without
// changing the prompt delivered to the provider.
func HasKeepPromptPrefix(prompt string) bool {
	question, found := strings.CutPrefix(prompt, "⚑")
	if !found {
		question, found = strings.CutPrefix(prompt, "/keep")
	}
	first, _ := utf8.DecodeRuneInString(question)
	return found && unicode.IsSpace(first) && strings.TrimSpace(question) != ""
}

type KeptReplySource string

const (
	KeptReplyRequest     KeptReplySource = "request"
	KeptReplyPassthrough KeptReplySource = "passthrough"
	KeptReplyTerminal    KeptReplySource = "terminal"
)

type KeptReplyCursor struct {
	AtMs uint64
	Key  string
}

type KeptReplyItem struct {
	Key      string
	MemberID IdentityID
	Source   KeptReplySource
	AtMs     uint64
	Excerpt  string
}

type KeptReplyPage struct {
	Items      []KeptReplyItem
	NextBefore *KeptReplyCursor
}

type KeptReplyDetail struct {
	Key       string
	MemberID  IdentityID
	Source    KeptReplySource
	AtMs      uint64
	Text      string
	Truncated bool
}
