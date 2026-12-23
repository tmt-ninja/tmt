package digestcmd

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Text is written from the JSON document, so the two cannot disagree.

func statusText(data []byte, term clistyle.Terminal) (string, *operationError) {
	var doc struct {
		Members []statusMember `json:"members"`
		Global  statusGlobal   `json:"global"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", &operationError{"DIGEST_OUTPUT_INVALID", err.Error()}
	}
	title := "Digest is off for everyone"
	if doc.Global.Enabled {
		title = "Digest is on (default: " + showMode(doc.Global.Default) + ")"
	}
	table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnDetail)
	for _, row := range doc.Members {
		mode := showMode(doc.Global.Default) + " (default)"
		if row.SettingSource == "member" {
			mode = showMode(row.SettingValue)
		}
		held := "unknown"
		if row.Held != nil {
			held = strconv.FormatUint(*row.Held, 10) + " held"
		}
		var note string
		switch {
		case row.Delivery.State == "late":
			note = "late: " + strings.ReplaceAll(row.Delivery.Reason, "_", " ")
		case row.Held != nil && *row.Held != 0 && row.TimeToSend != nil && *row.TimeToSend == 0:
			note = "due now"
		case row.Held != nil && *row.Held != 0 && row.TimeToSend != nil:
			note = "sends in " + shortWait(*row.TimeToSend)
		}
		addPlainRow(table, row.Name, mode, held, note)
	}
	return sectionText(term, title, table, len(doc.Members), "No agents yet.")
}

func decisionsText(data []byte, term clistyle.Terminal) (string, *operationError) {
	var doc struct {
		Since     string        `json:"since"`
		Decisions []decisionRow `json:"decisions"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", &operationError{"DIGEST_OUTPUT_INVALID", err.Error()}
	}
	table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnDetail)
	for _, row := range doc.Decisions {
		outcome := "not sent"
		if row.Outcome != nil {
			outcome = *row.Outcome
		}
		addPlainRow(table, time.UnixMilli(int64(row.AtMs)).Format("2006-01-02 15:04"), memberLabel(row.Name, row.Identity),
			strconv.FormatUint(row.HeldCount, 10)+" held", strings.ReplaceAll(row.Rule, "_", " "), outcome)
	}
	return sectionText(term, "Digest decisions, last "+doc.Since, table, len(doc.Decisions), "Nothing was recorded in this time.")
}

func reportText(data []byte, term clistyle.Terminal) (string, *operationError) {
	type figures struct {
		Messages   uint64             `json:"messages"`
		Actual     reportActual       `json:"actual"`
		TurnsSaved uint64             `json:"turnsSaved"`
		Recomputed *recomputedFigures `json:"recomputed"`
	}
	var doc struct {
		Since   string `json:"since"`
		Members []struct {
			figures
			ID   string  `json:"id"`
			Name *string `json:"name"`
		} `json:"members"`
		Total     figures        `json:"total"`
		Recompute *recomputePlan `json:"recompute"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", &operationError{"DIGEST_OUTPUT_INVALID", err.Error()}
	}
	table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnDetail)
	add := func(name string, row figures) {
		wait := ""
		if row.Actual.Delay != nil {
			wait = "typical wait " + shortWait(row.Actual.Delay.Median)
		}
		if row.Recomputed != nil && doc.Recompute != nil {
			wait = strings.TrimPrefix(wait+fmt.Sprintf(" · with %s: about %d deliveries, %d turns saved",
				displayedDuration(doc.Recompute.Interval), row.Recomputed.Deliveries, row.Recomputed.TurnsSaved), " · ")
		}
		addPlainRow(table, name, fmt.Sprintf("%d messages", row.Messages), fmt.Sprintf("%d deliveries", row.Actual.Deliveries),
			fmt.Sprintf("up to %d turns saved", row.TurnsSaved), wait)
	}
	for _, row := range doc.Members {
		add(memberLabel(row.Name, row.ID), row.figures)
	}
	if len(doc.Members) != 0 {
		add("total", doc.Total)
	}
	return sectionText(term, "Digest savings, last "+doc.Since, table, len(doc.Members), "Nothing was delivered in this time.")
}

func addPlainRow(table *clistyle.Table, cells ...string) {
	row := make([]clistyle.Cell, len(cells))
	for i, text := range cells {
		row[i] = clistyle.Cell{Text: text}
	}
	table.AddRow(row...)
}

func sectionText(term clistyle.Terminal, title string, table *clistyle.Table, rows int, empty string) (string, *operationError) {
	var b strings.Builder
	b.WriteString(term.Paint(clistyle.TokenTitle, clistyle.Escape(title)) + "\n")
	if rows == 0 {
		b.WriteString("  " + empty + "\n")
		return b.String(), nil
	}
	if err := table.Write(&b, term); err != nil {
		return "", &operationError{"DIGEST_OUTPUT_INVALID", err.Error()}
	}
	return b.String(), nil
}

func memberLabel(name *string, id string) string {
	if name != nil {
		return *name
	}
	return id
}

// shortWait rounds a wait up to one unit that a person reads at a glance.
func shortWait(ms uint64) string {
	switch seconds := (ms + 999) / 1000; {
	case seconds < 120:
		return strconv.FormatUint(seconds, 10) + "s"
	case seconds < 7200:
		return strconv.FormatUint((seconds+59)/60, 10) + "m"
	default:
		return strconv.FormatUint((seconds+3599)/3600, 10) + "h"
	}
}
