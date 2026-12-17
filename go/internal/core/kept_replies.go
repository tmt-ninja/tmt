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
	KeptReplySent        KeptReplySource = "sent"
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

// KeptReplyAddOutcome is native storage/requests/kept.rs KeptAdd.
type KeptReplyAddOutcome string

const (
	KeptReplyAdded       KeptReplyAddOutcome = "kept"
	KeptReplyAddNotFound KeptReplyAddOutcome = "not_found"
	KeptReplyAddNotYours KeptReplyAddOutcome = "not_yours"
	KeptReplyAddNoAnswer KeptReplyAddOutcome = "no_answer"
	KeptReplyAddFull     KeptReplyAddOutcome = "full"
)

// KeptReplyAdd is the outcome of keeping an answer already received; Item is set only
// for KeptReplyAdded (the existing item unchanged, or the newly pinned one).
type KeptReplyAdd struct {
	Outcome KeptReplyAddOutcome
	Item    *KeptReplyItem
}
